// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const starRecipe = `recipe(
    name = "touch",
    version = "1.0.0",
    description = "edit and create files",
    steps = [edit(id = "e", name = "e", operations = [
        ensure_flag("jobs", value = "4"),
        copy_file(src = "BUILD.bazel", dst = "new.txt"),
    ])],
)
`

func TestUndoAfterRecipeRun(t *testing.T) {
	tests := []struct {
		name   string
		recipe string
		git    bool
	}{
		{name: "built-in recipe", recipe: "autoload-migration"},
		{name: "built-in recipe in git", recipe: "autoload-migration", git: true},
		{name: "starlark recipe", recipe: "touch"},
		{name: "starlark recipe in git", recipe: "touch", git: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			dir := t.TempDir()
			files := map[string]string{
				"MODULE.bazel": "module(name = \"demo\")\n",
				"BUILD.bazel":  "cc_library(name = \"a\")\n",
				".bazelrc":     "build --color=yes\n",
			}
			write(t, dir, ".bazelbump/recipes/touch.star", starRecipe)
			for name, content := range files {
				write(t, dir, name, content)
			}
			if tt.git {
				// Nothing is committed, so git alone could not restore these.
				if out, err := exec.CommandContext(t.Context(), "git", "init", "-q", dir).CombinedOutput(); err != nil {
					t.Fatalf("git init: %v: %s", err, out)
				}
			}
			t.Chdir(dir)

			if err := runRecipeRun([]string{tt.recipe}); err != nil {
				t.Fatal(err)
			}
			// A second run that changes nothing must not hide the first.
			if tt.recipe == "autoload-migration" {
				if err := runRecipeRun([]string{tt.recipe}); err != nil {
					t.Fatal(err)
				}
			}
			if err := runUndo(nil); err != nil {
				t.Fatal(err)
			}

			for name, want := range files {
				got, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != want {
					t.Errorf("%s = %q, want %q", name, got, want)
				}
			}
			if _, err := os.Stat(filepath.Join(dir, "new.txt")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("new.txt still exists: %v", err)
			}
		})
	}
}

func TestUndoKeepsLaterEdits(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	write(t, dir, "MODULE.bazel", "module(name = \"demo\")\n")
	write(t, dir, "BUILD.bazel", "cc_library(name = \"a\")\n")
	t.Chdir(dir)
	if err := runRecipeRun([]string{"autoload-migration"}); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "BUILD.bazel", "# edited by hand\n")

	if err := runUndo(nil); err == nil {
		t.Fatal("undo overwrote a later edit without --force")
	}
	if got, _ := os.ReadFile("BUILD.bazel"); string(got) != "# edited by hand\n" {
		t.Fatalf("BUILD.bazel = %q", got)
	}
	if err := runUndo([]string{"--force"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile("BUILD.bazel"); string(got) != "cc_library(name = \"a\")\n" {
		t.Errorf("BUILD.bazel = %q", got)
	}
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
