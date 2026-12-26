// Copyright (c) 2026 Timo Savola
// SPDX-License-Identifier: BSD-3-Clause

package la

import "os"

var (
	defaultSBCL       = []string{"sbcl"}
	defaultBubblewrap = []string{"bwrap"}
	defaultPager      = []string{"less", "--chop-long-lines", "--RAW-CONTROL-CHARS"}
	defaultZstd       = []string{"zstd"}
)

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
		Command []string
	}

	Bubblewrap struct {
		Command    []string
		Options    []string
		InitScript string
	}

	Log struct {
		Pager bool
	}

	Editor EditorConfig

	Compression CompressionConfig

	Glamour struct {
		Style string
	}

	Pager struct {
		Command []string
	}
}

func DefaultConfig() Config {
	var c Config

	c.SBCL.Command = defaultSBCL
	c.Bubblewrap.Command = defaultBubblewrap
	c.Editor.Command = defaultEditor
	c.Editor.Filename = defaultEditorFilename
	c.Editor.Comment = defaultEditorComment
	c.Compression.Zstd.Command = defaultZstd
	c.Compression.Zstd.Level = defaultCompressionLevel
	c.Pager.Command = defaultPager

	if editor := os.Getenv("EDITOR"); editor != "" {
		c.Editor.Command = []string{editor}
	}

	return c
}
