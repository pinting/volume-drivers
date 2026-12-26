// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package dotenv reads the settings of this computer from the file .env in the repository's root.
package dotenv

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Load puts the settings into the environment of this program, which is in build/, and of those it starts. What the
// environment has already stays, and there may be no .env.
func Load() error {
	exe, err := os.Executable()

	if err != nil {
		return err
	}

	return loadFile(filepath.Join(filepath.Dir(filepath.Dir(exe)), ".env"))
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
