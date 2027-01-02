// Copyright 2027 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package starlark

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAutoloadExampleUsesDetectedFamilies(t *testing.T) {
	const java = "java_library(name = \"lib\")\n"
	const module = "module(name = \"example\")\n"
	script, err := filepath.Abs("../../examples/recipes/autoload-migration.star")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, build, deps string
		want              []string
	}{
		{"java", java + "java_library(name = \"other\")\n", "", []string{"rules_java"}},
		{"mixed", java + "cc_library(name = \"cc\")\n", "", []string{"rules_java", "rules_cc"}},
		{"loaded", "load(\"@rules_java//java:defs.bzl\", \"java_library\")\n" + java, "", nil},
		{"none", "filegroup(name = \"data\")\n", "", nil},
		{"existing", java, "bazel_dep(name = \"rules_java\", version = \"99.0.0\")\n", []string{"rules_java"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for file, src := range map[string]string{"BUILD": tt.build, "MODULE.bazel": module + tt.deps, ".bazelversion": "8.0.0\n"} {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(src), 0600); err != nil {
					t.Fatal(err)
				}
			}
			read := func(file string) string {
				data, err := os.ReadFile(filepath.Join(dir, file))
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			run := func(dry bool) []*FileChange {
				opts := Options{DryRun: dry, NoVerify: true}
				r, err := NewExecutor(dir, opts).ExecuteFromFile(script, opts)
				if err != nil || !r.Success {
					t.Fatalf("execution failed: %+v, %v", r, err)
				}
				return r.Changes
			}
			preview := run(true)
			if read("MODULE.bazel") != module+tt.deps || read("BUILD") != tt.build {
				t.Fatal("preview wrote files")
			}
			run(false)
			for _, c := range preview {
				if read(filepath.Base(c.Path)) != string(c.NewContent) {
					t.Fatalf("preview differs for %s", c.Path)
				}
			}
			got := read("MODULE.bazel")
			if strings.Count(got, "bazel_dep(") != len(tt.want) || !strings.Contains(got, tt.deps) {
				t.Fatalf("want %v, got %s", tt.want, got)
			}
			for _, dep := range tt.want {
				if !strings.Contains(got, dep) || !strings.Contains(read("BUILD"), "@"+dep+"//") {
					t.Errorf("missing %s in module or loads", dep)
				}
			}
			if len(tt.want) == 0 && read("BUILD") != tt.build {
				t.Error("unexpected BUILD edit")
			}
			if changes := run(true); len(changes) != 0 {
				t.Errorf("second preview: %+v", changes)
			}
		})
	}
}
