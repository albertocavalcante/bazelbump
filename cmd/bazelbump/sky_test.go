// Copyright 2027 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	recipestar "github.com/albertocavalcante/bazelbump/recipe/starlark"
)

const sampleBuild = `java_library(name="lib", deps=select({":linux": [":util"], ":other": [":util"]}))`

// Run the test binary as a standalone planner. Check the complete argument
// vector and the actual snapshot sent to stdin before returning one deletion.
func TestMain(m *testing.M) {
	if root := os.Getenv("BAZELBUMP_TEST_SKY_ROOT"); root != "" && len(os.Args) > 1 && os.Args[1] == "edit" {
		src, err := io.ReadAll(os.Stdin)
		want := []string{"edit", "remove", "deps", "--workspace", root, "--target", "//:lib", "--label", ":util", "--stdin", "--output=json", "--branch", ":linux"}
		if err != nil || string(src) != sampleBuild || !slices.Equal(want, os.Args[1:]) {
			os.Exit(9)
		}
		if err := json.NewEncoder(os.Stdout).Encode(skyResponse()); err != nil {
			os.Exit(10)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func skyResponse() map[string]any {
	start := strings.Index(sampleBuild, `":util"`)
	return map[string]any{
		"schema": "sky.edit.result.v1", "scope": "bazel", "operation": "remove", "status": "change", "reason": "would_change", "exit": 0,
		"path": "BUILD", "before_sha256": skyDigest([]byte(sampleBuild)), "after_sha256": skyDigest([]byte(strings.Replace(sampleBuild, `":util"`, "", 1))),
		"edits": []map[string]any{{"start": start, "end": start + len(`":util"`), "replacement": ""}},
	}
}

func TestSkyRecipeRun(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root := t.TempDir()
	t.Setenv("BAZELBUMP_TEST_SKY_ROOT", root)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, "MODULE.bazel", "")
	write(t, root, "BUILD", sampleBuild)
	write(t, root, ".bazelbump/recipes/cleanup.star", `recipe(name="cleanup",version="1",steps=[
 edit(id="cleanup",operations=[remove_rule_dep(target="//:lib",label=":util",branch=":linux")]),
])`)
	args := []string{"cleanup", "--path", root, "--json", "--sky", bin}
	for _, flag := range []string{"--resume", "--resume-run=prior"} {
		if err := runRecipeRun(append(slices.Clone(args), flag)); err == nil || !strings.Contains(err.Error(), "--sky") {
			t.Fatalf("resume with --sky: %v", err)
		}
	}
	for _, dry := range []bool{true, false} {
		flags := slices.Clone(args)
		if dry {
			flags = append(flags, "--dry-run")
		}
		if err := runRecipeRun(flags); err != nil {
			t.Fatal(err)
		}
		want := sampleBuild
		if !dry {
			want = strings.Replace(sampleBuild, `":util"`, "", 1)
		}
		if data, err := os.ReadFile(filepath.Join(root, "BUILD")); err != nil || string(data) != want {
			t.Fatalf("dry=%t, got %q: %v", dry, data, err)
		}
	}
}

func TestSkyProtocol(t *testing.T) {
	req := recipestar.RuleDepRequest{Path: "BUILD", Source: []byte(sampleBuild)}
	run := func(r map[string]any, code int) (recipestar.RuleDepPlan, error) {
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		return decodePreview(req, data, code)
	}
	absent := skyResponse()
	absent["status"], absent["reason"], absent["edits"], absent["after_sha256"] = "unchanged", "already_absent", []any{}, absent["before_sha256"]
	if p, err := run(absent, 0); err != nil || p.Delete != nil {
		t.Fatalf("%+v %v", p, err)
	}
	for key, value := range map[string]any{"schema": "sky.edit.result.v2", "exit": 1, "status": "unknown", "reason": "other", "operation": "set", "scope": "written", "path": "other/BUILD", "before_sha256": "stale", "after_sha256": "mismatch", "edits": nil} {
		r := skyResponse()
		r[key] = value
		if _, err := run(r, 0); err == nil {
			t.Errorf("accepted altered %s", key)
		}
	}
	for _, d := range []any{[]any{}, []any{nil}, []any{map[string]any{"start": 0, "end": 10000, "replacement": ""}}, []any{map[string]any{"start": 0, "end": 1, "replacement": "x"}}} {
		r := skyResponse()
		r["edits"] = d
		if _, err := run(r, 0); err == nil {
			t.Errorf("accepted %v", d)
		}
	}
	if _, err := run(skyResponse(), 3); err == nil {
		t.Error("accepted process exit mismatch")
	}
	if _, err := skyPlanner("sky"); err == nil {
		t.Error("accepted PATH lookup")
	}
	var dst skyOutput
	if _, err := io.Copy(&dst, bytes.NewReader(make([]byte, 65537))); err == nil || !dst.overflow {
		t.Fatal("no output limit")
	}
	r := skyResponse()
	r["exit"], r["reason"], r["status"] = 3, "protected", "refused"
	if _, err := run(r, 3); err == nil || !strings.Contains(fmt.Sprint(err), "protected") {
		t.Fatalf("refusal reason: %v", err)
	}
}

func TestSkyExecutableIdentity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX execute permissions")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "sky")
	const original = "planner"
	write(t, dir, "sky", original)
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := skyPlanner(path); err == nil {
		t.Fatal("accepted a non-executable planner")
	}
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatal(err)
	}
	plan, err := skyPlanner(path)
	if err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		if _, err := plan(recipestar.RuleDepRequest{ProjectPath: dir}); err == nil || !strings.Contains(err.Error(), "executable changed") {
			t.Fatalf("changed program: %v", err)
		}
	}
	if err := os.WriteFile(path, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	check()
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(original), 0o700); err != nil {
		t.Fatal(err)
	}
	check()
}
