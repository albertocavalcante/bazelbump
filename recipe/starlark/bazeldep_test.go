// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package starlark

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureBazelDepAfterMultiLineCall(t *testing.T) {
	const before = "bazel_dep(\n    name = \"rules_go\",\n    version = \"0.50.1\",\n)\n"
	dir := t.TempDir()
	path := filepath.Join(dir, "MODULE.bazel")
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}

	step := &EditStep{Operations: []Operation{
		&EnsureBazelDepOp{baseOperation: baseOperation{Type: "x"}, Name: "rules_cc", Version: "0.1.1"},
	}}
	step.ID, step.Name = "dep", "Dep"
	recipe := &Recipe{Name: "dep", Version: "1.0.0", Steps: []Step{step}}

	if _, err := NewExecutor(dir, Options{}).Execute(recipe, Options{}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := before + "bazel_dep(name = \"rules_cc\", version = \"0.1.1\")\n"
	if string(got) != want {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
}
