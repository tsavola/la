// Copyright (c) 2026 Timo Savola
// SPDX-License-Identifier: BSD-3-Clause

package la

import (
	"bytes"
	_ "embed"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"charm.land/glamour/v2"
	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/responses"
	"golang.org/x/term"

	. "import.name/type/context"
)

var ErrSessionNotFound = errors.New("session not found")

const (
	sessionsDir       = "${HOME}/.la/sessions"
	workdirsDir       = "${HOME}/.la/workdirs"
	sessionFile       = "session.json" // Absolute path: sessionsDir/ID/sessionFile
	sessionCoresDir   = "cores"        // Absolute path: sessionsDir/ID/sessionCoresDir
	sessionSandboxDir = "sandbox"      // Absolute path: sessionsDir/ID/sessionSandboxDir
	workdirStateFile  = "$.json"       // Absolute path: workdirsDir/PATH/workdirStateFile
	stdoutLimit       = 10000
)

type Agent struct {
	Config
	BTW bool
}

type Session struct {
	*Agent
	ID          uint64
	workdir     string
	sessionFile string
	coresDir    string
	sandboxDir  string
	state       SessionState
	dirty       bool
}

type SessionState struct {
	Core     uint64
	Messages []responses.ResponseInputItemUnionParam
	Points   []SessionPoint
	Usage    SessionUsage
}

type SessionPoint struct {
	MessageCount int
	Core         uint64
}

type SessionUsage struct {
	InputTokens      int64
	CachedTokens     int64
	CacheWriteTokens int64
	OutputTokens     int64
	ReasoningTokens  int64 // Recorded but not currently displayed.
	TotalTokens      int64
	Responses        int64
	MissingResponses int64
}

type WorkdirState struct {
	Sessions []uint64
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

var (
	//go:embed baseinit.lisp
	baseinitLisp []byte

	//go:embed codemode.lisp
	codemodeLisp []byte
)

var (
	newline    = regexp.MustCompile(`\n`)
	multispace = regexp.MustCompile(`\s\s+`)
)

func stringID(id uint64) string {
	return strconv.FormatUint(id, 10)
}

func parseID(s string) (uint64, error) {
	return strconv.ParseUint(s, 10, 64)
}

func getLatestID(dir string) (uint64, error) {
	d, err := os.Open(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	defer d.Close()

	entries, err := d.ReadDir(0)
	if err != nil {
		return 0, err
	}

	var maxID uint64
	for _, e := range entries {
		if n, err := parseID(e.Name()); err == nil && n > maxID {
			maxID = n
		}
	}

	return maxID, nil
}

func findSessionID(workdirStateDir, sessionKey string) (uint64, error) {
	if delta, err := strconv.Atoi(sessionKey); err == nil && delta < 0 {
		state := new(WorkdirState)

		if b, err := os.ReadFile(path.Join(workdirStateDir, workdirStateFile)); err == nil {
			if err := json.Unmarshal(b, state); err != nil {
				return 0, err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return 0, err
		}

		index := len(state.Sessions) - 1 + delta
		if index < 0 {
			return 0, fmt.Errorf("relative workdir session %d (index %d) out of bounds", delta, index)
		}

		sessionKey = strconv.FormatUint(state.Sessions[index], 10)
	}

	realSessionsDir, err := filepath.EvalSymlinks(os.ExpandEnv(sessionsDir))
	if err != nil {
		return 0, err
	}

	sessionDir, err := filepath.EvalSymlinks(path.Join(realSessionsDir, sessionKey))
	if err != nil {
		return 0, err
	}

	if path.Dir(sessionDir) != realSessionsDir {
		return 0, fmt.Errorf("session %q does not point to a directory in %s", sessionKey, sessionsDir)
	}

	return parseID(path.Base(sessionDir))
}

const pathSeparator = string(os.PathSeparator)

func getWorkdir(dir string) (workdir, workdirStateDir string, err error) {
	workdir, err = filepath.Abs(dir)
	if err != nil {
		return
	}

	// /foo/bar -> {"foo", "bar"}
	components := strings.Split(strings.Trim(workdir, pathSeparator), pathSeparator)

	// Rename $-prefixed directory names to avoid collisions: $foo -> $$foo
	for i := range components {
		if strings.HasPrefix(components[i], "$") {
			components[i] = "$" + components[i]
		}
	}

	workdirStateDir = path.Join(os.ExpandEnv(workdirsDir), strings.Join(components, pathSeparator))
	return
}

func setWorkdirSession(workdirStateDir string, sessionID uint64) error {
	stateFile := path.Join(workdirStateDir, workdirStateFile)
	state := new(WorkdirState)

	if b, err := os.ReadFile(stateFile); err == nil {
		if err := json.Unmarshal(b, state); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	state.Sessions = slices.Insert(state.Sessions, 0, sessionID)

	b, err := json.Marshal(state)
	if err != nil {
		panic(err)
	}

	return os.WriteFile(stateFile, b, 0o600)
}

func NewAgent() *Agent {
	return &Agent{
		Config: DefaultConfig(),
	}
}

func (agent *Agent) NewSession(workdir string) (*Session, error) {
	workdir, workdirStateDir, err := getWorkdir(workdir)
	if err != nil {
		return nil, err
	}

	if err := os.MkdirAll(os.ExpandEnv(sessionsDir), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	if err := os.MkdirAll(workdirStateDir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}

	sessionID, sessionDir, err := newSessionDir()
	if err != nil {
		return nil, err
	}

	if err := setWorkdirSession(workdirStateDir, sessionID); err != nil {
		return nil, err
	}

	return newSession(agent, sessionDir, workdir)
}

func (agent *Agent) OpenActiveSession(workdir string) (*Session, error) {
	workdir, workdirStateDir, err := getWorkdir(workdir)
	if err != nil {
		return nil, err
	}

	state := new(WorkdirState)

	b, err := os.ReadFile(path.Join(workdirStateDir, workdirStateFile))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w for directory %s", ErrSessionNotFound, workdir)
		}
		return nil, err
	}
	if err := json.Unmarshal(b, state); err != nil {
		return nil, err
	}

	session, err := newSession(agent, path.Join(os.ExpandEnv(sessionsDir), stringID(state.Sessions[0])), workdir)
	if err != nil {
		return nil, err
	}

	if err := session.loadIfExist(); err != nil {
		return nil, err
	}

	return session, nil
}

func (agent *Agent) OpenSession(workdir, sessionKey string) (*Session, error) {
	workdir, workdirStateDir, err := getWorkdir(workdir)
	if err != nil {
		return nil, err
	}

	sessionID, err := findSessionID(workdirStateDir, sessionKey)
	if err != nil {
		return nil, err
	}

	session, err := newSession(agent, path.Join(os.ExpandEnv(sessionsDir), stringID(sessionID)), workdir)
	if err != nil {
		return nil, err
	}

	if err := session.loadIfExist(); err != nil {
		return nil, err
	}

	return session, nil
}

func (agent *Agent) SetActiveSession(workdir, sessionKey string) error {
	workdir, workdirStateDir, err := getWorkdir(workdir)
	if err != nil {
		return err
	}

	sessionID, err := findSessionID(workdirStateDir, sessionKey)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(workdirStateDir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}

	stateFile := path.Join(workdirStateDir, workdirStateFile)
	state := new(WorkdirState)

	if b, err := os.ReadFile(stateFile); err == nil {
		if err := json.Unmarshal(b, state); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	state.Sessions = slices.Insert(state.Sessions, 0, sessionID)

	b, err := json.Marshal(state)
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(stateFile, b, 0o600); err != nil {
		return err
	}

	return nil
}

func newSessionDir() (sessionID uint64, sessionDir string, err error) {
	realSessionsDir := os.ExpandEnv(sessionsDir)

	for range 5 {
		previousID, err := getLatestID(realSessionsDir)
		if err != nil {
			return 0, "", err
		}

		id := previousID + 11 + rand.Uint64N(7) // Make subsequent ids look different.
		dir := path.Join(realSessionsDir, stringID(id))

		if err := os.Mkdir(dir, 0o700); err == nil {
			return id, dir, nil
		} else if !errors.Is(err, fs.ErrExist) {
			return 0, "", err
		}
	}

	return 0, "", errors.New("race condition")
}

func newSession(agent *Agent, sessionDir, workdir string) (*Session, error) {
	id, err := parseID(path.Base(sessionDir))
	if err != nil {
		return nil, err
	}

	coresDir := path.Join(sessionDir, sessionCoresDir)
	if err := os.Mkdir(coresDir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}

	sandboxDir := path.Join(sessionDir, sessionSandboxDir)
	if err := os.Mkdir(sandboxDir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}

	return &Session{
		Agent:       agent,
		ID:          id,
		workdir:     workdir,
		sessionFile: path.Join(sessionDir, sessionFile),
		coresDir:    coresDir,
		sandboxDir:  sandboxDir,
	}, nil
}

func (session *Session) AddName(name string) error {
	realSessionsDir, err := filepath.EvalSymlinks(os.ExpandEnv(sessionsDir))
	if err != nil {
		return err
	}

	symlink, err := filepath.Abs(path.Join(realSessionsDir, name))
	if err != nil {
		return err
	}

	if path.Dir(symlink) != realSessionsDir || strings.ContainsRune(name, os.PathSeparator) || strings.HasPrefix(name, ".") {
		return fmt.Errorf("bad session name: %q", name)
	}

	if _, err := os.Lstat(symlink); err == nil {
		os.Remove(symlink)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	return os.Symlink(stringID(session.ID), symlink)
}

func (session *Session) Clone(ctx Context, full bool) error {
	if len(session.state.Points) == 0 {
		return errors.New("session is empty")
	}

	if full {
		if err := compressCores(ctx, session.coresDir, session.state.Core, session.Compression); err != nil {
			return err
		}
	}

	return session.fork(ctx, len(session.state.Points)-1, full)
}

// Fork interprets point 0 as start of session.
func (session *Session) Fork(ctx Context, point int) error {
	index, err := session.pointAsIndex(point)
	if err != nil {
		return err
	}

	return session.fork(ctx, index, true)
}

func (session *Session) fork(ctx Context, pointIndex int, full bool) error {
	point := session.state.Points[pointIndex]

	newID, newDir, err := newSessionDir()
	if err != nil {
		return err
	}

	newCoresDir := path.Join(newDir, sessionCoresDir)
	if err := os.Mkdir(newCoresDir, 0o700); err != nil {
		return err
	}

	newSandboxDir := path.Join(newDir, sessionSandboxDir)
	if err := os.Mkdir(newSandboxDir, 0o700); err != nil {
		return err
	}

	if full {
		for core := range point.Core + 1 {
			if err := os.Link(session.corePath(core)+compressedSuffix, path.Join(newCoresDir, stringID(core))+compressedSuffix); err != nil {
				return err
			}
		}

		if err := linkOrDecompress(session.coresDir, point.Core, newCoresDir, stringID(point.Core), session.Compression); err != nil {
			return err
		}

		session.state = SessionState{
			Core:     point.Core,
			Messages: session.state.Messages[:point.MessageCount],
			Points:   session.state.Points[:pointIndex+1],
		}
	} else {
		if err := linkOrDecompress(session.coresDir, point.Core, newCoresDir, "0", session.Compression); err != nil {
			return err
		}

		session.state = SessionState{}
	}

	session.ID = newID
	session.sessionFile = path.Join(newDir, sessionFile)
	session.coresDir = newCoresDir
	session.sandboxDir = newSandboxDir
	session.dirty = true

	if err := session.save(true); err != nil {
		return err
	}

	_, workdirStateDir, err := getWorkdir(session.workdir)
	if err != nil {
		return err
	}

	if err := setWorkdirSession(workdirStateDir, newID); err != nil {
		return err
	}

	return compressCores(ctx, session.coresDir, session.state.Core, session.Compression)
}

// Rewind interprets point 0 as start of session.
func (session *Session) Rewind(ctx Context, point int) error {
	index, err := session.pointAsIndex(point)
	if err != nil {
		return err
	}

	p := session.state.Points[index]

	if err := decompressIfNotExist(session.coresDir, p.Core, session.Compression); err != nil {
		return err
	}

	oldCore := session.state.Core

	session.state = SessionState{
		Core:     p.Core,
		Messages: session.state.Messages[:p.MessageCount],
		Points:   session.state.Points[:index+1],
	}
	session.dirty = true

	if err := session.save(false); err != nil {
		return err
	}

	for core := p.Core + 1; core <= oldCore; core++ {
		filename := session.corePath(core)
		os.Remove(filename)
		os.Remove(filename + compressedSuffix)
	}

	return nil
}

func (session *Session) pointAsIndex(point int) (int, error) {
	if point >= 0 {
		if point >= len(session.state.Points) {
			return 0, fmt.Errorf("session point index %d out of bounds", point)
		}
		return point, nil
	}

	i := len(session.state.Points) + point
	if i < 0 {
		return 0, fmt.Errorf("session point offset %d (index %d) out of bounds", point, i)
	}
	return i, nil
}

func (session *Session) Run(ctx Context, input string) error {
	sandboxCoresDir, err := os.MkdirTemp(session.sandboxDir, "cores-*")
	if err != nil {
		return err
	}
	defer func() {
		if err := os.RemoveAll(sandboxCoresDir); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}()

	sbclQuoted := make([]string, 0, len(session.SBCL.Command))
	for _, s := range session.SBCL.Command {
		sbclQuoted = append(sbclQuoted, "'"+strings.ReplaceAll(s, `'`, `'\''`)+"'")
	}
	sbclScript := fmt.Sprintf("%s --core /agent/cores/load --noinform --script /agent/codemode.lisp\n", strings.Join(sbclQuoted, " "))

	if session.Bubblewrap.InitScript != "" {
		b, err := os.ReadFile(os.ExpandEnv(session.Bubblewrap.InitScript))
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

	bwrapOpts := slices.Concat(
		slices.Clip(session.Bubblewrap.Command[1:]),
		[]string{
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
			"--dir", os.Getenv("HOME"),
		},
		session.Bubblewrap.Options,
		[]string{
			"--ro-bind-data", "3", "/agent/codemode.lisp", // See SBCL invocation ExtraFiles.
			"--bind", sandboxCoresDir, "/agent/cores",
			"--bind", session.workdir, session.workdir,
			"--chdir", session.workdir,
			"/bin/sh", "-eu", "-c", sbclScript, "sh",
		},
	)

	options := openai.DefaultClientOptions()
	if session.Provider.BaseURL != "" {
		options = append(options, option.WithBaseURL(session.Provider.BaseURL))
	}
	if session.Provider.APIKey != "" {
		options = append(options, option.WithAPIKey(session.Provider.APIKey))
	}
	for _, s := range session.Provider.Headers {
		parts := strings.SplitN(s, ":", 2)
		k := strings.TrimSpace(parts[0])
		if len(parts) != 2 || k == "" {
			return fmt.Errorf("bad HTTP header configuration syntax: %q", s)
		}
		v := strings.TrimSpace(parts[1])
		options = append(options, option.WithHeader(k, v))
	}
	client := openai.NewClient(options...)

	if session.state.Core == 0 {
		if _, err := os.Stat(session.corePath(session.state.Core)); errors.Is(err, os.ErrNotExist) {
			cmd := exec.Command(session.SBCL.Command[0], append(slices.Clip(session.SBCL.Command[1:]), []string{"--noinform", "--script", "/dev/stdin"}...)...)
			cmd.Dir = session.coresDir
			cmd.Stdin = bytes.NewBuffer(baseinitLisp)
			cmd.Stderr = os.Stderr
			if err := cmd.Run(); err != nil {
				return err
			}
		}

		if err := session.save(true); err != nil {
			return err
		}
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
		session.state.Messages = append(session.state.Messages, responses.ResponseInputItemUnionParam{
			OfMessage: &responses.EasyInputMessageParam{
				Type: responses.EasyInputMessageTypeMessage,
				Role: responses.EasyInputMessageRoleUser,
				Content: responses.EasyInputMessageContentUnionParam{
					OfString: openai.String(input),
				},
			},
		})
	}

	if len(session.state.Messages) == 0 {
		return nil
	}

	var errs []error

	coreLoadFile := path.Join(sandboxCoresDir, "load")
	coreSaveFile := path.Join(sandboxCoresDir, "save")
	coreAdded := false

loop:
	for {
		response, err := client.Responses.New(ctx, responses.ResponseNewParams{
			Model:        session.Model.Name,
			Instructions: openai.String(instructions),
			Tools:        tools,
			Reasoning:    openai.ReasoningParam{Effort: openai.ReasoningEffort(session.Reasoning.Effort)},
			Input:        responses.ResponseNewParamsInputUnion{OfInputItemList: session.state.Messages},
		})
		if err == nil {
			session.recordUsage(response.RawJSON())
		}
		select {
		case <-ctx.Done():
			break loop
		default:
		}
		if err != nil {
			if apierr, ok := errors.AsType[*responses.Error](err); ok && apierr.Response != nil {
				b, readerr := io.ReadAll(apierr.Response.Body)
				b = bytes.TrimSpace(b)
				if readerr == nil && len(b) > 0 {
					err = fmt.Errorf("%w (%s)", err, string(b))
				}
			}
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
			session.state.Messages = append(session.state.Messages, inputItem)
			session.dirty = true
		}

		called := false

		for _, item := range response.Output {
			if item.Type == "reasoning" && session.Verbosity >= 1 {
				fmt.Println("Reasoning")
			}

			for _, i := range item.Content {
				if i.Type == "output_text" {
					if err := writeTextTo(os.Stdout, i.Text, &session.Config); err != nil {
						errs = append(errs, err)
						break loop
					}
				}
			}

			if call := item.AsFunctionCall(); item.Type == "function_call" && call.Name == "codemode" {
				exprs, err := getCodemodeExpressions(os.Stdout, call.Arguments, &session.Config, width, prefixlen, suffixlen)
				if err != nil {
					errs = append(errs, err)
					break loop
				}

				if err := removeIfExist(coreLoadFile); err != nil {
					errs = append(errs, err)
					break loop
				}

				if session.BTW && coreAdded {
					if err := os.Rename(coreSaveFile, coreLoadFile); err != nil {
						errs = append(errs, err)
						break loop
					}
				} else {
					if err := os.Link(session.corePath(session.state.Core), coreLoadFile); err != nil {
						errs = append(errs, err)
						break loop
					}
				}

				if err := removeIfExist(coreSaveFile); err != nil {
					errs = append(errs, err)
					break loop
				}

				var stdout, stderr bytes.Buffer

				cmd := exec.Command(session.Bubblewrap.Command[0], bwrapOpts...)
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
				if session.Verbosity >= 1 {
					fmt.Println("Result:", string(output))
				}

				session.state.Messages = append(session.state.Messages, responses.ResponseInputItemUnionParam{
					OfFunctionCallOutput: &responses.ResponseInputItemFunctionCallOutputParam{
						Type:   "function_call_output",
						CallID: openai.String(call.CallID),
						Output: responses.ResponseInputItemFunctionCallOutputOutputUnionParam{
							OfString: openai.String(string(output)),
						},
					},
				})
				session.dirty = true

				called = true

				if !session.BTW {
					core := session.state.Core
					if !coreAdded {
						core++
					}

					if err := os.Rename(coreSaveFile, session.corePath(core)); err != nil {
						errs = append(errs, err)
						break loop
					}

					if !coreAdded {
						session.state.Core = core
						session.dirty = true
						coreAdded = true
					}
				}
			}
		}

		if err := session.save(false); err != nil {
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

	if err := session.save(true); err != nil {
		errs = append(errs, err)
	}

	uncached := max(int64(0), session.state.Usage.InputTokens-session.state.Usage.CachedTokens-session.state.Usage.CacheWriteTokens)
	fmt.Printf("↑%s ↓%s R%s W%s", shortCount(uncached), shortCount(session.state.Usage.OutputTokens), shortCount(session.state.Usage.CachedTokens), shortCount(session.state.Usage.CacheWriteTokens))
	if session.state.Usage.MissingResponses > 0 {
		fmt.Printf(" !usage:%s", shortCount(session.state.Usage.MissingResponses))
	}
	fmt.Println()

	return errors.Join(errs...)
}

func (session *Session) Log(ctx Context) error {
	if !session.Config.Log.Pager {
		return session.WriteLogTo(os.Stdout)
	}

	cmd := exec.CommandContext(ctx, session.Pager.Command[0], session.Pager.Command[1:]...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer func() {
		if stdin != nil {
			stdin.Close()
		}
	}()

	kill := true
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		if kill {
			cmd.Process.Kill()
		}
	}()

	if err := session.WriteLogTo(stdin); err != nil {
		return err
	}

	err = stdin.Close()
	stdin = nil
	kill = false
	if err != nil {
		return err
	}

	return cmd.Wait()
}

func (session *Session) WriteLogTo(w io.Writer) error {
	messagePoints := make(map[int]int, len(session.state.Points)) // Message index mapped to point index.
	for i, x := range session.state.Points {
		messagePoints[x.MessageCount] = i
	}

	for i, item := range session.state.Messages {
		if pointIndex, found := messagePoints[i]; found {
			fmt.Fprintf(w, "--- Point #%d %d ---\n\n", pointIndex, -(len(session.state.Points) - 1 - pointIndex))
		}

		switch {
		case item.OfMessage != nil:
			if _, err := fmt.Fprintln(w, item.OfMessage.Content.OfString.Value+"\n"); err != nil {
				return err
			}

		case item.OfOutputMessage != nil:
			for _, i := range item.OfOutputMessage.Content {
				if err := writeTextTo(w, i.OfOutputText.Text, &session.Config); err != nil {
					return err
				}
			}

		case item.OfFunctionCall != nil:
			if item.OfFunctionCall.Name == "codemode" {
				if _, err := getCodemodeExpressions(w, item.OfFunctionCall.Arguments, &session.Config, -1, -1, -1); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

func (session *Session) corePath(core uint64) string {
	return path.Join(session.coresDir, stringID(core))
}

func (session *Session) loadIfExist() error {
	if b, err := os.ReadFile(session.sessionFile); err == nil {
		if err := json.Unmarshal(b, &session.state); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (session *Session) save(addPoint bool) error {
	if session.BTW {
		return nil
	}

	if addPoint {
		point := SessionPoint{
			MessageCount: len(session.state.Messages),
			Core:         session.state.Core,
		}

		if len(session.state.Points) == 0 || session.state.Points[len(session.state.Points)-1] != point {
			session.state.Points = append(session.state.Points, point)
			session.dirty = true
		}
	}

	if !session.dirty {
		return nil
	}

	b, err := json.Marshal(&session.state)
	if err != nil {
		return err
	}
	if err := os.WriteFile(session.sessionFile, b, 0o644); err != nil {
		return err
	}
	session.dirty = false
	return nil
}

func (session *Session) recordUsage(raw string) {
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

	session.dirty = true

	if json.Unmarshal([]byte(raw), &response) != nil || response.Usage == nil {
		session.state.Usage.MissingResponses++
		return
	}

	u := response.Usage
	session.state.Usage.Responses++
	session.state.Usage.InputTokens += u.InputTokens
	session.state.Usage.CachedTokens += u.InputDetails.CachedTokens
	session.state.Usage.CacheWriteTokens += u.InputDetails.CacheWriteTokens
	session.state.Usage.OutputTokens += u.OutputTokens
	session.state.Usage.ReasoningTokens += u.OutputDetails.ReasoningTokens
	session.state.Usage.TotalTokens += u.TotalTokens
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

func getCodemodeExpressions(w io.Writer, arguments string, config *Config, width, prefixlen, suffixlen int) (exprs string, err error) {
	var args map[string]any
	json.Unmarshal([]byte(arguments), &args)
	exprs = fmt.Sprint(args["expressions"])

	if config.Verbosity == 0 {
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
	} else if config.Verbosity >= 1 {
		_, err = fmt.Fprintf(w, "Evaluate: %s\n", exprs)
	}
	return
}

func removeIfExist(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func writeTextTo(w io.Writer, text string, config *Config) error {
	if text == "" {
		return nil
	}

	var (
		style = !config.Unstyled
		out   string
		err   error
	)

	if style {
		out, err = glamour.Render(text, config.Glamour.Style)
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
