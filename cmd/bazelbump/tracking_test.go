// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/bazelbump/pkg/track"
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

func TestUndoRefusesToGuess(t *testing.T) {
	const original = "cc_library(name = \"a\")\n"
	setup := func(t *testing.T) string {
		t.Helper()
		t.Setenv("HOME", t.TempDir())
		dir := t.TempDir()
		write(t, dir, "MODULE.bazel", "module(name = \"demo\")\n")
		write(t, dir, "BUILD.bazel", original)
		t.Chdir(dir)
		if err := runRecipeRun([]string{"autoload-migration"}); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	snapshot := func(t *testing.T) (string, *track.RunInfo) {
		t.Helper()
		info, err := track.ReadLastRun(".")
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Join(track.SnapshotsDir("."), info.SnapshotID), info
	}

	t.Run("missing backup", func(t *testing.T) {
		setup(t)
		dir, _ := snapshot(t)
		if err := os.RemoveAll(filepath.Join(dir, "files")); err != nil {
			t.Fatal(err)
		}
		if err := runUndo([]string{"--force"}); err == nil {
			t.Fatal("undo succeeded without backups")
		}
		for _, name := range []string{"MODULE.bazel", "BUILD.bazel"} {
			if _, err := os.Stat(name); err != nil {
				t.Error(err)
			}
		}
	})

	t.Run("interrupted run", func(t *testing.T) {
		setup(t)
		dir, info := snapshot(t)
		// An interrupted run never records what it left.
		info.AfterHashes = nil
		data, err := json.Marshal(info)
		if err != nil {
			t.Fatal(err)
		}
		write(t, dir, "metadata.json", string(data))
		write(t, ".", ".bazelbump/last-run.json", string(data))
		if err := runUndo(nil); err == nil {
			t.Fatal("undo overwrote files of an interrupted run without --force")
		}
		if err := runUndo([]string{"--force"}); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile("BUILD.bazel"); string(got) != original {
			t.Errorf("BUILD.bazel = %q", got)
		}
	})

	t.Run("path outside the project", func(t *testing.T) {
		project := setup(t)
		dir, info := snapshot(t)
		victim := filepath.Join(filepath.Dir(project), "victim")
		write(t, filepath.Dir(project), "victim", "keep\n")
		info.ModifiedFiles = []string{"../victim"}
		info.BeforeHashes = map[string]string{"../victim": ""}
		data, err := json.Marshal(info)
		if err != nil {
			t.Fatal(err)
		}
		write(t, dir, "metadata.json", string(data))
		write(t, ".", ".bazelbump/last-run.json", string(data))
		if err := runUndo([]string{"--force"}); err == nil {
			t.Fatal("undo accepted a path outside the project")
		}
		if _, err := os.Stat(victim); err != nil {
			t.Error(err)
		}
	})
}

func TestResumedUndoNote(t *testing.T) {
	dir := t.TempDir()
	tracker, err := startTracking(dir, "w", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := tracker.TrackFile(filepath.Join(dir, "a.txt")); err != nil {
		t.Fatal(err)
	}

	// Interrupted: nothing was recorded after the change.
	if got := resumedUndoNote(dir, "w"); !strings.Contains(got, "--force --snapshot ") {
		t.Errorf("interrupted run: note = %q", got)
	}
	if got := resumedUndoNote(dir, "other"); got != "" {
		t.Errorf("another recipe: note = %q", got)
	}
	write(t, dir, "a.txt", "x")
	finishTracking(tracker, true)
	if got := resumedUndoNote(dir, "w"); got != "" {
		t.Errorf("finished run: note = %q", got)
	}
}

func TestUndoOneFileUnderTwoNames(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "real.txt", "aa")
	if err := os.Symlink("real.txt", filepath.Join(dir, "alias.txt")); err != nil {
		t.Skipf("no symlinks: %v", err)
	}
	tracker, err := startTracking(dir, "alias", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ name, content string }{{"alias.txt", "ab"}, {"real.txt", "abab"}} {
		if err := tracker.TrackFile(filepath.Join(dir, step.name)); err != nil {
			t.Fatal(err)
		}
		write(t, dir, step.name, step.content)
	}
	finishTracking(tracker, true)

	if err := tracker.Undo(""); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "real.txt")); string(got) != "aa" {
		t.Errorf("real.txt = %q, want %q", got, "aa")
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

func TestDryRunLeavesNoRecipeState(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	write(t, dir, ".bazelbump/recipes/touch.star", starRecipe)
	write(t, dir, "BUILD.bazel", "cc_library(name = \"a\")\n")
	write(t, dir, ".bazelrc", "build --color=yes\n")
	args := []string{"--dry-run", "--path", dir, "--json"}
	if err := runRecipeRun(append(args, "touch")); err != nil {
		t.Fatal(err)
	}
	for mode, want := range map[string]string{"terminal": "Starting run", "json": `"event":"file_changed"`} {
		out := recipeOutput(t, []string{"--dry-run", "--path", dir, "--progress=" + mode, "touch"})
		if !strings.Contains(out, want) {
			t.Errorf("missing %s progress in %s", mode, out)
		}
	}
	for _, flag := range []string{"--resume", "--resume-run=missing"} {
		if err := runRecipeRun(append(args, flag, "touch")); err == nil || !strings.Contains(err.Error(), "--dry-run") {
			t.Errorf("expected dry run rejection for %s, got %v", flag, err)
		}
	}
	files, err := os.ReadDir(filepath.Join(dir, ".bazelbump"))
	if err != nil || len(files) != 1 || files[0].Name() != "recipes" {
		t.Fatalf("unexpected preview state %v, %v", files, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "new.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("copy created during preview: %v", err)
	}
}

func recipeOutput(t *testing.T, args []string) string {
	t.Helper()
	dst, err := os.CreateTemp(t.TempDir(), "output")
	if err != nil {
		t.Fatal(err)
	}
	prev := os.Stdout
	os.Stdout = dst
	defer func() { os.Stdout = prev }()
	if err := runRecipeRun(args); err != nil {
		t.Fatal(err)
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := os.ReadFile(dst.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}
