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

	write(".bazelrc", "import %workspace%/absent.bazelrc\n")
	if _, err := analyze(); err == nil || !strings.Contains(err.Error(), "absent.bazelrc") {
		t.Errorf("err = %v, want the missing import", err)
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
