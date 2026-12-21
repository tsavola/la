// Copyright (c) 2026 Timo Savola
// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"import.name/confi"
	"import.name/la"
)

const configFile = "${XDG_CONFIG_HOME}/la/config.toml"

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
		sessionID  bool
		cont       bool
		history    bool
	)

	flag.Var(confi.Assigner(&agent.Config), "o", "set config option (path.to.key=value)")
	flag.BoolVar(&quiet, "q", false, "less verbosity")
	flag.BoolVar(&verbose, "v", false, "more verbosity")
	flag.BoolVar(&sessionID, "session", false, "print active session id, or activate a session")
	flag.BoolVar(&newSession, "new", false, "start new blank session")
	flag.BoolVar(&agent.BTW, "btw", false, "ephemeral clone; don't update session state")
	flag.BoolVar(&cont, "c", false, "alias for -continue")
	flag.BoolVar(&cont, "continue", false, "don't wait for input")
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

	if err := main2(agent, sessionID, newSession, cont, history); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", os.Args[0], err)
		os.Exit(1)
	}
}

func main2(agent *la.Agent, sessionID, newSession, cont, history bool) error {
	if sessionID {
		switch len(flag.Args()) {
		case 0:
			session, err := agent.OpenSession(".")
			if err != nil {
				return err
			}
			fmt.Println(session.ID)
			return nil

		case 1:
			id, err := strconv.ParseUint(flag.Args()[0], 10, 64)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s -session: %v\n", os.Args[0], err)
				os.Exit(2)
			}
			return agent.SetActiveSession(".", id)

		default:
			fmt.Fprintf(os.Stderr, "%s -session: wrong number of arguments\n", os.Args[0])
			os.Exit(2)
		}
	}

	var (
		session *la.Session
		err     error
	)
	if !newSession {
		session, err = agent.OpenSession(".")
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

	if agent.Provider.BaseURL == "" && agent.Provider.APIKey == "" {
		fmt.Fprintf(os.Stderr, "%s: provider.baseurl or provider.apikey must be set\n", os.Args[0])
		os.Exit(2)
	}

	var input string
	if len(flag.Args()) > 0 {
		input = strings.Join(flag.Args(), " ")
	} else if !cont {
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		input = string(b)
	}

	return session.Run(input)
}
