// Copyright (c) 2026 Timo Savola
// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"flag"
	"fmt"
	"io"
	"os"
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
	config := new(la.Config)

	if os.Getenv("XDG_CONFIG_HOME") == "" {
		os.Setenv("XDG_CONFIG_HOME", os.ExpandEnv("${HOME}/.config"))
	}

	if err := confi.ReadFileIfExists(os.ExpandEnv(configFile), config); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	var (
		quiet   bool
		verbose bool
		cont    bool
	)

	flag.Var(confi.Assigner(config), "o", "set config option (path.to.key=value)")
	flag.BoolVar(&quiet, "q", false, "less verbosity")
	flag.BoolVar(&verbose, "v", false, "more verbosity")
	flag.BoolVar(&cont, "c", false, "alias for -continue")
	flag.BoolVar(&cont, "continue", false, "don't wait for input")
	flag.StringVar(&config.Model.Name, "m", config.Model.Name, "alias for -o model.name")
	flag.StringVar(&config.Reasoning.Effort, "r", config.Reasoning.Effort, "alias for -o reasoning.effort")

	flagUsage := confi.FlagUsage(nil, config)
	flag.Usage = func() {
		flagUsage()
		fmt.Fprint(flag.CommandLine.Output(), sessionUsageLegend)
	}

	flag.Parse()

	if config.Provider.BaseURL == "" && config.Provider.APIKey == "" {
		fmt.Fprintln(os.Stderr, "provider.baseurl or provider.apikey must be set")
		os.Exit(2)
	}

	if quiet {
		config.Verbosity--
	}
	if verbose {
		config.Verbosity++
	}

	if err := mainErr(config, cont); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func mainErr(config *la.Config, cont bool) error {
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

	return la.Main(config, input)
}
