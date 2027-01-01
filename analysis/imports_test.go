// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package analysis

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/bazelbump/bazelrc"
	"github.com/albertocavalcante/bazelbump/flagdb"
)

// Flags on continued lines and in imported files are read, as Bazel reads them.
func TestAnalyzeContinuationsAndImports(t *testing.T) {
	db := testFlagDB(t)
	const flag = "--old_flag"

	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	analyze := func() (*AnalysisResult, error) {
		return New(WithProjectPath(dir), WithFromVersion("8.0.0"), WithToVersion("9.0.0"), WithFlagDB(db)).Analyze()
	}
	write(".bazelrc", "build \\\n  "+flag+" \\\n  --jobs=4\n"+
		"import %workspace%/.aspect/bazelrc/ci.bazelrc\n"+
		"try-import tools/bazel.rc\n"+
		"try-import %workspace%/absent.bazelrc\n")
	// An import cycle is read once.
	write(".aspect/bazelrc/ci.bazelrc", "build "+flag+"\nimport %workspace%/.bazelrc\n")
	write("tools/bazel.rc", "# c\n\nbuild "+flag+"\n")

	result, err := analyze()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, issue := range result.FlagIssues {
		rel, _ := filepath.Rel(dir, issue.File)
		got = append(got, fmt.Sprintf("%s:%d", filepath.ToSlash(rel), issue.Line))
	}
	want := []string{".bazelrc:2", ".aspect/bazelrc/ci.bazelrc:1", "tools/bazel.rc:3"}
	if !slices.Equal(got, want) || result.FilesScanned != 3 {
		t.Errorf("issues = %v in %d files, want %v in 3", got, result.FilesScanned, want)
	}

	// Bazel needs this one; the other results still stand.
	write(".bazelrc", "build "+flag+"\nimport %workspace%/absent.bazelrc\n")
	result, err = analyze()
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "absent.bazelrc") || len(result.FlagIssues) == 0 {
		t.Errorf("warnings = %q, issues = %v", result.Warnings, result.FlagIssues)
	}
}

// %workspace% is the closest workspace above the importing file, conditions on
// the Bazel version are followed, and an unreadable try-import is ignored.
func TestAnalyzeImportsAsBazelResolvesThem(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"MODULE.bazel": "",
		".bazelrc": "try-import-if-bazel-version <9.0.0 %workspace%/old\n" +
			"try-import-if-bazel-version ~9 %workspace%/new\n" +
			"try-import %workspace%/e2e\nImport %workspace%/nothing\n",
		"old":              "build --old_flag\n",
		"new":              "build --old_flag\n",
		"e2e/MODULE.bazel": "",
		"e2e/.bazelrc":     "import %workspace%/../preset\n",
		"preset":           "build --old_flag\n",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	result, err := New(WithProjectPath(dir), WithFromVersion("8.0.0"), WithToVersion("9.0.0"), WithFlagDB(testFlagDB(t))).Analyze()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, issue := range result.FlagIssues {
		got = append(got, filepath.Base(issue.File))
	}
	slices.Sort(got)
	if want := []string{"new", "preset"}; !slices.Equal(got, want) || len(result.Warnings) != 0 {
		t.Errorf("issues in %v, warnings %q, want issues in %v", got, result.Warnings, want)
	}
}

// A file imported from two workspaces resolves %workspace% in each, and a link
// to a device is skipped.
func TestAnalyzeSharedImport(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"MODULE.bazel":     "",
		".bazelrc":         "import %workspace%/tools/shared\n",
		"tools/shared":     "build --old_flag\nimport %workspace%/own\n",
		"e2e/MODULE.bazel": "",
		"e2e/.bazelrc":     "import %workspace%/../tools/shared\n",
		"e2e/own":          "",
		"own":              "build --old_flag\n",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(os.DevNull, filepath.Join(dir, "user.bazelrc")); err != nil {
		t.Log("no symlinks:", err)
	}

	result, err := New(WithProjectPath(dir), WithFromVersion("8.0.0"), WithToVersion("9.0.0"), WithFlagDB(testFlagDB(t))).Analyze()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, issue := range result.FlagIssues {
		got = append(got, filepath.Base(issue.File))
	}
	slices.Sort(got)
	if want := []string{"own", "shared"}; !slices.Equal(got, want) {
		t.Errorf("issues in %v, warnings %q, want issues in %v", got, result.Warnings, want)
	}
}

func TestVersionMatches(t *testing.T) {
	for condition, want := range map[string]bool{
		"<9.0.0": true, "<8.1.4": false, "<=8.1.4": true, ">8.1.4": false, ">=8.0.0": true,
		"==8.1.4": true, "!=8.1.4": false, "~8": true, "~8.1": true, "~8.1.5": false, "~8.0": false, "~7": false,
	} {
		operator := strings.TrimRight(condition, "0123456789.")
		got := versionMatches("8.1.4", &bazelrc.VersionCondition{Operator: operator, Version: condition[len(operator):]})
		if got != want {
			t.Errorf("8.1.4 %s = %v, want %v", condition, got, want)
		}
	}
}

// An imported file outside the project is reported, and marked so that it is
// not patched.
func TestAnalyzeMarksFilesOutsideProject(t *testing.T) {
	shared := filepath.Join(t.TempDir(), "shared.bazelrc")
	dir := t.TempDir()
	for name, content := range map[string]string{
		shared:                         "build --old_flag\n",
		filepath.Join(dir, ".bazelrc"): "build --old_flag\nimport " + filepath.ToSlash(shared) + "\n",
	} {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A link inside the project to a file outside it is outside too.
	if err := os.Symlink(shared, filepath.Join(dir, "linked.bazelrc")); err != nil {
		t.Log("no symlinks:", err)
	}

	result, err := New(WithProjectPath(dir), WithFromVersion("8.0.0"), WithToVersion("9.0.0"), WithFlagDB(testFlagDB(t))).Analyze()
	if err != nil {
		t.Fatal(err)
	}
	if len(result.FlagIssues) != 2 {
		t.Fatalf("issues = %+v", result.FlagIssues)
	}
	for _, issue := range result.FlagIssues {
		inside := issue.File == filepath.Join(dir, ".bazelrc")
		if issue.Outside == inside {
			t.Errorf("%s: Outside = %v", issue.File, issue.Outside)
		}
	}
}

// testFlagDB is a database in which --old_flag is removed in Bazel 9.0.0.
func testFlagDB(t *testing.T) *flagdb.DB {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"versions.json":  `["8.0.0", "9.0.0"]`,
		"8.0.0/all.json": `[{"name": "old_flag"}]`,
		"9.0.0/all.json": `[]`,
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	db, err := flagdb.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return db
}
