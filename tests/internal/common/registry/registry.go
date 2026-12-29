// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package registry maps names to encryption layers and filesystems.
package registry

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Named is implemented by anything that can be in a registry.
type Named interface {
	Name() string // in lower case
}

// Registry contains entries of the same type.
type Registry[T Named] struct {
	kind    string // for error messages
	entries map[string]T
}

// New returns an empty registry.
func New[T Named](kind string) *Registry[T] {
	return &Registry[T]{kind: kind, entries: map[string]T{}}
}

// Register adds an entry, replacing any that has the same name.
func (r *Registry[T]) Register(entry T) {
	r.entries[entry.Name()] = entry
}

// Lookup returns the entry with this name, ignoring case.
func (r *Registry[T]) Lookup(name string) (T, error) {
	entry, ok := r.entries[strings.ToLower(name)]

	if !ok {
		return entry, fmt.Errorf("unknown %s %q (known: %s)", r.kind, name, strings.Join(r.ListNames(), ", "))
	}

	return entry, nil
}

// ListNames returns the names in alphabetical order.
func (r *Registry[T]) ListNames() []string {
	return slices.Sorted(maps.Keys(r.entries))
}

// List returns the entries sorted by name.
func (r *Registry[T]) List() []T {
	var list []T

	for _, name := range r.ListNames() {
		list = append(list, r.entries[name])
	}

	return list
}
