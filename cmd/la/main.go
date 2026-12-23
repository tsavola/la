// Copyright (c) 2026 Timo Savola
// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/term"
	"import.name/confi"
	"import.name/la"

	. "import.name/type/context"
)

const (
	configFile  = "${XDG_CONFIG_HOME}/la/config.toml"
	messagesDir = "${HOME}/.la/messages"
	messageFile = "la-message.md"
)

const sessionUsageLegend = `
Session token totals (rounded):
  ↑        input excluding cache reads and writes
  ↓        output, including reasoning
  R        cache reads
  W        cache writes
  !usage   responses without usage data; totals are incomplete
`

func main() {
	if os.Getenv("XDG_CONFIG_HOME") == "" {
		os.Setenv("XDG_CONFIG_HOME", os.ExpandEnv("${HOME}/.config"))
	}

	agent := &la.Agent{}

	if err := confi.ReadFileIfExists(os.ExpandEnv(configFile), &agent.Config); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	var (
		quiet      bool
		verbose    bool
		newSession bool
		cloneCore  bool
		cloneFull  bool
		fork       string
		useSession string
		sessionID  bool
		cont       bool
		history    bool
	)

	flag.Var(confi.Assigner(&agent.Config), "o", "set config option (path.to.key=value)")
	flag.BoolVar(&quiet, "q", false, "less verbosity")
	flag.BoolVar(&verbose, "v", false, "more verbosity")
	flag.StringVar(&useSession, "s", "", "set active session for this invocation only")
	flag.BoolVar(&sessionID, "session", false, "print active session id, or activate a session")
	flag.BoolVar(&newSession, "new", false, "start new blank session")
	flag.BoolVar(&cloneCore, "clone-core", false, "start new session with current Lisp state but without messages")
	flag.BoolVar(&cloneFull, "clone", false, "clone active session")
	flag.StringVar(&fork, "fork", "", "fork active session at specific point (index or negative offset)")
	flag.BoolVar(&agent.BTW, "btw", false, "ephemeral clone; don't update session state")
	flag.BoolVar(&cont, "c", false, "don't wait for input (continue without new message when no arguments supplied)")
	flag.BoolVar(&history, "history", false, "print session inputs, outputs and tool calls")
	flag.StringVar(&agent.Model.Name, "m", agent.Model.Name, "alias for -o model.name")
	flag.StringVar(&agent.Reasoning.Effort, "r", agent.Reasoning.Effort, "alias for -o reasoning.effort")

	flagUsage := confi.FlagUsage(nil, &agent.Config)
	flag.Usage = func() {
		flagUsage()
		fmt.Fprint(flag.CommandLine.Output(), sessionUsageLegend)
	}

	flag.Parse()

	if quiet {
		agent.Verbosity--
	}
	if verbose {
		agent.Verbosity++
	}

	if err := main2(agent, useSession, sessionID, newSession, cloneCore, cloneFull, fork, cont, history); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", path.Base(os.Args[0]), err)
		os.Exit(1)
	}
}

func main2(agent *la.Agent, useSession string, sessionID, newSession, cloneCore, cloneFull bool, fork string, cont, history bool) error {
	var (
		session *la.Session
		err     error
	)

	if useSession != "" {
		session, err = agent.OpenSession(".", useSession)
		if err != nil {
			return err
		}
	}

	if sessionID {
		switch {
		case len(flag.Args()) == 0:
			if session == nil {
				session, err = agent.OpenActiveSession(".")
				if err != nil {
					return err
				}
			}
			fmt.Println(session.ID)
			return nil

		case len(flag.Args()) == 1 && session == nil:
			return agent.SetActiveSession(".", flag.Args()[0])

		default:
			fmt.Fprintf(os.Stderr, "%s -session: wrong number of arguments\n", path.Base(os.Args[0]))
			os.Exit(2)
		}
	}

	err = nil
	if session == nil && !newSession {
		session, err = agent.OpenActiveSession(".")
		if err != nil && (cont || history || !errors.Is(err, la.ErrSessionNotFound)) {
			return err
		}
	}
	if newSession || err != nil {
		session, err = agent.NewSession(".")
		if err != nil {
			return err
		}
	}

	if history {
		return session.WriteHistoryTo(os.Stdout)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if fork != "" {
		point, err := strconv.Atoi(fork)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s -fork: %v\n", path.Base(os.Args[0]), err)
			os.Exit(2)
		}

		if err := session.Fork(ctx, point); err != nil {
			return err
		}
	}

	if cloneCore || cloneFull {
		if err := session.Clone(ctx, cloneFull); err != nil {
			return err
		}
	}

	if agent.Provider.BaseURL == "" && agent.Provider.APIKey == "" {
		fmt.Fprintf(os.Stderr, "%s: provider.baseurl or provider.apikey must be set\n", path.Base(os.Args[0]))
		os.Exit(2)
	}

	compression := session.CompressCores(ctx)
	defer func() {
		if err := <-compression; err != nil {
			fmt.Fprintf(os.Stderr, "Core compression error: %v\n", err)
		}
	}()
	defer cancel() // Break compression loop early.

	var input string
	if len(flag.Args()) > 0 {
		input = strings.Join(flag.Args(), " ")
	} else if !cont {
		if term.IsTerminal(int(os.Stdin.Fd())) {
			input, err = editMessage(ctx)
			select {
			case <-ctx.Done():
				return nil
			default:
			}
			if err != nil {
				return err
			}
		} else {
			go func() {
				<-ctx.Done()
				os.Stdin.Close()
			}()

			b, err := io.ReadAll(os.Stdin)
			select {
			case <-ctx.Done():
				return nil
			default:
			}
			if err != nil {
				return err
			}

			input = string(b)
		}
	}

	return session.Run(ctx, input)
}

func editMessage(ctx Context) (input string, err error) {
	editor := os.Getenv("EDITOR")
	if editor == "" {
		return "", errors.New("EDITOR environment variable not set")
	}

	dir := os.ExpandEnv(messagesDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}

	tmpdir, err := os.MkdirTemp(dir, "")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpdir)

	filename := path.Join(tmpdir, messageFile)

	f, err := os.Create(filename)
	if err != nil {
		return "", err
	}
	f.Close()

	cmd := exec.CommandContext(ctx, editor, filename)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s: %w", editor, err)
	}

	b, err := os.ReadFile(filename)
	if err != nil {
		return "", err
	}

	if len(bytes.TrimSpace(b)) == 0 {
		return "", errors.New("message was empty")
	}

	return string(b), nil
}
