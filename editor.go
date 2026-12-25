// Copyright (c) 2026 Timo Savola
// SPDX-License-Identifier: BSD-3-Clause

package la

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strings"

	. "import.name/type/context"
)

const (
	messagesDir           = "${HOME}/.la/messages"
	defaultEditorFilename = "la-message"
	defaultEditorComment  = "; "
)

type EditorConfig struct {
	Command  []string
	Filename string
	History  int
	Comment  string
}

var lineStart = regexp.MustCompile(`(?m)^`)

func (session *Session) MessageFromEditor(ctx Context) ([]byte, error) {
	if len(session.Editor.Command) == 0 {
		editor := os.Getenv("EDITOR")
		if editor == "" {
			return nil, errors.New("EDITOR environment variable not set")
		}
		session.Editor.Command = []string{editor}
	}
	if session.Editor.Filename == "" {
		session.Editor.Filename = defaultEditorFilename
	}
	if session.Editor.Comment == "" {
		session.Editor.Comment = defaultEditorComment
	}

	commentLine, err := regexp.Compile(`(?m)^[ \t]*` + regexp.QuoteMeta(strings.TrimSpace(session.Editor.Comment)) + `[^\n]*(?:\n|$)`)
	if err != nil {
		return nil, err
	}

	var (
		sections  []*bytes.Buffer
		delimiter string
	)

	for _, item := range session.state.Messages {
		switch {
		case item.OfMessage != nil:
			b := bytes.NewBuffer(nil)
			sections = append(sections, b)

			s := lineStart.ReplaceAllLiteralString(strings.TrimSpace(item.OfMessage.Content.OfString.Value), session.Editor.Comment)
			if _, err := fmt.Fprintln(b, s); err != nil {
				return nil, err
			}

			delimiter = ""

		case item.OfOutputMessage != nil:
			b := sections[len(sections)-1]

			for _, i := range item.OfOutputMessage.Content {
				if _, err := fmt.Fprintln(b, delimiter); err != nil {
					return nil, err
				}

				s := lineStart.ReplaceAllLiteralString(strings.TrimSpace(i.OfOutputText.Text), session.Editor.Comment)
				if _, err := fmt.Fprintln(b, s); err != nil {
					return nil, err
				}

				delimiter = session.Editor.Comment
			}
		}
	}

	dir := os.ExpandEnv(messagesDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}

	tmpdir, err := os.MkdirTemp(dir, "")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpdir)

	filename := path.Join(tmpdir, session.Editor.Filename)

	f, err := os.Create(filename)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	for _, b := range slices.Backward(sections) {
		if _, err := fmt.Fprintln(f); err != nil {
			return nil, err
		}

		if _, err := io.Copy(f, b); err != nil {
			return nil, err
		}
	}

	cmd := exec.CommandContext(ctx, session.Editor.Command[0], append(slices.Clip(session.Editor.Command[1:]), filename)...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s: %w", session.Editor.Command, err)
	}

	b, err := os.ReadFile(filename)
	if err != nil {
		return nil, err
	}

	return bytes.TrimSpace(commentLine.ReplaceAllLiteral(b, nil)), nil
}
