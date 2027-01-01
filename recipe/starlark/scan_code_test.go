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

// A loaded name is not reported, whatever the shape of the pattern.
func TestScanFileSkipsLoadedNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "BUILD")
	if err := os.WriteFile(path, []byte("load(\"//t:c.bzl\", \"cc_library\")\n# cc_library( x\ncc_library( name = \"a\")\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, pattern := range []string{`\bcc_library\b`, `cc_library\s*\(\s*`, `cc_library`} {
		matches, err := NewExecutor(filepath.Dir(path), Options{}).scanFile(path, []*regexp.Regexp{regexp.MustCompile(pattern)})
		if err != nil || len(matches) != 0 {
			t.Errorf("%s: matches = %+v, err = %v", pattern, matches, err)
		}
	}
}

// A scan for a name, not a call, still finds what the file defines.
func TestScanFileFindsDefinedNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "defs.bzl")
	if err := os.WriteFile(path, []byte("RULES_VERSION = \"1\"\nx = RULES_VERSION\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	matches, err := NewExecutor(filepath.Dir(path), Options{}).scanFile(path, []*regexp.Regexp{regexp.MustCompile(`RULES_VERSION`)})
	if err != nil || len(matches) != 2 {
		t.Errorf("matches = %+v, err = %v, want 2", matches, err)
	}
}
