// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package starlark

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type ruleDepTracker func(string) error

func (f ruleDepTracker) TrackFile(path string) error { return f(path) }

func runRuleDep(t *testing.T, root, ops string, opts Options) *Result {
	t.Helper()
	src := `recipe(name="deps", version="1", steps=[edit(id="one", operations=[` + ops + `])])`
	rec, err := NewInterpreter().LoadString("test.star", src)
	if err != nil {
		t.Fatal(err)
	}
	if errs := NewExecutor(root, Options{}).ValidateRecipe(rec); len(errs) != 0 {
		t.Fatalf("static validation without planner: %v", errs)
	}
	result, err := NewExecutor(root, opts).Execute(rec, opts)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func writeRuleFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o640); err != nil {
		t.Fatal(err)
	}
}

func checkRuleFile(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Fatalf("read %s = %q, %v, want %q", path, got, err, want)
	}
}

func TestRemoveRuleDepPreviewApply(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "BUILD.bazel")
	const before = `java_library(name="app", deps=[":both"] + select({":linux": [":old"], ":other": [":both"]}))`
	const staged = `java_library(name="app", deps=[":both"] + select({":linux": [":both"], ":other": [":both"]}))`
	const after = `java_library(name="app", deps=[":both"] + select({":linux": [], ":other": [":both"]}))`
	writeRuleFile(t, file, before)
	const ops = `replace_text(old=":old", new=":both", files=["BUILD.bazel"]),
	    remove_rule_dep(target="//:app", label=":both", branch=":linux")`
	var tracked int
	opts := Options{
		Tracker: ruleDepTracker(func(path string) error {
			if path != file {
				t.Errorf("tracked %q", path)
			}
			tracked++
			return nil
		}),
		PlanRuleDep: func(r RuleDepRequest) (RuleDepPlan, error) {
			if r.ProjectPath != dir || r.Path != "BUILD.bazel" || r.Target != "//:app" || r.Label != ":both" || r.Branch != ":linux" || r.Direct || string(r.Source) != staged {
				t.Fatalf("unexpected request: %+v", r)
			}
			at := strings.Index(staged, `":both"], ":other"`)
			return RuleDepPlan{Path: r.Path, Delete: &ByteRange{at, at + len(`":both"`)}}, nil
		},
	}
	opts.DryRun = true
	result := runRuleDep(t, dir, ops, opts)
	if !result.Success || len(result.Changes) != 1 || tracked != 0 {
		t.Fatalf("preview: %+v, tracked %d", result, tracked)
	}
	if change := result.Changes[0]; string(change.OldContent) != before || string(change.NewContent) != after {
		t.Fatalf("preview: %s -> %s", change.OldContent, change.NewContent)
	}
	checkRuleFile(t, file, before)
	opts.DryRun = false
	result = runRuleDep(t, dir, ops, opts)
	if !result.Success || len(result.Changes) != 2 || tracked != 2 || len(result.Changes[1].Hunks) != 1 {
		t.Fatalf("apply: %+v, tracked %d", result, tracked)
	}
	checkRuleFile(t, file, after)
}

const removeDirect = `remove_rule_dep(target="//pkg:app", label=":dep", direct=True)`

func TestRemoveRuleDepDirect(t *testing.T) {
	const before = "java_library(name = \"app\", deps = [\n    \":dep\",\n])\n"
	start := strings.Index(before, "    ")
	valid := RuleDepPlan{Path: "pkg/BUILD", Delete: &ByteRange{start, strings.Index(before, "]")}}
	for _, tc := range []struct {
		name string
		plan RuleDepPlan
	}{
		{"absent", RuleDepPlan{Path: valid.Path}},
		{"disabled", valid},
		{"refused", valid},
		{"stale", valid},
		{"changed during tracking", valid},
		{"track failed", valid},
		{"changed ignore", valid},
		{"changed policy", valid},
		{"read-only", valid},
		{"rollback", valid},
		{"wrong path", RuleDepPlan{Path: "BUILD", Delete: valid.Delete}},
		{"negative", RuleDepPlan{Path: valid.Path, Delete: &ByteRange{-1, 1}}},
		{"empty", RuleDepPlan{Path: valid.Path, Delete: &ByteRange{1, 1}}},
		{"overrun", RuleDepPlan{Path: valid.Path, Delete: &ByteRange{0, len(before) + 1}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "pkg", "BUILD")
			if err := os.Mkdir(filepath.Dir(file), 0o700); err != nil {
				t.Fatal(err)
			}
			writeRuleFile(t, file, before)
			if tc.name == "read-only" {
				if err := os.Chmod(file, 0444); err != nil {
					t.Fatal(err)
				}
			}
			var opts Options
			opts.PlanRuleDep = func(r RuleDepRequest) (RuleDepPlan, error) {
				if !r.Direct || r.Branch != "" || r.Path != valid.Path {
					t.Fatalf("request: %+v", r)
				}
				switch tc.name {
				case "refused":
					return RuleDepPlan{}, errors.New("ambiguous")
				case "stale":
					writeRuleFile(t, file, "newer")
				}
				return tc.plan, nil
			}
			opts.Tracker = ruleDepTracker(func(path string) error {
				switch tc.name {
				case "changed ignore":
					writeRuleFile(t, filepath.Join(dir, ".bazelignore"), "pkg\n")
					return nil
				case "changed policy":
					writeRuleFile(t, filepath.Join(dir, "REPO.bazel"), "ignore_directories([\"pkg\"])\n")
					return nil
				case "track failed":
					return errors.New("snapshot failed")
				case "changed during tracking":
					writeRuleFile(t, file, "newer")
					return nil
				case "rollback":
					return nil
				default:
					t.Fatalf("unexpected tracking: %s", path)
					return nil
				}
			})
			if tc.name == "disabled" {
				opts.PlanRuleDep = nil
			}
			ops := removeDirect
			if tc.name == "rollback" {
				ops += `, copy_file(src="missing", dst="copy")`
			}
			r := runRuleDep(t, dir, ops, opts)
			if r.Success != (tc.name == "absent") || !r.Success && r.Error == nil {
				t.Fatalf("result: %+v", r)
			}
			if tc.name == "disabled" && r.StepsRun != 0 {
				t.Fatalf("executed %d steps without a planner", r.StepsRun)
			}
			if tc.name == "rollback" && (len(r.Changes) != 1 || len(r.Changes[0].Hunks) != 1 || r.Changes[0].Hunks[0].NewCount != 0) {
				t.Fatalf("changes: %+v", r.Changes)
			}
			want := before
			if tc.name == "stale" || tc.name == "changed during tracking" {
				want = "newer"
			}
			checkRuleFile(t, file, want)
		})
	}
}

func TestRemoveRuleDepInvalidArgs(t *testing.T) {
	for _, args := range []string{
		`"//:app", ":dep"`, `"//:app", ":dep", direct=False`, `"//:app", ":dep", branch=":x", direct=True`,
		`"//../pkg:app", ":dep", direct=True`, `":app", ":dep", direct=True`, `"//pkg:app", "@x//:d", direct=True`,
		`"//:app", ":dep", branch="bad"`,
	} {
		if _, err := NewInterpreter().LoadString("test.star", `op = remove_rule_dep(`+args+`)
recipe(name="test", version="1", steps=[edit(id="one", operations=[op])])`); err == nil {
			t.Errorf("accepted %s", args)
		}
	}
}

func TestRemoveRuleDepSourceOwnership(t *testing.T) {
	for _, name := range []string{"missing", "ambiguous", "file link", "directory link", "nested", "case of package", "case of file"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			pkg := filepath.Join(dir, "pkg")
			if name == "case of package" {
				pkg = filepath.Join(dir, "Pkg")
			}
			if name == "directory link" {
				if err := os.Symlink(t.TempDir(), pkg); err != nil {
					t.Skip(err)
				}
			} else if err := os.Mkdir(pkg, 0o700); err != nil {
				t.Fatal(err)
			}
			build := filepath.Join(pkg, "BUILD")
			switch name {
			case "missing":
			case "case of file":
				writeRuleFile(t, filepath.Join(pkg, "build"), "original")
			case "file link":
				other := filepath.Join(t.TempDir(), "other")
				writeRuleFile(t, other, "original")
				if err := os.Symlink(other, build); err != nil {
					t.Skip(err)
				}
			default:
				writeRuleFile(t, build, "original")
				if name == "ambiguous" {
					writeRuleFile(t, build+".bazel", "")
				}
				if name == "nested" {
					writeRuleFile(t, filepath.Join(pkg, "MODULE.bazel"), "")
				}
			}
			opts := Options{PlanRuleDep: func(RuleDepRequest) (RuleDepPlan, error) {
				t.Fatal("unexpected planner call")
				return RuleDepPlan{}, nil
			}}
			if r := runRuleDep(t, dir, removeDirect, opts); r.Success || r.Error == nil {
				t.Fatalf("result: %+v", r)
			}
		})
	}
}

func TestRemoveRuleDepPreviewRejectsModifiedAlternateBuild(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "pkg"), 0700); err != nil {
		t.Fatal(err)
	}
	writeRuleFile(t, filepath.Join(dir, "pkg", "BUILD"), "original")
	writeRuleFile(t, filepath.Join(dir, "template"), "X")
	opts := Options{DryRun: true, PlanRuleDep: func(r RuleDepRequest) (RuleDepPlan, error) {
		t.Fatal("ambiguous file sent to planner")
		return RuleDepPlan{}, nil
	}}
	r := runRuleDep(t, dir, `copy_file(src="template",dst="pkg/BUILD.bazel"),
 replace_text(old="X", new="Y",files=["BUILD.bazel"]),`+removeDirect, opts)
	if r.Success || r.Error == nil || !strings.Contains(r.Error.Error(), "layout") {
		t.Fatalf("unexpected result: %+v", r)
	}
}

func TestRemoveRuleDepRollbackPreservesNewerSave(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "BUILD")
	writeRuleFile(t, file, `java_library(name="app",deps=[":old"])`)
	const newer = `java_library(name="app",deps=[":newer"])`
	opts := Options{PlanRuleDep: func(r RuleDepRequest) (RuleDepPlan, error) {
		at := strings.Index(string(r.Source), `":dep"`)
		if at < 0 {
			t.Fatal("planner missed earlier operation")
		}
		writeRuleFile(t, file, newer)
		return RuleDepPlan{Path: "BUILD", Delete: &ByteRange{at, at + len(`":dep"`)}}, nil
	}}
	result := runRuleDep(t, dir, `replace_text(old=":old",new=":dep",files=["BUILD"]),
 remove_rule_dep(target="//:app",label=":dep",direct=True)`, opts)
	if result.Success || result.Error == nil || !strings.Contains(result.Error.Error(), "rollback incomplete") {
		t.Fatalf("did not report conflict: %+v", result)
	}
	checkRuleFile(t, file, newer)
}

func TestRemoveRuleDepRollbackPreservesHardLinks(t *testing.T) {
	for _, when := range []string{"existing", "during tracking"} {
		t.Run(when, func(t *testing.T) {
			dir := t.TempDir()
			file, alias := filepath.Join(dir, "BUILD"), filepath.Join(dir, "alias")
			const original = `java_library(name="app",deps=[":old"])`
			writeRuleFile(t, file, original)
			link := func() {
				if err := os.Link(file, alias); err != nil {
					t.Skip(err)
				}
			}
			if when == "existing" {
				link()
			}
			tracked := 0
			opts := Options{
				Tracker: ruleDepTracker(func(string) error {
					tracked++
					if tracked == 2 && when == "during tracking" {
						link()
					}
					return nil
				}),
				PlanRuleDep: func(r RuleDepRequest) (RuleDepPlan, error) {
					at := strings.Index(string(r.Source), `":dep"`)
					return RuleDepPlan{Path: r.Path, Delete: &ByteRange{at, at + len(`":dep"`)}}, nil
				},
			}
			result := runRuleDep(t, dir, `replace_text(old=":old",new=":dep",files=["BUILD"]),
 remove_rule_dep(target="//:app",label=":dep",direct=True),
 copy_file(src="missing",dst="copy")`, opts)
			if result.Success || result.Error == nil || !strings.Contains(result.Error.Error(), "hard link") {
				t.Errorf("expected hard link refusal: %+v", result)
			}
			checkRuleFile(t, file, original)
			checkRuleFile(t, alias, original)
			if single, err := singleFileLink(file); err != nil || single {
				t.Fatalf("lost hard link during rollback: single=%t, err=%v", single, err)
			}
		})
	}
}

func TestRemoveRuleDepPreviewAlias(t *testing.T) {
	for _, dst := range []string{"pkg/build", ".BAZELIGNORE", "pkg/module.bazel", "pkg/build.bazel", "linked-policy"} {
		t.Run(dst, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "pkg"), 0o700); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, "pkg", "BUILD")
			writeRuleFile(t, file, ":dep")
			writeRuleFile(t, filepath.Join(dir, "template"), "new")
			writeRuleFile(t, filepath.Join(dir, ".bazelignore"), "original")
			if dst == "linked-policy" {
				if err := os.Link(filepath.Join(dir, ".bazelignore"), filepath.Join(dir, dst)); err != nil {
					t.Fatal(err)
				}
			}
			opts := Options{DryRun: true, PlanRuleDep: func(r RuleDepRequest) (RuleDepPlan, error) {
				t.Error("planned despite ambiguous preview alias")
				return RuleDepPlan{Path: r.Path}, nil
			}}
			result := runRuleDep(t, dir, `copy_file(src="template",dst="`+dst+`"), `+removeDirect, opts)
			if result.Success {
				t.Fatal("accepted ambiguous staged input")
			}
			checkRuleFile(t, file, ":dep")
		})
	}
}
