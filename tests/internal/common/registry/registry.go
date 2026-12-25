// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package registry keeps things by their name: the encryption layers and the file systems under test.
package registry

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Named is what a registry can hold.
type Named interface {
	Name() string // in lower case
}

// Registry holds entries of one kind.
type Registry[T Named] struct {
	kind    string // for errors
	entries map[string]T
}

// New returns an empty registry.
func New[T Named](kind string) *Registry[T] {
	return &Registry[T]{kind: kind, entries: map[string]T{}}
}

// Register adds an entry, or replaces the one of its name.
func (r *Registry[T]) Register(entry T) {
	r.entries[entry.Name()] = entry
}

// Lookup finds an entry by its name (case-insensitive).
func (r *Registry[T]) Lookup(name string) (T, error) {
	entry, ok := r.entries[strings.ToLower(name)]

	if !ok {
		return entry, fmt.Errorf("unknown %s %q (known: %s)", r.kind, name, strings.Join(r.ListNames(), ", "))
	}

	return entry, nil
}

// ListNames returns the names in sorted order.
func (r *Registry[T]) ListNames() []string {
	return slices.Sorted(maps.Keys(r.entries))
}

// List returns the entries in the order of their names.
func (r *Registry[T]) List() []T {
	var list []T

	for _, name := range r.ListNames() {
		list = append(list, r.entries[name])
	}

	return list
}
