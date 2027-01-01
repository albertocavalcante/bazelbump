// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package starlark

import (
	"os"
	"path/filepath"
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
