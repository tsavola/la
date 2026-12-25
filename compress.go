// Copyright (c) 2026 Timo Savola
// SPDX-License-Identifier: BSD-3-Clause

package la

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"slices"

	. "import.name/type/context"
)

const (
	defaultCompressionLevel = 19
	compressedSuffix        = ".zst"
)

var defaultZstd = []string{"zstd"}

type CompressionConfig struct {
	Zstd struct {
		Command []string
		Level   int
		Max     bool
		Threads int
		Memory  int // MiB
	}
}

// CompressCores asynchronously.
func (session *Session) CompressCores(ctx Context) <-chan error {
	done := make(chan error, 1)

	cores, err := listUncompressedCores(session.coresDir, session.state.Core)
	if err != nil {
		done <- err
		return done
	}

	go func() {
		err := errors.New("panic")
		defer func() {
			done <- err
		}()
		err = compressCoreList(ctx, session.coresDir, cores, session.Compression)
	}()
	return done
}

func compressCores(ctx Context, coresDir string, latestCore uint64, config CompressionConfig) error {
	cores, err := listUncompressedCores(coresDir, latestCore)
	if err != nil {
		return err
	}

	return compressCoreList(ctx, coresDir, cores, config)
}

func listUncompressedCores(coresDir string, latestCore uint64) ([]uint64, error) {
	d, err := os.Open(coresDir)
	if err != nil {
		return nil, err
	}
	defer d.Close()

	entries, err := d.ReadDir(0)
	if err != nil {
		return nil, err
	}

	var cores []uint64
	for _, e := range entries {
		if id, err := parseID(e.Name()); err == nil && id <= latestCore {
			cores = append(cores, id)
		}
	}
	slices.Sort(cores)
	return cores, nil
}

func compressCoreList(ctx Context, coresDir string, cores []uint64, config CompressionConfig) error {
	if len(config.Zstd.Command) == 0 {
		config.Zstd.Command = defaultZstd
	}
	if config.Zstd.Level == 0 {
		config.Zstd.Level = defaultCompressionLevel
	}

	for _, core := range cores {
		select {
		case <-ctx.Done():
			return nil
		default:
		}

		var (
			subject    = path.Join(coresDir, stringID(core))
			compressed = subject + compressedSuffix
			patchFrom  string
		)
		if core > 0 {
			patchFrom = path.Join(coresDir, stringID(core-1))
		}

		if _, err := os.Stat(compressed); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return err
			}

			args := []string{
				"--force",
				"--quiet",
				fmt.Sprintf("--threads=%d", config.Zstd.Threads),
				fmt.Sprintf("-%d", config.Zstd.Level),
				"-o", compressed,
				"--", subject,
			}
			if config.Zstd.Level >= 20 {
				args = slices.Insert(args, 0, "--ultra")
			}
			if config.Zstd.Max {
				args = slices.Insert(args, 0, "--max")
			}
			if config.Zstd.Memory > 0 {
				args = slices.Insert(args, 0, fmt.Sprintf("--memory=%dMiB", config.Zstd.Memory))
			}
			if patchFrom != "" {
				args = slices.Insert(args, 0, "--patch-from")
				args = slices.Insert(args, 1, patchFrom)
			}

			// Don't use ctx; break only between iterations.
			cmd := exec.Command(config.Zstd.Command[0], append(slices.Clip(config.Zstd.Command[1:]), args...)...)
			if b, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("%s%w", string(b), err)
			}
		} else if patchFrom != "" {
			if _, err := os.Stat(patchFrom); err != nil {
				if !errors.Is(err, os.ErrNotExist) {
					return err
				}
				patchFrom = ""
			}
		}

		if patchFrom != "" {
			if err := os.Remove(patchFrom); err != nil {
				return err
			}
		}
	}

	return nil
}

func decompressIfNotExist(coresDir string, core uint64, config CompressionConfig) error {
	filename := stringID(core)

	if _, err := os.Stat(path.Join(coresDir, filename)); err == nil || !errors.Is(err, os.ErrNotExist) {
		return err
	}

	return decompress(coresDir, core, coresDir, filename, config)
}

func linkOrDecompress(compressedCoresDir string, compressedCore uint64, destDir, destFile string, config CompressionConfig) error {
	if err := os.Link(path.Join(compressedCoresDir, stringID(compressedCore)), path.Join(destDir, destFile)); err == nil || !errors.Is(err, os.ErrNotExist) {
		return err
	}

	return decompress(compressedCoresDir, compressedCore, destDir, destFile, config)
}

func decompress(compressedCoresDir string, compressedCore uint64, destDir, destFile string, config CompressionConfig) error {
	if len(config.Zstd.Command) == 0 {
		config.Zstd.Command = defaultZstd
	}

	tmp, err := os.MkdirTemp(destDir, ".decompress-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	for core := range compressedCore + 1 {
		var (
			object    string
			patchFrom string
		)
		if core == compressedCore {
			object = path.Join(destDir, destFile)
		} else {
			object = path.Join(tmp, stringID(core))
		}
		if core > 0 {
			patchFrom = path.Join(tmp, stringID(core-1))
		}

		args := []string{
			"--decompress",
			"--force",
			"--quiet",
			"-o", object,
			"--", path.Join(compressedCoresDir, stringID(core)) + compressedSuffix,
		}
		if config.Zstd.Memory > 0 {
			args = slices.Insert(args, 0, fmt.Sprintf("--memory=%dMiB", config.Zstd.Memory))
		}
		if patchFrom != "" {
			args = slices.Insert(args, 0, "--patch-from")
			args = slices.Insert(args, 1, patchFrom)
		}

		cmd := exec.Command(config.Zstd.Command[0], append(slices.Clip(config.Zstd.Command[1:]), args...)...)
		if b, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%s%w", string(b), err)
		}

		if patchFrom != "" {
			if err := os.Remove(patchFrom); err != nil {
				return err
			}
		}
	}

	return nil
}
