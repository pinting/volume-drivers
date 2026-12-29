// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package agent

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
)

// PutFile copies a file from the host to the guest, which checks that it's complete.
func (c *Client) PutFile(path, dest string) error {
	file, err := os.Open(path)

	if err != nil {
		return err
	}

	defer file.Close()

	hash := sha256.New()

	if _, err := io.Copy(hash, file); err != nil {
		return err
	}

	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}

	query := url.Values{
		"path":   {dest},
		"sha256": {hex.EncodeToString(hash.Sum(nil))},
	}

	answer, err := c.send(c.up, "PUT", "/file", query, file)

	if err != nil {
		return fmt.Errorf("failed to copy %s to the guest: %w", filepath.Base(path), err)
	}

	return answer.Close()
}

// GetFile copies a file from the guest to w. It returns fs.ErrNotExist if it doesn't exist.
func (c *Client) GetFile(path string, w io.Writer) error {
	content, err := c.send(c.up, "GET", "/file", url.Values{"path": {path}}, nil)

	if err != nil {
		return fmt.Errorf("failed to read %s: %w", path, err)
	}

	defer content.Close()

	if _, err := io.Copy(w, content); err != nil {
		return c.wrapGone(err)
	}

	return nil
}

// PutTree replaces a directory in the guest with a copy of root on the host.
func (c *Client) PutTree(root, dest string) error {
	reader, writer := io.Pipe()

	go func() { writer.CloseWithError(writeTree(writer, root)) }()

	answer, err := c.send(c.up, "PUT", "/tree", url.Values{"path": {dest}}, reader)

	reader.Close()

	if err != nil {
		return fmt.Errorf("failed to copy %s to the guest: %w", root, err)
	}

	return answer.Close()
}

// writeTree writes the files below root as a tar stream.
func writeTree(w io.Writer, root string) error {
	archive := tar.NewWriter(w)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}

		name, err := filepath.Rel(root, path)

		if err != nil {
			return err
		}

		return writeFile(archive, path, filepath.ToSlash(name))
	})

	if err != nil {
		return err
	}

	return archive.Close()
}

func writeFile(archive *tar.Writer, path, name string) error {
	file, err := os.Open(path)

	if err != nil {
		return err
	}

	defer file.Close()

	info, err := file.Stat()

	if err != nil {
		return err
	}

	header := &tar.Header{
		Name:     name,
		Mode:     0o644,
		Size:     info.Size(),
		Typeflag: tar.TypeReg,
		Format:   tar.FormatPAX,
	}

	if err := archive.WriteHeader(header); err != nil {
		return err
	}

	_, err = io.Copy(archive, file)

	return err
}
