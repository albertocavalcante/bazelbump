// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseArgs(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		max        int
		positional []string
		dryRun     bool
		wantErr    bool
	}{
		{name: "flag first", args: []string{"--dry-run", "a"}, max: 1, positional: []string{"a"}, dryRun: true},
		{name: "flag last", args: []string{"a", "--dry-run"}, max: 1, positional: []string{"a"}, dryRun: true},
		{name: "terminator", args: []string{"--", "--dry-run"}, max: 1, positional: []string{"--dry-run"}},
		{name: "extra argument", args: []string{"a", "b"}, max: 1, wantErr: true},
		{name: "unknown flag after argument", args: []string{"a", "--nope"}, max: 1, wantErr: true},
		{name: "no limit", args: []string{"a", "--dry-run", "b"}, max: -1, positional: []string{"a", "b"}, dryRun: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := flag.NewFlagSet("t", flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			dryRun := fs.Bool("dry-run", false, "")
			got, err := parseArgs(fs, tt.args, tt.max)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if !reflect.DeepEqual(got, tt.positional) || *dryRun != tt.dryRun {
				t.Errorf("got %q dryRun=%v, want %q dryRun=%v", got, *dryRun, tt.positional, tt.dryRun)
			}
		})
	}
}

func TestRecipeRunHonorsFlagsAfterName(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	files := map[string]string{
		"MODULE.bazel": "module(name = \"demo\")\n",
		"BUILD.bazel":  "cc_library(name = \"a\")\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// The project is the working directory, so a dropped --dry-run would
	// change the files checked below.
	t.Chdir(dir)
	if err := runRecipeRun([]string{"autoload-migration", "--dry-run"}); err != nil {
		t.Fatal(err)
	}

	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("%s was modified by a dry run:\n%s", name, got)
		}
	}
}
