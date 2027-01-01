// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package recipe

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBuiltinBazelDepAfterMultiLineCall(t *testing.T) {
	const before = "bazel_dep(\n    name = \"rules_go\",\n    version = \"0.50.1\",\n)\n"
	dir := t.TempDir()
	path := filepath.Join(dir, "MODULE.bazel")
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}

	needed := map[string]NativeRuleMapping{"rules_cc": {DepName: "rules_cc", DepVersion: "0.1.1"}}
	if _, err := NewEngine().ensureBazelDep(&Context{ProjectPath: dir}, "rules_cc", "0.1.1", needed); err != nil {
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
