// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package starlark

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.starlark.net/starlark"
)

const callbackFilesKey = "bazelbump.callback.files"

type callbackView struct {
	files  map[string]*FileChange
	folded map[string][]string
}

// A case variant can name the same on-disk entry. Only use an alternate
// spelling when the filesystem itself confirms the identity.
func (v *callbackView) lookup(path string) *FileChange {
	if v == nil {
		return nil
	}
	if change := v.files[path]; change != nil {
		return change
	}
	for _, candidate := range v.folded[strings.ToLower(path)] {
		requested, err := os.Lstat(path)
		if err != nil {
			return nil
		}
		if staged, err := os.Lstat(candidate); err == nil && os.SameFile(requested, staged) {
			return v.files[candidate]
		}
	}
	return nil
}

// A callback runs synchronously, before the executor records its next edit.
// Give only that thread a view indexed by the absolute paths used by fs.*.
// The interpreter's load thread and subsequent runs still read from disk.
func (c *Context) callbackThread(name string) (*starlark.Thread, error) {
	thread := &starlark.Thread{Name: name}
	if len(c.preview) == 0 {
		return thread, nil
	}
	root, err := filepath.Abs(c.ProjectPath)
	if err != nil {
		return nil, err
	}
	view := &callbackView{files: make(map[string]*FileChange, len(c.preview)), folded: make(map[string][]string)}
	for path, change := range c.preview {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(root, abs)
		if err == nil && filepath.IsLocal(rel) {
			if view.lookup(abs) != nil {
				return nil, fmt.Errorf("ambiguous preview: multiple edits use different spellings of %q", rel)
			}
			view.files[abs] = change
			key := strings.ToLower(abs)
			view.folded[key] = append(view.folded[key], abs)
		}
	}
	thread.SetLocal(callbackFilesKey, view)
	return thread, nil
}

func callbackFiles(thread *starlark.Thread) *callbackView {
	view, _ := thread.Local(callbackFilesKey).(*callbackView)
	return view
}

// Merge planned files into disk results using the same inclusion rules.
func callbackEntries(thread *starlark.Thread, base string, names []string, include func(string) bool) *starlark.List {
	if view := callbackFiles(thread); view != nil {
		names = slices.DeleteFunc(names, func(name string) bool {
			change := view.lookup(filepath.Join(base, name))
			return change != nil && change.deleted
		})
		onDisk := len(names)
		for path, change := range view.files {
			if change.deleted {
				continue
			}
			// Existing entries have already been matched using their disk spelling.
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				continue
			}
			rel, err := filepath.Rel(base, path)
			if err == nil && filepath.IsLocal(rel) && include(rel) {
				names = append(names, rel)
			}
		}
		if len(names) > onDisk {
			slices.SortFunc(names, compareEntryPaths)
		}
	}
	values := make([]starlark.Value, len(names))
	for i, name := range names {
		values[i] = starlark.String(name)
	}
	return starlark.NewList(values)
}

// Match filepath.Walk's directory-by-directory order (a/b before a.txt).
func compareEntryPaths(a, b string) int {
	for {
		left, restA, moreA := strings.Cut(a, string(filepath.Separator))
		right, restB, moreB := strings.Cut(b, string(filepath.Separator))
		if left != right {
			return strings.Compare(left, right)
		}
		if !moreA || !moreB {
			return strings.Compare(restA, restB)
		}
		a, b = restA, restB
	}
}
