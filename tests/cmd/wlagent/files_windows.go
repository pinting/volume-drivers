// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func putFile(w http.ResponseWriter, req *http.Request) {
	query := req.URL.Query()

	if err := receiveFile(req.Body, query.Get("path"), query.Get("sha256")); err != nil {
		fail(w, err)
	}
}

// receiveFile writes a file, either completely or not at all.
func receiveFile(content io.Reader, path, expected string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	part := path + ".part"

	defer os.Remove(part)

	hash := sha256.New()

	if err := writeFile(part, io.TeeReader(content, hash)); err != nil {
		return err
	}

	if received := hex.EncodeToString(hash.Sum(nil)); expected != "" && received != expected {
		return fmt.Errorf("%s arrived damaged: %s instead of %s", path, received, expected)
	}

	return os.Rename(part, path)
}

func writeFile(path string, content io.Reader) error {
	file, err := os.Create(path)

	if err != nil {
		return err
	}

	_, err = io.Copy(file, content)

	return errors.Join(err, file.Close())
}

func getFile(w http.ResponseWriter, req *http.Request) {
	file, err := openShared(req.URL.Query().Get("path"))

	if errors.Is(err, os.ErrNotExist) {
		http.Error(w, err.Error(), http.StatusNotFound)

		return
	}

	if err != nil {
		fail(w, err)

		return
	}

	defer file.Close()

	_, _ = io.Copy(w, file)
}

// openShared opens a file even if a program is still writing to it, or if it's about to be deleted.
func openShared(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)

	if err != nil {
		return nil, err
	}

	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, share, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)

	if err != nil {
		return nil, err
	}

	return os.NewFile(uintptr(handle), path), nil
}

func putTree(w http.ResponseWriter, req *http.Request) {
	if err := extract(req.Body, req.URL.Query().Get("path")); err != nil {
		fail(w, err)
	}
}

// extract replaces a directory with the files in a tar stream.
func extract(stream io.Reader, root string) error {
	if err := os.RemoveAll(root); err != nil {
		return err
	}

	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}

	archive := tar.NewReader(stream)

	for {
		header, err := archive.Next()

		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return err
		}

		if !filepath.IsLocal(header.Name) || header.Typeflag != tar.TypeReg {
			return fmt.Errorf("%q isn't a file of the folder", header.Name)
		}

		// with \\?\ Windows doesn't change the names or limit their length
		path := `\\?\` + root + `\` + strings.ReplaceAll(header.Name, "/", `\`)

		if err := os.MkdirAll(path[:strings.LastIndexByte(path, '\\')], 0o755); err != nil {
			return err
		}

		if err := writeFile(path, archive); err != nil {
			return err
		}
	}
}
