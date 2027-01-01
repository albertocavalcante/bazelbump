// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package recipe

import (
	"os"
	"path/filepath"
	"testing"
)

// A loaded name, a comment and a string are not uses of a native rule.
func TestAutoloadMigrationIgnoresWhatIsNotACall(t *testing.T) {
	tests := []struct {
		name, build string
		changed     bool
	}{
		{"multi-line load", "load(\n    \"//tools:cc.bzl\",\n    \"cc_library\",\n)\n\ncc_library(name = \"a\")\n", false},
		{"renamed load", "load(\"//t:c.bzl\", cc_library = \"mine\")\ncc_library(name = \"a\")\n", false},
		{"defined here", "def cc_library(name):\n    pass\n\ncc_library(name = \"a\")\n", false},
		{"comment and strings", "# cc_library( is here\nx = \"cc_library(\"\n\"\"\"\ncc_library(\n\"\"\"\n", false},
		{"does not parse", "load(\"//t:c.bzl\", \"cc_library\")\ncc_library(name = \"a\")\nx = = 1\n", false},
		{"real use", "x = \"#\"; cc_library(name = \"a\")  # c\n", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range map[string]string{"BUILD": tt.build, "MODULE.bazel": "module(name = \"m\")\n"} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			engine := NewEngine()
			result, err := engine.Run("autoload-migration", Options{ProjectPath: dir})
			if err != nil || !result.Success {
				t.Fatalf("result = %+v, err = %v", result, err)
			}
			if changed := len(result.Changes) > 0; changed != tt.changed {
				for _, c := range result.Changes {
					t.Logf("%s:\n%s", c.Path, c.NewContent)
				}
				t.Errorf("changed = %v, want %v", changed, tt.changed)
			}
		})
	}
}
