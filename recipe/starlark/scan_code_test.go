// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package starlark

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func TestScanFileFindsCallsInCodeOnly(t *testing.T) {
	const build = "load(\n    \"//t:c.bzl\",\n    \"cc_test\",\n)\n# cc_library( TODO\ncc_test(name = \"t\")\ncc_library(name = \"a\")\n"
	path := filepath.Join(t.TempDir(), "BUILD")
	if err := os.WriteFile(path, []byte(build), 0o600); err != nil {
		t.Fatal(err)
	}
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`cc_library\s*\(`), regexp.MustCompile(`cc_test\s*\(`), regexp.MustCompile(`TODO`),
	}
	matches, err := NewExecutor(filepath.Dir(path), Options{}).scanFile(path, patterns)
	if err != nil {
		t.Fatal(err)
	}
	var lines []int
	for _, m := range matches {
		lines = append(lines, m.Line)
	}
	if len(lines) != 2 || lines[0] != 5 || lines[1] != 7 {
		t.Errorf("matched lines %v, want the TODO on 5 and the call on 7", lines)
	}
}
