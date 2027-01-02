// Copyright 2027 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package starlark

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type rollbackConflicts struct {
	paths map[string]bool
	files []os.FileInfo
}

// An earlier edit on a conflicted path might coincidentally match the new
// contents. Block the path and its aliases (case variants and hard links)
// but still undo independent edits.
func (c *Context) stepFailure(mode FailureMode, cause error) error {
	if mode != FailureModeRollback || c.DryRun {
		return cause
	}
	blocked := rollbackConflicts{paths: make(map[string]bool)}
	var failures []error
	for _, change := range slices.Backward(c.Changes) {
		path := filepath.Clean(change.Path)
		if change.command || blocked.paths[path] {
			continue
		}
		if info, err := rollbackFile(c.ProjectPath, path, change, blocked); err != nil {
			blocked.paths[path] = true
			if info != nil {
				blocked.files = append(blocked.files, info)
			}
			failures = append(failures, fmt.Errorf("%s: %w", path, err))
		}
	}
	if len(failures) == 0 {
		return cause
	}
	return fmt.Errorf("%w (rollback incomplete: %w)", cause, errors.Join(failures...))
}

// Pin the parent so the final operations use only a basename. A Root alone
// would allow symlinks pointing elsewhere within the same project. A missing
// destination is valid for a creation or for undoing a deletion.
func editDestination(project, path string) (*os.Root, os.FileInfo, error) {
	rel, err := filepath.Rel(project, path)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return nil, nil, errors.New("path outside project")
	}
	project = filepath.Clean(project)
	info, err := os.Lstat(project)
	if err != nil {
		return nil, nil, err
	}
	dir, err := os.OpenRoot(project)
	if err != nil {
		return nil, nil, err
	}
	for {
		opened, err := dir.Stat(".")
		if err != nil || !info.IsDir() || !os.SameFile(info, opened) {
			_ = dir.Close()
			return nil, nil, errors.New("directory changed or is a symlink")
		}
		part, rest, more := strings.Cut(rel, string(filepath.Separator))
		info, err = dir.Lstat(part)
		if !more && errors.Is(err, os.ErrNotExist) {
			return dir, nil, nil
		}
		if err != nil {
			_ = dir.Close()
			return nil, nil, err
		}
		if !more && info.Mode().IsRegular() {
			return dir, info, nil
		}
		if !more || !info.IsDir() {
			_ = dir.Close()
			return nil, nil, fmt.Errorf("expected a regular file path without symlinks at %q", part)
		}
		rel = rest
		child, err := dir.OpenRoot(part)
		_ = dir.Close()
		if err != nil {
			return nil, nil, err
		}
		dir = child
	}
}

func rollbackFile(project, path string, change *FileChange, blocked rollbackConflicts) (os.FileInfo, error) {
	dir, info, err := editDestination(project, path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	name := filepath.Base(path)
	if info == nil {
		if !change.deleted {
			return nil, errors.New("edited file is missing")
		}
		// Once a file is missing, there is no identity left to compare.
		// Another spelling may refer to the same missing directory entry.
		for other := range blocked.paths {
			if strings.EqualFold(path, other) {
				return nil, fmt.Errorf("possible alias of conflicted path %s", other)
			}
		}
		return nil, restoreDeleted(dir, name, change)
	}
	if slices.ContainsFunc(blocked.files, func(other os.FileInfo) bool { return os.SameFile(info, other) }) {
		return nil, nil
	}
	if change.deleted {
		return info, errors.New("deleted path has been recreated")
	}
	return info, undoWrite(dir, name, info, change)
}

// Publish all bytes and permissions together. Link never replaces a file
// that appeared after we checked for absence.
func restoreDeleted(dir *os.Root, name string, change *FileChange) error {
	tmp := ".bazelbump-rollback-" + rand.Text()
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Remove(tmp) }()
	if _, err = f.Write(change.OldContent); err == nil && change.Mode != 0 {
		err = f.Chmod(change.Mode)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return dir.Link(tmp, name)
}

// Forward edits write through existing hard links. Check and restore through
// one descriptor without truncating on open, so aliases retain their identity.
// This does not exclude another writer during the final write or unlink.
func undoWrite(dir *os.Root, name string, expected os.FileInfo, change *FileChange) error {
	flags := os.O_RDWR
	if change.Created {
		flags = os.O_RDONLY
	}
	f, err := dir.OpenFile(name, flags, 0)
	if err != nil {
		return err
	}
	if err := checkPostimage(dir, name, f, expected, change.NewContent); err != nil {
		_ = f.Close()
		return err
	}
	if change.Created {
		err = dir.Remove(name)
	} else if _, err = f.WriteAt(change.OldContent, 0); err == nil && len(change.OldContent) < len(change.NewContent) {
		err = f.Truncate(int64(len(change.OldContent)))
	}
	return errors.Join(err, f.Close())
}

var errPostimage = errors.New("file changed since recipe edit")

func checkPostimage(dir *os.Root, name string, f *os.File, expected os.FileInfo, content []byte) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(expected, info) || info.Size() != int64(len(content)) {
		return errPostimage
	}
	const blockSize = 32 << 10
	var buf [blockSize]byte
	for len(content) > 0 {
		block := buf[:min(len(content), len(buf))]
		if _, err := io.ReadFull(f, block); err != nil {
			return err
		}
		if !bytes.Equal(block, content[:len(block)]) {
			return errPostimage
		}
		content = content[len(block):]
	}
	last, err := dir.Lstat(name)
	if err != nil {
		return err
	}
	if !os.SameFile(expected, last) || expected.Mode() != last.Mode() ||
		info.Size() != last.Size() || !info.ModTime().Equal(last.ModTime()) {
		return errPostimage
	}
	return nil
}
