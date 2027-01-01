// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package starlark

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const twoScans = `
cc = scan(id = "cc", files = ["BUILD"], patterns = ["cc_library\\("])
sh = scan(id = "sh", files = ["BUILD"], patterns = ["sh_binary\\("])

recipe(
    name = "two-scans",
    version = "1.0.0",
    steps = [cc, sh, edit(id = "load", depends_on = ["cc", "sh"], operations = [
        ensure_load_for_detected(cc),
        ensure_load_for_detected(sh),
    ])],
)
`

// Each call must use the scan it was given, on every run.
func TestEnsureLoadForDetectedUsesItsScan(t *testing.T) {
	script := filepath.Join(t.TempDir(), "two-scans.star")
	if err := os.WriteFile(script, []byte(twoScans), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		dir := t.TempDir()
		path := filepath.Join(dir, "BUILD")
		if err := os.WriteFile(path, []byte("cc_library(name = \"a\")\nsh_binary(name = \"b\")\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		result, err := NewExecutor(dir, Options{}).ExecuteFromFile(script, Options{})
		if err != nil || !result.Success {
			t.Fatalf("result = %+v, err = %v", result, err)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, rule := range []string{"\"cc_library\")", "\"sh_binary\")"} {
			if !strings.Contains(string(got), rule) {
				t.Fatalf("no load of %s in:\n%s", rule, got)
			}
		}
	}

	step := &EditStep{Operations: []Operation{&EnsureLoadForDetectedOp{
		baseOperation: baseOperation{Type: "ensure_load_for_detected"},
		ScanResultRef: &ScanResult{StepID: "absent"},
	}}}
	step.ID, step.Name = "load", "Load"
	recipe := &Recipe{Name: "no-scan", Version: "1.0.0", Steps: []Step{step}}
	result, err := NewExecutor(t.TempDir(), Options{}).Execute(recipe, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Success {
		t.Error("expected a failure when the scan has no results")
	}
}

// Using a scan's result makes the edit run after the scan, even when the edit's
// ID sorts first and it declares no depends_on.
func TestEnsureLoadForDetectedDependsOnItsScan(t *testing.T) {
	const script = `
found = scan(id = "find", files = ["BUILD"], patterns = ["cc_library\\("])
recipe(
    name = "implicit",
    version = "1.0.0",
    steps = [found, edit(id = "add-loads", operations = [ensure_load_for_detected(found)])],
)
`
	dir := t.TempDir()
	recipePath := filepath.Join(t.TempDir(), "implicit.star")
	path := filepath.Join(dir, "BUILD")
	for name, content := range map[string]string{recipePath: script, path: "cc_library(name = \"a\")\n"} {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	result, err := NewExecutor(dir, Options{}).ExecuteFromFile(recipePath, Options{})
	if err != nil || !result.Success {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "\"cc_library\")") {
		t.Errorf("no load added:\n%s", got)
	}
}
