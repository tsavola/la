// Copyright (c) 2026 Timo Savola
// SPDX-License-Identifier: BSD-3-Clause

package la

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"unicode/utf8"

	"charm.land/glamour/v2"
	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/responses"
	"golang.org/x/term"
)

const (
	coreFile          = ".la.core"
	sessionFile       = ".la.session"
	defaultSBCL       = "sbcl"
	defaultBubblewrap = "bwrap"
	stdoutLimit       = 10000
)

type Agent struct {
	Config
}

type Config struct {
	Verbosity int // -1 = quiet, 1 = verbose.
	Unstyled  bool

	Provider struct {
		BaseURL string
		APIKey  string
		Headers []string
	}

	Model struct {
		Name string
	}

	Reasoning struct {
		Effort string
	}

	SBCL struct {
		Command string
	}

	Bubblewrap struct {
		Command    string
		Options    []string
		InitScript string
	}

	Glamour struct {
		Style string
	}
}

type session struct {
	Messages []responses.ResponseInputItemUnionParam
	Usage    sessionUsage
	dirty    bool
}

type sessionUsage struct {
	InputTokens      int64
	CachedTokens     int64
	CacheWriteTokens int64
	OutputTokens     int64
	ReasoningTokens  int64 // Recorded but not currently displayed.
	TotalTokens      int64
	Responses        int64
	MissingResponses int64
}

type callResult struct {
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
}

const instructions = `
You are an agent. Do agentic tasks by writing Common Lisp (SBCL) expressions and evaluating them using the "codemode" tool. Enhance your agentic capabilities by defining, modifying and replacing Lisp functions. Use Lisp data structures to store, modify and retrieve your working state. Lisp expressions must explicitly print values for you to see. The result value isn't printed by default.

Your agent sandbox has write access only to the current directory. It is for project result artifacts, not temporary files. Use the persistent Lisp state for intermediate information.

Before defining a helper, search CL-USER for an existing one to reuse or extend.

You must conserve tokens and your context. Take advantage of the homoiconic and persistent nature of Lisp. Call the codemode tool with terse Lisp expressions to do incremental edits of agent state and functionality. Use (function-lambda-expression #'name) to get Lambda form of a function you defined earlier, transform it programmatically, and use (compile 'name lambda-expression).

Extract only the information you need to see by printing specific values in Lisp expressions. stdout is limited to approximately 10000 bytes; stderr is unlimited. Take advantage of last value variables *, ** and *** to refer to previous evaluation results.

These instructions apply only to the codemode tool expressions. The requirements of the project artifacts are distinct from codemode tool usage while working on the project.

Read instructions from ~/.agents/AGENTS.md, ./AGENTS.md and ~/.agents/skills.
`

var tools = []responses.ToolUnionParam{{
	OfFunction: &responses.FunctionToolParam{
		Name:        "codemode",
		Description: openai.String("Evaluates Common Lisp expressions inside progn form. Returns stdout and stderr."),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"expressions": map[string]string{
					"type": "string",
				},
			},
			"required": []string{"expressions"},
		},
	},
}}

//go:embed codemode.lisp
var codemodeLisp []byte

var (
	newline    = regexp.MustCompile(`\n`)
	multispace = regexp.MustCompile(`\s\s+`)
)

func (agent *Agent) Run(input string) error {
	if agent.SBCL.Command == "" {
		agent.SBCL.Command = defaultSBCL
	}
	if agent.Bubblewrap.Command == "" {
		agent.Bubblewrap.Command = defaultBubblewrap
	}

	sbclScript := fmt.Sprintf("%s --core %s --noinform --script /codemode.lisp\n", agent.SBCL.Command, coreFile)

	if agent.Bubblewrap.InitScript != "" {
		b, err := os.ReadFile(os.ExpandEnv(agent.Bubblewrap.InitScript))
		if err != nil {
			return err
		}
		sbclScript = fmt.Sprintf("%s\n%s", b, sbclScript)
	}

	width, _, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil || width < 5 {
		width = 80
	}
	suffixlen := (width - 3) / 2
	prefixlen := width - 3 - suffixlen

	homedir := os.Getenv("HOME")

	workdir, err := os.Getwd()
	if err != nil {
		return err
	}

	bwrapOpts := append(append([]string{
		"--die-with-parent",
		"--unshare-all",
		"--dev", "/dev",
		"--proc", "/proc",
		"--ro-bind", "/etc/localtime", "/etc/localtime",
		"--ro-bind", "/usr", "/usr",
		"--symlink", "usr/bin", "/bin",
		"--symlink", "usr/lib", "/lib",
		"--symlink", "usr/lib64", "/lib64",
		"--symlink", "usr/sbin", "/sbin",
		"--dir", "/tmp",
		"--dir", "/var/tmp",
		"--dir", homedir,
	}, agent.Bubblewrap.Options...),
		[]string{
			"--ro-bind-data", "3", "/codemode.lisp", // See SBCL invocation ExtraFiles.
			"--bind", workdir, workdir,
			"--chdir", workdir,
			"/bin/sh", "-eu", "-c", sbclScript, "sh",
		}...)

	options := openai.DefaultClientOptions()
	if agent.Provider.BaseURL != "" {
		options = append(options, option.WithBaseURL(agent.Provider.BaseURL))
	}
	if agent.Provider.APIKey != "" {
		options = append(options, option.WithAPIKey(agent.Provider.APIKey))
	}
	for _, s := range agent.Provider.Headers {
		parts := strings.SplitN(s, ":", 2)
		k := strings.TrimSpace(parts[0])
		if len(parts) != 2 || k == "" {
			return fmt.Errorf("bad HTTP header configuration syntax: %q", s)
		}
		v := strings.TrimSpace(parts[1])
		options = append(options, option.WithHeader(k, v))
	}
	client := openai.NewClient(options...)

	if _, err := os.Stat(coreFile); errors.Is(err, os.ErrNotExist) {
		cmd := exec.Command(agent.SBCL.Command, "--noinform", "--eval", fmt.Sprintf("(save-lisp-and-die \"%s\")", coreFile))
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return err
		}
	}

	sess, err := loadSession()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	codemodeFile, err := os.CreateTemp("", "codemode-*.lisp")
	if err != nil {
		return err
	}
	defer codemodeFile.Close()
	_ = os.Remove(codemodeFile.Name()) // Just need the file descriptor.
	if _, err := codemodeFile.Write(codemodeLisp); err != nil {
		return err
	}

	if input != "" {
		sess.Messages = append(sess.Messages, responses.ResponseInputItemUnionParam{
			OfMessage: &responses.EasyInputMessageParam{
				Type: responses.EasyInputMessageTypeMessage,
				Role: responses.EasyInputMessageRoleUser,
				Content: responses.EasyInputMessageContentUnionParam{
					OfString: openai.String(input),
				},
			},
		})
	}

	var errs []error

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

loop:
	for {
		response, err := client.Responses.New(ctx, responses.ResponseNewParams{
			Model:        agent.Model.Name,
			Instructions: openai.String(instructions),
			Tools:        tools,
			Reasoning:    openai.ReasoningParam{Effort: openai.ReasoningEffort(agent.Reasoning.Effort)},
			Input:        responses.ResponseNewParamsInputUnion{OfInputItemList: sess.Messages},
		})
		if err == nil {
			sess.recordUsage(response.RawJSON())
		}

		select {
		case <-ctx.Done():
			break loop
		default:
		}
		if err != nil {
			errs = append(errs, err)
			break
		}

		for _, item := range response.Output {
			if item.Role == "" {
				item.Role = "assistant"
			}

			var inputItem responses.ResponseInputItemUnionParam
			if err := json.Unmarshal([]byte(item.RawJSON()), &inputItem); err != nil {
				panic(err)
			}
			sess.Messages = append(sess.Messages, inputItem)
			sess.dirty = true
		}

		called := false

		for _, item := range response.Output {
			if item.Type == "reasoning" && agent.Verbosity >= 0 {
				fmt.Println("Reasoning")
			}

			for _, i := range item.Content {
				if i.Type == "output_text" {
					if err := writeTextTo(os.Stdout, agent, i.Text); err != nil {
						return err
					}
				}
			}

			if call := item.AsFunctionCall(); item.Type == "function_call" && call.Name == "codemode" {
				exprs, err := getCodemodeExpressions(os.Stdout, agent, call.Arguments, width, prefixlen, suffixlen)
				if err != nil {
					return err
				}

				var stdout, stderr bytes.Buffer

				cmd := exec.Command(agent.Bubblewrap.Command, bwrapOpts...)
				cmd.Stdin = bytes.NewBufferString(fmt.Sprintf("(progn %s)", exprs))
				cmd.Stdout = &stdout
				cmd.Stderr = &stderr

				if _, err := codemodeFile.Seek(0, io.SeekStart); err != nil {
					errs = append(errs, err)
					break loop
				}
				cmd.ExtraFiles = []*os.File{codemodeFile}

				if err := cmd.Run(); err != nil {
					io.Copy(os.Stderr, &stderr)
					errs = append(errs, err)
					break loop
				}

				stdoutText := truncateStdout(stdout.String())
				if len(stdoutText) < stdout.Len() {
					if stderr.Len() > 0 {
						stderr.WriteString("\n\n")
					}
					fmt.Fprintf(&stderr, "stdout was truncated from %d to %d bytes", stdout.Len(), len(stdoutText))
				}

				output, err := json.Marshal(&callResult{
					Stdout: stdoutText,
					Stderr: stderr.String(),
				})
				if err != nil {
					panic(err)
				}
				if agent.Verbosity >= 1 {
					fmt.Println("Result:", string(output))
				}

				sess.Messages = append(sess.Messages, responses.ResponseInputItemUnionParam{
					OfFunctionCallOutput: &responses.ResponseInputItemFunctionCallOutputParam{
						Type:   "function_call_output",
						CallID: openai.String(call.CallID),
						Output: responses.ResponseInputItemFunctionCallOutputOutputUnionParam{
							OfString: openai.String(string(output)),
						},
					},
				})
				sess.dirty = true

				called = true
			}
		}

		if err := saveSession(sess); err != nil {
			errs = append(errs, err)
			break
		}

		if !called {
			break
		}

		select {
		case <-ctx.Done():
			break loop
		default:
		}
	}

	if err := saveSession(sess); err != nil {
		errs = append(errs, err)
	}

	uncached := max(int64(0), sess.Usage.InputTokens-sess.Usage.CachedTokens-sess.Usage.CacheWriteTokens)
	fmt.Printf("↑%s ↓%s R%s W%s", shortCount(uncached), shortCount(sess.Usage.OutputTokens), shortCount(sess.Usage.CachedTokens), shortCount(sess.Usage.CacheWriteTokens))
	if sess.Usage.MissingResponses > 0 {
		fmt.Printf(" !usage:%s", shortCount(sess.Usage.MissingResponses))
	}
	fmt.Println()

	return errors.Join(errs...)
}

func (agent *Agent) WriteHistoryTo(w io.Writer) error {
	sess, err := loadSession()
	if err != nil {
		return err
	}

	for _, item := range sess.Messages {
		switch {
		case item.OfMessage != nil:
			if _, err := fmt.Fprintln(w, item.OfMessage.Content.OfString.Value+"\n"); err != nil {
				return err
			}

		case item.OfOutputMessage != nil:
			for _, i := range item.OfOutputMessage.Content {
				if err := writeTextTo(w, agent, i.OfOutputText.Text); err != nil {
					return err
				}
			}

		case item.OfFunctionCall != nil:
			if item.OfFunctionCall.Name == "codemode" {
				if _, err := getCodemodeExpressions(os.Stdout, agent, item.OfFunctionCall.Arguments, -1, -1, -1); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

func loadSession() (*session, error) {
	sess := new(session)

	b, err := os.ReadFile(sessionFile)
	if err != nil {
		return nil, err
	}

	if err := json.Unmarshal(b, sess); err != nil {
		return nil, err
	}

	return sess, nil
}

func saveSession(sess *session) error {
	if !sess.dirty {
		return nil
	}
	b, err := json.Marshal(sess)
	if err != nil {
		return err
	}
	if err := os.WriteFile(sessionFile, b, 0o644); err != nil {
		return err
	}
	sess.dirty = false
	return nil
}

func (sess *session) recordUsage(raw string) {
	var response struct {
		Usage *struct {
			InputTokens  int64 `json:"input_tokens"`
			InputDetails struct {
				CachedTokens     int64 `json:"cached_tokens"`
				CacheWriteTokens int64 `json:"cache_write_tokens"`
			} `json:"input_tokens_details"`
			OutputTokens  int64 `json:"output_tokens"`
			OutputDetails struct {
				ReasoningTokens int64 `json:"reasoning_tokens"`
			} `json:"output_tokens_details"`
			TotalTokens int64 `json:"total_tokens"`
		} `json:"usage"`
	}

	sess.dirty = true

	if json.Unmarshal([]byte(raw), &response) != nil || response.Usage == nil {
		sess.Usage.MissingResponses++
		return
	}

	u := response.Usage
	sess.Usage.Responses++
	sess.Usage.InputTokens += u.InputTokens
	sess.Usage.CachedTokens += u.InputDetails.CachedTokens
	sess.Usage.CacheWriteTokens += u.InputDetails.CacheWriteTokens
	sess.Usage.OutputTokens += u.OutputTokens
	sess.Usage.ReasoningTokens += u.OutputDetails.ReasoningTokens
	sess.Usage.TotalTokens += u.TotalTokens
}

func shortCount(n int64) string {
	if n > -1000 && n < 1000 {
		return fmt.Sprint(n)
	}

	value := float64(n)
	sign := ""
	if value < 0 {
		sign = "-"
		value = -value
	}

	suffixes := []string{"", "k", "M", "G", "T", "P", "E"}
	i := 0
	for value >= 999.5 && i < len(suffixes)-1 {
		value /= 1000
		i++
	}

	if value < 10 {
		return fmt.Sprintf("%s%.1f%s", sign, value, suffixes[i])
	}

	return fmt.Sprintf("%s%.0f%s", sign, value, suffixes[i])
}

func getCodemodeExpressions(w io.Writer, agent *Agent, arguments string, width, prefixlen, suffixlen int) (exprs string, err error) {
	var args map[string]any
	json.Unmarshal([]byte(arguments), &args)
	exprs = fmt.Sprint(args["expressions"])

	if agent.Verbosity == 0 {
		e := newline.ReplaceAllString(exprs, " ")
		e = multispace.ReplaceAllString(e, " ")
		n := utf8.RuneCountInString(e)
		if width < 0 || n < width {
			_, err = fmt.Fprintln(w, e)
		} else {
			b := bytes.NewBuffer(nil)
			for i, c := range e {
				switch {
				case i < prefixlen:
					fmt.Fprintf(b, "%c", c)
				case i == prefixlen:
					fmt.Fprint(b, " ")
				case i == prefixlen+1:
					fmt.Fprint(b, "…")
				case i == prefixlen+2:
					fmt.Fprint(b, " ")
				case i >= n-suffixlen:
					fmt.Fprintf(b, "%c", c)
				}
			}
			fmt.Fprintln(b)
			_, err = io.Copy(w, b)
		}
	} else if agent.Verbosity >= 1 {
		_, err = fmt.Fprintf(w, "Evaluate: %s\n", exprs)
	}
	return
}

func writeTextTo(w io.Writer, agent *Agent, text string) error {
	if text == "" {
		return nil
	}

	var (
		style = !agent.Unstyled
		out   string
		err   error
	)

	if style {
		out, err = glamour.Render(text, agent.Glamour.Style)
		style = err == nil
	}
	if !style {
		out = text + "\n"
	}

	if _, err := fmt.Fprint(w, out); err != nil {
		return err
	}

	return nil
}

func truncateStdout(text string) string {
	if len(text) <= stdoutLimit {
		return text
	}

	end := stdoutLimit
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end++
	}
	return text[:end]
}
