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
	"strings"
	"syscall"
	"time"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/report"
)

// The system disk is a stack of images. At the bottom there's the base, which is Windows without
// any of our drivers (vm/windows11.qcow2, created by "wlvm image"). It's the only one on an SSD,
// and never gets written to. Above this are the layers, which are copy-on-write images in RAM. Each
// adds something, such as the drivers or the settings for Driver Verifier. It's created once by
// booting Windows on the layers below, and doesn't change after that. At the top is the layer for
// the changes made by the running Windows. This is discarded if a test might have left something
// behind, so there's never any need to uninstall, clean up or repair anything.

// Layer is something that gets added to Windows.
type Layer struct {
	Name string
	Key  string // has to be different if Make would do something else
	Make func(m *Machine) error
}

// layerFile returns the path of the last layer's image. Its name starts with those of the layers
// below, which is used by removeLayer.
func (m *Machine) layerFile(layers []Layer) string {
	if len(layers) == 0 {
		return m.Base
	}

	h := sha256.New()

	if st, err := os.Stat(m.Base); err == nil {
		fmt.Fprintf(h, "%d %d\n", st.Size(), st.ModTime().UnixNano())
	}

	var names []string

	for _, l := range layers {
		fmt.Fprintf(h, "%s\n%s\n", l.Name, l.Key)

		names = append(names, l.Name+"-"+hex.EncodeToString(h.Sum(nil))[:16])
	}

	return filepath.Join(m.layerDir(), strings.Join(names, "+")+layerSuffix)
}

const layerSuffix = ".qcow2"

// removeLayer deletes a layer and all layers based on it. These only contain the differences from
// this specific image. If they were used with another one Windows would see a damaged disk, even if
// it had been created in the same way.
func (m *Machine) removeLayer(file string) {
	above := strings.TrimSuffix(file, layerSuffix) + "+"

	for _, other := range m.listLayers() {
		if other == file || strings.HasPrefix(other, above) {
			_ = os.Remove(other)
		}
	}
}

func (m *Machine) layerDir() string {
	return filepath.Join(filepath.Dir(m.Dir), "layers")
}

func (m *Machine) top() string {
	return filepath.Join(m.Dir, "top.qcow2")
}

// createTop adds a new empty layer at the top.
func (m *Machine) createTop(below string) error {
	_ = os.Remove(m.top())
	_ = os.Remove(filepath.Join(m.Dir, "firmware.fd"))
	// use small clusters, so that changing a 4 KiB block only takes up 32 KiB of RAM
	_, err := hostexec.Must(nil, "qemu-img", "create", "-q", "-f", "qcow2", "-o", "cluster_size=32k,lazy_refcounts=off", "-b", below, "-F", "qcow2", m.top())

	return err
}

// Use creates the layers that don't exist yet, and boots Windows on them with a new one on top.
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

	m.pruneLayers(layers)

	m.layers = nil

	for i, layer := range layers {
		if err := m.requireLayer(layer, m.layerFile(layers[:i+1])); err != nil {
			return err
		}

		m.layers = layers[:i+1]
	}

	m.touchLayers(layers) // includes any new ones

	return m.Fresh()
}

// requireLayer creates a layer on top of the current ones if it doesn't exist.
func (m *Machine) requireLayer(layer Layer, file string) error {
	if _, err := os.Stat(file); err == nil {
		return nil
	}

	started := time.Now()

	if err := m.makeLayer(layer, file); err != nil {
		return fmt.Errorf("failed to make the layer %q: %w", layer.Name, err)
	}

	report.Logf("VM: layer %q made in %.0f s, %d MiB", layer.Name, time.Since(started).Seconds(), getAllocated(file)>>20)

	return nil
}

// maxOldLayers is how much RAM can be taken up by layers that aren't in use but might be needed
// again.
const maxOldLayers = 1 << 30

// pruneLayers deletes the layers that have been unused for the longest, except for the given ones.
func (m *Machine) pruneLayers(layers []Layer) {
	used := m.touchLayers(layers)
	old := m.listLayers()
	old = slices.DeleteFunc(old, func(file string) bool { return slices.Contains(used, file) })
	total := int64(0)

	for _, file := range old {
		total += getAllocated(file)

		if total > maxOldLayers {
			m.removeLayer(file)
		}
	}
}

// touchLayers marks layers as recently used. The lower ones are marked as newer, so that a layer
// never gets deleted before the ones on top of it.
func (m *Machine) touchLayers(layers []Layer) []string {
	var files []string

	now := time.Now()

	for i := range layers {
		file := m.layerFile(layers[:i+1])
		files = append(files, file)
		_ = os.Chtimes(file, now, now.Add(time.Duration(-i)*time.Millisecond))
	}

	return files
}

// listLayers returns the files of all layers, with the most recently used first.
func (m *Machine) listLayers() []string {
	files, _ := filepath.Glob(filepath.Join(m.layerDir(), "*"))
	used := map[string]time.Time{}

	for _, file := range files {
		if info, err := os.Stat(file); err == nil {
			used[file] = info.ModTime()
		}
	}

	slices.SortFunc(files, func(a, b string) int { return used[b].Compare(used[a]) })

	return files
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

	m.removeLayer(file) // created on top of an earlier one

	return os.Rename(m.top(), file)
}

// Fresh discards everything that Windows has written since the layers were created, and boots it
// again. This detaches the test disks.
func (m *Machine) Fresh() error {
	if err := m.discard(); err != nil {
		return err
	}

	if err := m.createTop(m.layerFile(m.layers)); err != nil {
		return err
	}

	m.disks = map[string]*Disk{}

	return m.boot(nil)
}

// discard ends Windows if it's running, and deletes the top layer.
func (m *Machine) discard() error {
	if m.q != nil {
		m.noteCrash()
		m.q.down(errors.New("the VM is being replaced"))

		m.q = nil
	}

	if err := killQEMU(m.Dir); err != nil {
		return err
	}

	return errors.Join(os.RemoveAll(m.Dir), os.MkdirAll(m.Dir, 0o755))
}

// Written returns the size of the top layer in RAM in bytes.
func (m *Machine) Written() int64 {
	return getAllocated(m.top())
}

func getAllocated(file string) int64 {
	st, err := os.Stat(file)

	if err != nil {
		return 0
	}

	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		return sys.Blocks * 512
	}

	return st.Size()
}
