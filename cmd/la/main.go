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
	if os.Getenv("XDG_CONFIG_HOME") == "" {
		os.Setenv("XDG_CONFIG_HOME", os.ExpandEnv("${HOME}/.config"))
	}

	agent := &la.Agent{}

	if err := confi.ReadFileIfExists(os.ExpandEnv(configFile), &agent.Config); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	var (
		quiet   bool
		verbose bool
		cont    bool
		history bool
	)

	flag.Var(confi.Assigner(&agent.Config), "o", "set config option (path.to.key=value)")
	flag.BoolVar(&quiet, "q", false, "less verbosity")
	flag.BoolVar(&verbose, "v", false, "more verbosity")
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

	if err := main2(agent, cont, history); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func main2(agent *la.Agent, cont, history bool) error {
	if history {
		return agent.WriteHistoryTo(os.Stdout)
	}

	if agent.Provider.BaseURL == "" && agent.Provider.APIKey == "" {
		fmt.Fprintln(os.Stderr, "provider.baseurl or provider.apikey must be set")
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

	return agent.Run(input)
}
