// Copyright (c) 2026 Timo Savola
// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"flag"
	"fmt"
	"os"

	"import.name/confi"
	"import.name/la"
)

const configFile = "${XDG_CONFIG_HOME}/la/config.toml"

func main() {
	config := new(la.Config)

	if os.Getenv("XDG_CONFIG_HOME") == "" {
		os.Setenv("XDG_CONFIG_HOME", os.ExpandEnv("${HOME}/.config"))
	}

	if err := confi.ReadFileIfExists(os.ExpandEnv(configFile), config); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	flag.Var(confi.Assigner(config), "o", "set config option (path.to.key=value)")
	quiet := flag.Bool("q", false, "less verbosity")
	verbose := flag.Bool("v", false, "more verbosity")
	flag.Usage = confi.FlagUsage(nil, config)
	flag.Parse()

	if config.Provider.BaseURL == "" && config.Provider.APIKey == "" {
		fmt.Fprintln(os.Stderr, "provider.baseurl or provider.apikey must be set")
		os.Exit(2)
	}

	if *quiet {
		config.Verbosity--
	}
	if *verbose {
		config.Verbosity++
	}

	if err := la.Main(config); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
