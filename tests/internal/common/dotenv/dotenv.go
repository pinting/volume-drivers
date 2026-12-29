// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package dotenv reads this computer's settings from .env in the root of the repository.
package dotenv

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Load adds the settings to the environment of this program and those that it starts. The program
// is in build/. Variables that are already set don't get changed, and it's fine if there's no .env.
func Load() error {
	exe, err := os.Executable()

	if err != nil {
		return err
	}

	return LoadFrom(filepath.Dir(filepath.Dir(exe)))
}

// LoadFrom does the same for the .env in this directory. It's for programs that aren't in build/.
func LoadFrom(root string) error {
	return loadFile(filepath.Join(root, ".env"))
}

func loadFile(path string) error {
	data, err := os.ReadFile(path)

	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)

		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		name, value, ok := strings.Cut(line, "=")

		if !ok || name == "" || strings.ContainsAny(name, " \t") {
			return fmt.Errorf("%s:%d: %q isn't NAME=value", path, i+1, line)
		}

		if _, ok := os.LookupEnv(name); ok {
			continue
		}

		if err := os.Setenv(name, value); err != nil {
			return err
		}
	}

	return nil
}
