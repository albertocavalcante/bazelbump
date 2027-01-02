// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package starlark

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCallbackPreview(t *testing.T) {
	t.Chdir(t.TempDir())
	const dir = "workspace"
	if err := os.MkdirAll(filepath.Join(dir, "pkg"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"BUILD":    `cc_library(name = "old")`,
		"pkg/gone": "original",
		"pkg/keep": "untouched",
		"pkg.txt":  "after the pkg subtree",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	const script = `
def inspect(ctx):
    if fs.read("BUILD") != 'cc_library(name = "new")':
        fail("stale source")
    if read_file("pkg/BUILD") != fs.read("BUILD") or not file_exists("pkg/BUILD"):
        fail("missing copy")
    if fs.exists("pkg/gone") or fs.read("pkg/gone", default="absent") != "absent":
        fail("deleted file is still present")
    if fs.parse_build("BUILD").rules()[0].name != "new" or parse_build_file("pkg/BUILD").rules()[0].name != "new":
        fail("stale rule")
    if fs.list_dir("pkg") != ["BUILD", "keep"] or list_dir(".") != ["BUILD", "pkg", "pkg.txt"]:
        fail("directory contents")
    entries = fs.list_dir(".", recursive=True)
    if len(entries) != 5 or entries[-1] != "pkg.txt":
        fail("recursive listing")
    if fs.glob("pkg/*") != entries[2:4]:
        fail("nested files or ordering")
    if glob("**/BUILD") != ["BUILD", entries[2]] or fs.glob("**/BUILD", exclude=["BUILD"]) != [entries[2]]:
        fail("recursive glob")
    return []

def followup(ctx):
    inspect(ctx)
    return [replace_text(old="new", new="final", files=["BUILD"])]

recipe(name="views", version="1", steps=[
    edit(id="a", operations=[
        replace_text(old="old", new="new", files=["BUILD"]),
        copy_file(src="BUILD", dst="pkg/BUILD"),
        delete_file(path="pkg/gone"),
    ]),
    scan(id="b", impl=inspect),
    edit(id="c", depends_on=["b"], operations=followup),
])
`
	interp := NewInterpreter(WithProjectPath(dir))
	rec, err := interp.LoadString("test.star", script)
	if err != nil {
		t.Fatal(err)
	}
	// scan() has no depends_on keyword. Declare the fixture's ordering here.
	rec.Steps[1].(*ScanStep).DependsOn = []string{"a"}
	executor := NewExecutorWithInterpreter(dir, Options{}, interp)
	run := func(opts Options) *Result {
		t.Helper()
		r, err := executor.Execute(rec, opts)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	preview := run(Options{DryRun: true})
	if !preview.Success || len(preview.Changes) != 3 {
		t.Fatalf("preview: %+v", preview)
	}
	if _, err := os.Stat(filepath.Join(dir, "pkg", "BUILD")); !os.IsNotExist(err) {
		t.Fatalf("preview wrote copy: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "BUILD")); err != nil || string(got) != `cc_library(name = "old")` {
		t.Fatalf("preview touched source: %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "pkg", "gone")); err != nil || string(got) != "original" {
		t.Fatalf("preview deleted source: %q, %v", got, err)
	}
	// A fresh callback on the same interpreter must start at the disk view.
	if r := run(Options{DryRun: true, StepID: "b"}); r.Success || r.Error == nil || !strings.Contains(r.Error.Error(), "stale source") {
		t.Fatalf("second execution: %+v", r)
	}
	if r := run(Options{}); !r.Success {
		t.Fatal(r.Error)
	}
	for _, change := range preview.Changes {
		got, err := os.ReadFile(change.Path)
		if change.deleted {
			if !os.IsNotExist(err) {
				t.Fatalf("expected deletion of %s, got %v", change.Path, err)
			}
		} else if err != nil || string(got) != string(change.NewContent) || string(got) != `cc_library(name = "final")` {
			t.Fatalf("applied %s: %q, %v", change.Path, got, err)
		}
	}
}

func TestCallbackPreviewSandbox(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	interp := NewInterpreter(WithProjectPath(dir))
	rec, err := interp.LoadString("sandbox.star", `
def check(ctx):
    fs.read("../file", default="missing")
    return []

recipe(name="sandbox", version="1", steps=[
    edit(id="change", operations=[replace_text(old="before", new="after", files=["file"])]),
    edit(id="check", depends_on=["change"], operations=check),
])
`)
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewExecutorWithInterpreter(dir, Options{}, interp).Execute(rec, Options{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if r.Success || r.Error == nil || !strings.Contains(r.Error.Error(), "escapes project directory") {
		t.Fatalf("callback did not enforce the project path: %+v", r)
	}
}

func TestCallbackPreviewCaseAlias(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{"BUILD": `cc_library(name = "old")`, "new": `cc_library(name = "new")`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "build")); os.IsNotExist(err) {
		t.Skip("requires a case-insensitive filesystem")
	} else if err != nil {
		t.Fatal(err)
	}
	interp := NewInterpreter(WithProjectPath(dir))
	rec, err := interp.LoadString("alias.star", `
def inspect(ctx):
    if fs.read("BUILD") != fs.read("new") or fs.parse_build("BUILD").rules()[0].name != "new":
        fail("stale BUILD")
    if fs.read("BuIlD") != fs.read("BUILD"):
        fail("stale alias")
    if fs.list_dir(".") != ["BUILD", "new"] or fs.glob("*") != ["BUILD", "new"]:
        fail("duplicate BUILD")
    return [delete_file(path="build")]

def check_deleted(ctx):
    if fs.exists("BUILD") or fs.exists("build") or fs.glob("*") != ["new"] or fs.list_dir(".") != ["new"]:
        fail("deleted alias")
    return []

recipe(name="alias", version="1", steps=[
    edit(id="copy", operations=[copy_file(src="new", dst="build")]),
    edit(id="inspect", depends_on=["copy"], operations=inspect),
    edit(id="deleted", depends_on=["inspect"], operations=check_deleted),
])
`)
	if err != nil {
		t.Fatal(err)
	}
	for _, dry := range []bool{true, false} {
		r, err := NewExecutorWithInterpreter(dir, Options{}, interp).Execute(rec, Options{DryRun: dry})
		if err != nil {
			t.Fatal(err)
		}
		if !r.Success {
			t.Fatalf("dry=%t: %v", dry, r.Error)
		}
	}
}
