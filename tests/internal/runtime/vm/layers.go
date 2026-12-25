// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/report"
)

// The system disk is a stack of images. At the bottom is the base, a Windows without any of our drivers
// (vm/windows11.qcow2, made by "wlvm image"): the only one on an SSD, and never written to. Above it are
// layers, copy-on-write images in RAM: each adds something (the drivers, Driver Verifier's settings), is made once
// by booting Windows on the ones below, and doesn't change after that. On top is the layer that the running
// Windows writes to. It is thrown away when a test may have left something behind, so there is nothing to
// uninstall, clean up or repair.

// Layer is something added to Windows.
type Layer struct {
	Name string
	Key  string // changes when what Make does would
	Make func(m *Machine) error
}

// file is the image of the last of layers, whose name tells all that is in it.
func (m *Machine) file(layers []Layer) string {
	if len(layers) == 0 {
		return m.Base
	}

	h := sha256.New()

	if st, err := os.Stat(m.Base); err == nil {
		fmt.Fprintf(h, "%d %d\n", st.Size(), st.ModTime().UnixNano())
	}

	for _, l := range layers {
		fmt.Fprintf(h, "%s\n%s\n", l.Name, l.Key)
	}

	return filepath.Join(m.layerDir(), layers[len(layers)-1].Name+"-"+hex.EncodeToString(h.Sum(nil))[:16]+".qcow2")
}

func (m *Machine) layerDir() string {
	return filepath.Join(filepath.Dir(m.Dir), "layers")
}
func (m *Machine) top() string {
	return filepath.Join(m.Dir, "top.qcow2")
}

// newTop puts a new, empty layer on top.
func (m *Machine) newTop(below string) error {
	_ = os.Remove(m.top())
	_ = os.Remove(filepath.Join(m.Dir, "firmware.fd"))
	// (small clusters: a changed 4 KiB block takes 32 KiB of RAM)
	_, err := hostexec.Must(nil, "qemu-img", "create", "-q", "-f", "qcow2", "-o", "cluster_size=32k,lazy_refcounts=off", "-b", below, "-F", "qcow2", m.top())

	return err
}

// Use makes the layers that aren't there yet, and boots Windows on them with a new one on top.
func (m *Machine) Use(layers ...Layer) error {
	if _, err := os.Stat(m.Base); err != nil {
		return fmt.Errorf("the VM's base image is missing (make setup): %w", err)
	}

	if err := os.MkdirAll(m.layerDir(), 0o755); err != nil {
		return err
	}

	if err := m.discard(); err != nil {
		return err
	}

	m.prune(layers)

	m.layers = nil

	for i, l := range layers {
		file := m.file(layers[:i+1])

		if _, err := os.Stat(file); err == nil {
			m.layers = layers[:i+1]

			continue
		}

		t0 := time.Now()

		if err := m.makeLayer(l, file); err != nil {
			return fmt.Errorf("making the layer %q: %w", l.Name, err)
		}

		m.layers = layers[:i+1]

		report.Logf("VM: layer %q made in %.0f s, %d MiB", l.Name, time.Since(t0).Seconds(), allocated(file)>>20)
	}

	return m.Fresh()
}

// maxOldLayers is how much RAM layers may take that aren't in use, but may be again.
const maxOldLayers = 1 << 30

// prune removes the layers that haven't been in use for the longest, but none of those given.
func (m *Machine) prune(layers []Layer) {
	// (the lower one last, for it to be newer: no layer goes before those that are on top of it)
	now := time.Now()

	for i := len(layers); i > 0; i-- {
		_ = os.Chtimes(m.file(layers[:i]), now, now.Add(time.Duration(-i)*time.Millisecond))
	}

	used := func(file string) bool {
		for i := range layers {
			if m.file(layers[:i+1]) == file {
				return true
			}
		}

		return false
	}

	type layer struct {
		file string
		at   time.Time
	}

	var old []layer
	files, _ := filepath.Glob(filepath.Join(m.layerDir(), "*"))

	for _, f := range files {
		if st, err := os.Stat(f); err == nil && !used(f) {
			old = append(old, layer{f, st.ModTime()})
		}
	}

	slices.SortFunc(old, func(a, b layer) int { return b.at.Compare(a.at) }) // newest first

	total := int64(0)

	for i, l := range old {
		if total += allocated(l.file); total > maxOldLayers {
			for _, gone := range old[i:] {
				_ = os.Remove(gone.file)
			}

			return
		}
	}
}

func (m *Machine) makeLayer(l Layer, file string) error {
	if err := m.Fresh(); err != nil {
		return err
	}

	if err := l.Make(m); err != nil {
		return errors.Join(err, m.discard())
	}

	if err := m.ShutDown(); err != nil {
		return errors.Join(err, m.discard())
	}

	return os.Rename(m.top(), file)
}

// Fresh throws away what Windows has written since the layers were made, and boots it anew. The test disks are gone.
func (m *Machine) Fresh() error {
	if err := m.discard(); err != nil {
		return err
	}

	if err := m.newTop(m.file(m.layers)); err != nil {
		return err
	}

	m.disks = map[string]*Disk{}

	return m.boot(nil)
}

// discard ends Windows, if it runs, and its top layer.
func (m *Machine) discard() error {
	if m.q != nil {
		m.note()
		m.q.down(errors.New("the VM is being replaced"))

		m.q = nil
	}

	if err := killQEMU(m.Dir); err != nil {
		return err
	}

	return errors.Join(os.RemoveAll(m.Dir), os.MkdirAll(m.Dir, 0o755))
}

// Written is what the layer on top takes, in bytes of RAM.
func (m *Machine) Written() int64 {
	return allocated(m.top())
}

func allocated(file string) int64 {
	st, err := os.Stat(file)

	if err != nil {
		return 0
	}

	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		return sys.Blocks * 512
	}

	return st.Size()
}
