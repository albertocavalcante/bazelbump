// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package starlark

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPreviewComposition(t *testing.T) {
	replace := func(old, new string) Operation {
		return &ReplaceTextOp{baseOperation: baseOperation{Type: "replace_text"}, Old: old, New: new, FilePatterns: []string{"BUILD"}}
	}
	step := func(id, dep string, ops ...Operation) *EditStep {
		s := &EditStep{Operations: ops}
		s.ID, s.Name = id, id
		if dep != "" {
			s.DependsOn = []string{dep}
		}
		return s
	}
	const original = "java_library(name = \"demo\")\n"
	for _, tt := range []struct {
		name    string
		steps   []Step
		want    string
		changes int
	}{
		{"two steps", []Step{step("first", "", replace("demo", "middle")), step("last", "first", replace("middle", "final"))}, "java_library(name = \"final\")\n", 1},
		{"same step", []Step{step("one", "", replace("demo", "middle"), replace("middle", "final"))}, "java_library(name = \"final\")\n", 1},
		{"cancel module edits", []Step{step("add", "", &EnsureBazelDepOp{baseOperation: baseOperation{Type: "ensure_bazel_dep"}, Name: "rules_java", Version: "8.6.3"}), step("remove", "add", &RemoveBazelDepOp{baseOperation: baseOperation{Type: "remove_bazel_dep"}, Name: "rules_java"})}, original, 0},
	} {
		for _, withState := range []bool{false, true} {
			name := tt.name
			if withState {
				name += " with state"
			}
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				const module = "module(name = \"demo\")\n"
				for file, body := range map[string]string{"BUILD": original, "MODULE.bazel": module} {
					if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0600); err != nil {
						t.Fatal(err)
					}
				}
				check := func(file, want string) {
					t.Helper()
					got, err := os.ReadFile(filepath.Join(dir, file))
					if err != nil || string(got) != want {
						t.Fatalf("%s = %q, %v, want %q", file, got, err, want)
					}
				}
				run := func(dry bool) *Result {
					t.Helper()
					rec := &Recipe{Name: "compose", Version: "1.0.0", Steps: tt.steps}
					opts := Options{DryRun: dry}
					var r *Result
					var err error
					if withState {
						r, err = NewExecutorWithOptions(dir, opts).ExecuteWithState(rec, opts)
					} else {
						r, err = NewExecutor(dir, opts).Execute(rec, opts)
					}
					if err != nil {
						t.Fatal(err)
					}
					if !r.Success {
						t.Fatal(r.Error)
					}
					return r
				}
				preview := run(true)
				check("BUILD", original)
				check("MODULE.bazel", module)
				if n := len(preview.Changes); n != tt.changes {
					t.Fatalf("preview has %d changes, want %d", n, tt.changes)
				}
				if tt.changes != 0 {
					c := preview.Changes[0]
					if string(c.OldContent) != original || string(c.NewContent) != tt.want {
						t.Errorf("preview = %q -> %q", c.OldContent, c.NewContent)
					}
				}
				var n int
				for _, s := range preview.StepResults {
					n += len(s.Changes)
				}
				if n != 2 {
					t.Errorf("preview recorded %d operations, want 2", n)
				}
				run(false)
				check("BUILD", tt.want)
				check("MODULE.bazel", module)
			})
		}
	}
}

func TestPreviewCopyScanDelete(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "template"), []byte("java_library(name = \"example\")\n"), 0600); err != nil {
		t.Fatal(err)
	}
	copyStep := &EditStep{Operations: []Operation{&CopyFileOp{baseOperation: baseOperation{Type: "copy_file"}, Src: "template", Dst: "BUILD"}}}
	copyStep.ID, copyStep.Name = "copy", "copy"
	scan := &ScanStep{FilePatterns: []string{"BUILD"}, Patterns: []string{"java_library"}}
	scan.ID, scan.Name, scan.DependsOn = "find", "find", []string{"copy"}
	del := &EditStep{Operations: []Operation{&DeleteFileOp{baseOperation: baseOperation{Type: "delete_file"}, Path: "BU*"}}}
	del.ID, del.Name, del.DependsOn = "del", "del", []string{"find"}
	after := *scan
	after.ID, after.Name, after.DependsOn = "after", "after", []string{"del"}
	r, err := NewExecutor(dir, Options{}).Execute(&Recipe{Name: "flow", Version: "1.0.0", Steps: []Step{copyStep, scan, del, &after}}, Options{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Success {
		t.Fatal(r.Error)
	}
	if len(r.Changes) != 0 || r.StepResults[1].Output.(*ScanResult).Count != 1 || r.StepResults[3].Output.(*ScanResult).Count != 0 {
		t.Fatalf("unexpected preview: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(dir, "BUILD")); !os.IsNotExist(err) {
		t.Fatalf("preview touched BUILD: %v", err)
	}
}
