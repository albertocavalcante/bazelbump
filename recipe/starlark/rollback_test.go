// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package starlark

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRollbackRestoresEveryFile runs an edit step followed by a failure and
// expects the project to be byte-for-byte what it was before.
func TestRollbackRestoresEveryFile(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		ops   []Operation
	}{
		{
			name:  "copy over an existing file",
			files: map[string]string{"src.txt": "new\n", "dst.txt": "old\n"},
			ops:   []Operation{&CopyFileOp{baseOperation: baseOperation{Type: "x"}, Src: "src.txt", Dst: "dst.txt"}},
		},
		{
			name:  "copy to a new file",
			files: map[string]string{"src.txt": "new\n"},
			ops:   []Operation{&CopyFileOp{baseOperation: baseOperation{Type: "x"}, Src: "src.txt", Dst: "dst.txt"}},
		},
		{
			name: "create a bazelrc",
			ops:  []Operation{&EnsureFlagOp{baseOperation: baseOperation{Type: "x"}, Flag: "jobs", Value: "4"}},
		},
		{
			name:  "failing operation after an edit in the same step",
			files: map[string]string{".bazelrc": "build --color=yes\n"},
			ops: []Operation{
				&EnsureFlagOp{baseOperation: baseOperation{Type: "x"}, Flag: "jobs", Value: "4"},
				&CopyFileOp{baseOperation: baseOperation{Type: "x"}, Src: "missing.txt", Dst: "dst.txt"},
			},
		},
		{
			name:  "delete a file",
			files: map[string]string{"run.sh": "#!/bin/sh\n"},
			ops:   []Operation{&DeleteFileOp{baseOperation: baseOperation{Type: "x"}, Path: "run.sh"}},
		},
		{
			name:  "multiple edits to one file",
			files: map[string]string{"one": "first", "two": "second", "dst": "original"},
			ops:   []Operation{rollbackCopy("one", "dst"), rollbackCopy("two", "dst")},
		},
		{
			name:  "delete and recreate an empty file",
			files: map[string]string{"source": "new", "dst": ""},
			ops: []Operation{
				&DeleteFileOp{baseOperation: baseOperation{Type: "delete_file"}, Path: "dst"},
				rollbackCopy("source", "dst"),
			},
		},
		{
			name:  "create and delete an empty file",
			files: map[string]string{"source": ""},
			ops: []Operation{
				rollbackCopy("source", "dst"),
				&DeleteFileOp{baseOperation: baseOperation{Type: "delete_file"}, Path: "dst"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runRollback(t, tt.files, tt.ops, func(dir string, recipe *Recipe) (*Result, error) {
				return NewExecutor(dir, Options{}).Execute(recipe, Options{})
			})
		})
		t.Run(tt.name+" with state", func(t *testing.T) {
			runRollback(t, tt.files, tt.ops, func(dir string, recipe *Recipe) (*Result, error) {
				return NewExecutorWithOptions(dir, Options{}).ExecuteWithState(recipe, Options{})
			})
		})
	}
}

func runRollback(t *testing.T, files map[string]string, ops []Operation, execute func(string, *Recipe) (*Result, error)) {
	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	edit := &EditStep{Operations: ops}
	edit.ID, edit.Name = "edit", "Edit"
	verify := &VerifyStep{Command: "false"}
	verify.ID, verify.Name = "verify", "Verify"
	verify.DependsOn = []string{"edit"}
	recipe := &Recipe{
		Name:      "rollback",
		Version:   "1.0.0",
		OnFailure: "rollback",
		Steps:     []Step{edit, verify},
	}

	result, err := execute(dir, recipe)
	if err != nil {
		t.Fatal(err)
	}
	if result.Success {
		t.Fatal("expected the recipe to fail")
	}
	if result.StepsRun == 0 {
		t.Fatalf("no step ran: %v", result.Error)
	}
	if result.Error == nil || strings.Contains(result.Error.Error(), "rollback incomplete") {
		t.Fatalf("expected only the recipe error, got %v", result.Error)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(files) {
		t.Errorf("got %d files, want %d: %v", len(entries), len(files), entries)
	}
	for name, want := range files {
		path := filepath.Join(dir, name)
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Errorf("%s mode = %v, want 0700", name, info.Mode().Perm())
		}
	}
}

func rollbackCopy(src, dst string) Operation {
	return &CopyFileOp{baseOperation: baseOperation{Type: "copy_file"}, Src: src, Dst: dst}
}

type rollbackTracker func(string) error

func (f rollbackTracker) TrackFile(path string) error { return f(path) }

type rollbackReporter struct {
	NoopProgressReporter
	err error
}

func (r *rollbackReporter) RunError(_ string, err error) { r.err = err }

// The last tracking callback runs after the earlier writes and before a
// deterministic failure. No timing assumptions or external process needed.
func TestRollbackConflicts(t *testing.T) {
	const dst = "pkg/dst"
	for _, tc := range []struct {
		name, action               string
		alias                      string
		create, deleteFile, repeat bool
	}{
		{name: "modified", action: "write"},
		{name: "modified then removed", action: "remove"},
		{name: "created then edited", action: "write", create: true},
		{name: "created then removed", action: "remove", create: true},
		{name: "deleted then recreated empty", action: "recreate", deleteFile: true},
		{name: "newer bytes match an earlier edit", action: "write", repeat: true},
		{name: "case alias matches earlier edit", action: "write", repeat: true, alias: "pkg/DST"},
		{name: "missing case alias after delete and create", action: "remove", deleteFile: true, alias: "pkg/DST"},
		{name: "hard link matches earlier edit", action: "write", repeat: true, alias: "pkg/other"},
		{name: "replaced by symlink", action: "symlink"},
		{name: "parent replaced by symlink", action: "parent"},
	} {
		for _, withState := range []bool{false, true} {
			name := tc.name
			if withState {
				name += " with state"
			}
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				file := filepath.Join(dir, dst)
				if err := os.Mkdir(filepath.Dir(file), 0o700); err != nil {
					t.Fatal(err)
				}
				write := func(path, text string) {
					t.Helper()
					if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				// Same length, so checking only size would discard the external edit.
				write(filepath.Join(dir, "source"), "recipe")
				write(filepath.Join(dir, "middle"), "edited")
				if !tc.create {
					write(file, "original")
				}
				target := dst
				if tc.alias != "" {
					target = tc.alias
					alias := filepath.Join(dir, target)
					if target == "pkg/DST" {
						if _, err := os.Stat(alias); os.IsNotExist(err) {
							t.Skip("case-sensitive filesystem")
						}
					} else if err := os.Link(file, alias); err != nil {
						t.Fatal(err)
					}
				}
				ops := []Operation{rollbackCopy("source", "unrelated")}
				if tc.repeat {
					ops = append(ops, rollbackCopy("middle", dst))
				}
				if tc.deleteFile {
					ops = append(ops, &DeleteFileOp{baseOperation: baseOperation{Type: "delete_file"}, Path: dst})
				}
				if !tc.deleteFile || tc.alias != "" {
					ops = append(ops, rollbackCopy("source", target))
				}
				edit := &EditStep{Operations: append(ops, rollbackCopy("source", "fail"))}
				edit.ID, edit.Name = "edit", "Edit"
				recipe := &Recipe{Name: "rollback", Version: "1.0.0", OnFailure: "rollback", Steps: []Step{edit}}
				failure := errors.New("tracking failed")
				want := "edited"
				var link string
				opts := Options{Tracker: rollbackTracker(func(path string) error {
					if filepath.Base(path) != "fail" {
						return nil
					}
					switch tc.action {
					case "remove":
						if err := os.Remove(file); err != nil {
							t.Fatal(err)
						}
					case "write":
						write(file, want)
					case "recreate":
						want = ""
						write(file, want)
					case "symlink", "parent":
						want = "recipe"
						link = file
						if tc.action == "parent" {
							link = filepath.Dir(file)
						}
						saved := filepath.Join(dir, "saved")
						if err := os.Rename(link, saved); err != nil {
							t.Fatal(err)
						}
						if err := os.Symlink(saved, link); err != nil {
							t.Skipf("symlinks unavailable: %v", err)
						}
					}
					return failure
				})}
				var result *Result
				var err error
				reporter := &rollbackReporter{}
				if withState {
					result, err = NewExecutorWithOptions(dir, opts, WithProgressReporter(reporter)).ExecuteWithState(recipe, opts)
				} else {
					result, err = NewExecutor(dir, opts).Execute(recipe, opts)
				}
				if err != nil {
					t.Fatal(err)
				}
				if result.Success || !errors.Is(result.Error, failure) || !strings.Contains(result.Error.Error(), "rollback incomplete") || !strings.Contains(result.Error.Error(), filepath.Join(dir, target)) {
					t.Fatalf("missing original failure or rollback conflict: %v", result.Error)
				}
				if withState && reporter.err != result.Error {
					t.Errorf("reported %v, want %v", reporter.err, result.Error)
				}
				if _, err := os.Lstat(filepath.Join(dir, "unrelated")); !os.IsNotExist(err) {
					t.Errorf("unrelated creation was not rolled back: %v", err)
				}
				if left, err := filepath.Glob(filepath.Join(dir, "pkg", ".bazelbump-rollback-*")); err != nil || len(left) != 0 {
					t.Errorf("rollback staging files: %v, %v", left, err)
				}
				if link != "" {
					if _, err := os.Readlink(link); err != nil {
						t.Fatalf("replaced symlink: %v", err)
					}
				}
				got, err := os.ReadFile(file)
				if tc.action == "remove" {
					if !os.IsNotExist(err) {
						t.Errorf("recreated missing file: %q, %v", got, err)
					}
				} else if err != nil || string(got) != want {
					t.Errorf("got %q, %v, want %q", got, err, want)
				}
			})
		}
	}
}

// An edit writes through every link to its destination. Its inverse must
// restore the same inode, including when shrinking a longer replacement.
func TestRollbackPreservesHardLinks(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "dst")
	alias := filepath.Join(dir, "alias")
	if err := os.WriteFile(dst, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(dst, alias); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	result := rollbackCopyAndFail(t, dir, "dst")
	if result.StepsRun != 2 || len(result.Changes) != 1 {
		t.Fatalf("copy did not run: %v", result.Error)
	}
	for _, name := range []string{dst, alias} {
		got, err := os.ReadFile(name)
		if err != nil || string(got) != "old" {
			t.Errorf("%s contains %q, %v", name, got, err)
		}
		after, err := os.Stat(name)
		if err != nil || !os.SameFile(before, after) {
			t.Errorf("%s lost original link: %v", name, err)
		}
	}
}

func TestRollbackRefusesToDeleteHardLinkAfterWrite(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "dst")
	alias := filepath.Join(dir, "alias")
	if err := os.WriteFile(dst, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(dst, alias); err != nil {
		t.Fatal(err)
	}
	result := rollbackCopyAndFail(t, dir, "dst", &DeleteFileOp{baseOperation: baseOperation{Type: "delete_file"}, Path: "dst"})
	if result.StepsRun != 1 || len(result.Changes) != 1 || !strings.Contains(result.Error.Error(), "hard link") {
		t.Errorf("expected refusal before unlinking, got %v", result.Error)
	}
	before, err := os.Stat(alias)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dst, alias} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != "old" {
			t.Errorf("%s contains %q, %v", path, got, err)
		}
		after, err := os.Stat(path)
		if err != nil || !os.SameFile(before, after) {
			t.Errorf("%s lost original link: %v", path, err)
		}
	}
}

func TestRollbackRefusesUnsafeDestinationBeforeWrite(t *testing.T) {
	for _, kind := range []string{"root", "parent", "leaf", "outside"} {
		t.Run(kind, func(t *testing.T) {
			base := t.TempDir()
			project := filepath.Join(base, "project")
			if err := os.Mkdir(project, 0o700); err != nil {
				t.Fatal(err)
			}
			actual := filepath.Join(base, "target")
			dst := "dst"
			link := func(old, path string) {
				t.Helper()
				if err := os.Symlink(old, path); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			}
			switch kind {
			case "root":
				actual = filepath.Join(project, dst)
				alias := filepath.Join(base, "alias")
				link(project, alias)
				project = alias
			case "parent":
				link(base, filepath.Join(project, "pkg"))
				dst = "pkg/target"
			case "leaf":
				link(actual, filepath.Join(project, dst))
			case "outside":
				dst = "../target"
			}
			if err := os.WriteFile(actual, []byte("old"), 0o600); err != nil {
				t.Fatal(err)
			}
			result := rollbackCopyAndFail(t, project, dst)
			if result.StepsRun != 1 || len(result.Changes) != 0 {
				t.Errorf("unsafe copy reached verification: %v", result.Error)
			}
			if got, err := os.ReadFile(actual); err != nil || string(got) != "old" {
				t.Errorf("unsafe destination now contains %q, %v", got, err)
			}
		})
	}
}

func rollbackCopyAndFail(t *testing.T, dir, dst string, more ...Operation) *Result {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "source"), []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	edit := &EditStep{Operations: append([]Operation{rollbackCopy("source", dst)}, more...)}
	edit.ID, edit.Name = "edit", "Edit"
	verify := &VerifyStep{Command: "false"}
	verify.ID, verify.Name = "verify", "Verify"
	verify.DependsOn = []string{"edit"}
	rec := &Recipe{Name: "rollback", Version: "1.0.0", OnFailure: FailureModeRollback, Steps: []Step{edit, verify}}
	result, err := NewExecutor(dir, Options{}).Execute(rec, Options{})
	if err != nil || result.Success || result.Error == nil {
		t.Fatalf("wanted a recipe failure: %v, %v", result, err)
	}
	return result
}
