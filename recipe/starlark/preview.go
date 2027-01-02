// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package starlark

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// A dry run has one file view for its entire lifetime. The latest change
// supplies the next operation's input, even within the same edit step.
func (c *Context) readFile(path string) ([]byte, error) {
	return readPreviewFile(c.preview, path)
}

func readPreviewFile(files map[string]*FileChange, path string) ([]byte, error) {
	if change := files[filepath.Clean(path)]; change != nil {
		if change.deleted {
			return nil, &os.PathError{Op: "open", Path: path, Err: os.ErrNotExist}
		}
		return bytes.Clone(change.NewContent), nil
	}
	return os.ReadFile(path)
}

func (c *Context) record(changes []*FileChange) {
	if !c.DryRun || len(changes) == 0 {
		return
	}
	if c.preview == nil {
		c.preview = make(map[string]*FileChange)
	}
	for _, change := range changes {
		if !change.command {
			c.preview[filepath.Clean(change.Path)] = change
		}
	}
}

// Keep the per-operation history in StepResults. The patch presented for
// review describes the final contents relative to the original files.
func (c *Context) finishPreview(r *Result) {
	if !c.DryRun {
		return
	}
	seen := make(map[string]bool)
	net := make([]*FileChange, 0, len(c.preview))
	for _, first := range r.Changes {
		if first.command {
			net = append(net, first)
			continue
		}
		path := filepath.Clean(first.Path)
		if seen[path] {
			continue
		}
		seen[path] = true
		last := c.preview[path]
		if first.Created == last.deleted && bytes.Equal(first.OldContent, last.NewContent) {
			continue
		}
		if first == last {
			net = append(net, first)
			continue
		}
		combined := *last
		combined.OldContent = first.OldContent
		combined.Created = first.Created
		combined.Description = "Combined edits to " + filepath.Base(path)
		combined.Hunks = nil
		combined.PopulateHunks()
		net = append(net, &combined)
	}
	r.Changes = net
}

// matchingFiles includes planned creations and omits planned deletions.
// Scans skip hidden directories. Edits skip only the state directory.
func (c *Context) matchingFiles(patterns []string, scan bool) ([]string, error) {
	var files []string
	skip := func(name string) bool { return name == ".bazelbump" || (scan && strings.HasPrefix(name, ".")) }
	match := func(path string) {
		for _, pattern := range patterns {
			if ok, _ := filepath.Match(pattern, filepath.Base(path)); ok {
				files = append(files, path)
				return
			}
		}
	}
	err := filepath.Walk(c.ProjectPath, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			if path != c.ProjectPath && skip(info.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if _, planned := c.preview[filepath.Clean(path)]; !planned {
			match(path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for path, change := range c.preview {
		if change.deleted {
			continue
		}
		rel, err := filepath.Rel(c.ProjectPath, path)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		parts := strings.Split(rel, string(filepath.Separator))
		if !slices.ContainsFunc(parts[:len(parts)-1], skip) {
			match(path)
		}
	}
	slices.Sort(files)
	return files, nil
}

func (c *Context) glob(pattern string) []string {
	files, _ := filepath.Glob(pattern)
	if len(c.preview) == 0 {
		return files
	}
	files = slices.DeleteFunc(files, func(p string) bool { return c.preview[filepath.Clean(p)] != nil })
	for path, change := range c.preview {
		if ok, _ := filepath.Match(pattern, path); ok && !change.deleted {
			files = append(files, path)
		}
	}
	slices.Sort(files)
	return files
}
