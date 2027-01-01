// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package transform

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/albertocavalcante/bazelbump/analysis"
	"github.com/albertocavalcante/bazelbump/bazelrc"
)

// Commenting out a deprecated flag must not switch off its neighbors.
func TestApplyKeepsOtherFlags(t *testing.T) {
	const reason = "# DEPRECATED: gone\n"
	deprecated := func(name string) *analysis.FlagIssue {
		return &analysis.FlagIssue{FlagName: name, IssueType: analysis.FlagDeprecated, Suggestion: "gone"}
	}
	removed := &analysis.FlagIssue{FlagName: "dead", IssueType: analysis.FlagRemoved}
	tests := []struct {
		name, in, want string
		issues         []*analysis.FlagIssue
	}{
		{
			name:   "beside other flags",
			in:     "build --legacy --jobs=4 --color=yes # why\n",
			issues: []*analysis.FlagIssue{deprecated("legacy")},
			want:   reason + "# build --legacy\nbuild --jobs=4 --color=yes # why\n",
		},
		{
			name:   "with a removed flag",
			in:     "build --dead --legacy --jobs=4\n",
			issues: []*analysis.FlagIssue{deprecated("legacy"), removed},
			want:   reason + "# build --legacy\nbuild --jobs=4\n",
		},
		{
			name:   "two deprecated, separate value",
			in:     "build:ci --old \"a b\" --jobs=4 --nolegacy\r\n",
			issues: []*analysis.FlagIssue{deprecated("legacy"), deprecated("old")},
			want:   "# DEPRECATED: gone\r\n# build:ci --old \"a b\"\r\n# DEPRECATED: gone\r\n# build:ci --nolegacy\r\nbuild:ci --jobs=4\r\n",
		},
		{
			name:   "nothing else left",
			in:     "build --legacy # why\n",
			issues: []*analysis.FlagIssue{deprecated("legacy")},
			want:   reason + "# build --legacy # why\n",
		},
		{
			name:   "first line of a continued statement",
			in:     "build --legacy \\\n  --jobs=4\ntest --x\n",
			issues: []*analysis.FlagIssue{deprecated("legacy")},
			want:   reason + "# build --legacy\nbuild \\\n  --jobs=4\ntest --x\n",
		},
		{
			name:   "continued statement with nothing else left",
			in:     "build \\\n  --legacy\ntest --x\n",
			issues: []*analysis.FlagIssue{deprecated("legacy")},
			want:   reason + "# build \\\n#   --legacy\ntest --x\n",
		},
		{
			name:   "value ending in backslashes",
			in:     "build --legacy=a\\\\ --jobs=4\n",
			issues: []*analysis.FlagIssue{deprecated("legacy")},
			want:   reason + "# build --legacy=a\\\\ #\nbuild --jobs=4\n",
		},
		{
			name:   "backslash at the end of the file",
			in:     "build --legacy=1\\",
			issues: []*analysis.FlagIssue{deprecated("legacy")},
			want:   reason + "# build --legacy=1\\ #",
		},
		{
			name:   "unterminated quote, CRLF",
			in:     "build --legacy --a=\"x\r\ntest --y\r\n",
			issues: []*analysis.FlagIssue{deprecated("legacy")},
			want:   "# DEPRECATED: gone\r\n# build --legacy\r\nbuild --a=\"x\r\ntest --y\r\n",
		},
		{
			name:   "removal leaves other continued lines alone",
			in:     "build --dead --jobs=4 \\\n  --dead_code=1\ntest --y\n",
			issues: []*analysis.FlagIssue{removed},
			want:   "build --jobs=4 \\\n  --dead_code=1\ntest --y\n",
		},
		{
			name:   "kept value ending in backslashes",
			in:     "build --a=c\\\\ --legacy\ntest --y\n",
			issues: []*analysis.FlagIssue{deprecated("legacy")},
			want:   reason + "# build --legacy\nbuild --a=c\\\\ #\ntest --y\n",
		},
		{
			name:   "escaped space at the end, CRLF",
			in:     "build --legacy --a=x\\ \r\ntest --y\r\n",
			issues: []*analysis.FlagIssue{deprecated("legacy")},
			want:   "# DEPRECATED: gone\r\n# build --legacy\r\nbuild --a=x\\ \r\ntest --y\r\n",
		},
		{
			name:   "dangling backslash at the end of the file",
			in:     "build --legacy --jobs=4\\",
			issues: []*analysis.FlagIssue{deprecated("legacy")},
			want:   reason + "# build --legacy\nbuild --jobs=4\\",
		},
		{
			name:   "dangling backslash after a space",
			in:     "build --legacy --jobs=4 \\",
			issues: []*analysis.FlagIssue{deprecated("legacy")},
			want:   reason + "# build --legacy\nbuild --jobs=4 \\",
		},
		{
			name:   "kept value ending in an escaped space",
			in:     "build --a=x\\  --legacy\n",
			issues: []*analysis.FlagIssue{deprecated("legacy")},
			want:   reason + "# build --legacy\nbuild --a=x\\  #\n",
		},
		{
			name:   "removed flag repeated on continued lines",
			in:     "build --dead=a \\\n  --dead=b\ntest --y\n",
			issues: []*analysis.FlagIssue{removed},
			want:   "test --y\n",
		},
		{
			name:   "removal leaving a value that ends in backslashes",
			in:     "build --a=c\\\\ --dead\ntest --y\n",
			issues: []*analysis.FlagIssue{removed},
			want:   "build --a=c\\\\ #\ntest --y\n",
		},
		{
			name:   "longer name untouched",
			in:     "build --legacy_mode --jobs=4\n",
			issues: []*analysis.FlagIssue{deprecated("legacy")},
			want:   "build --legacy_mode --jobs=4\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), ".bazelrc")
			if err := os.WriteFile(path, []byte(tt.in), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, issue := range tt.issues {
				issue.File, issue.Line = path, 1
			}
			patches, err := GeneratePatches(tt.issues)
			if err != nil {
				t.Fatal(err)
			}
			if err := ApplyPatches(patches, false); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// Whatever the input, commenting out or removing a flag leaves the other words as Bazel
// read them, and no word reaches past its statement.
func FuzzCommentFlags(f *testing.F) {
	for _, seed := range []string{
		"build --legacy --jobs=4\ntest --y\n", "build --a=c\\\\ --legacy\nx", "a --legacy --a=x\\ \r\nb",
		"a --legacy \"x\r\nb", "0 --legacy 0\\\r 0", "0 \\\x00 --legacy", "\va \\\n --legacy \\\n b # c \\", "a --legacy=1\\",
	} {
		f.Add(seed)
	}
	// words returns the words of each statement that has any.
	words := func(t *testing.T, content []byte, drop string) [][]string {
		var out [][]string
		for _, st := range bazelrc.Scan(content) {
			removed := make(map[int]bool)
			for i := 1; i < len(st.Words) && drop != ""; i++ {
				name, _, hasValue := strings.Cut(st.Words[i].Value, "=")
				if name != "--"+drop && name != "--no"+drop {
					continue
				}
				removed[i] = true
				if !hasValue && name == "--"+drop && i+1 < len(st.Words) && !strings.HasPrefix(st.Words[i+1].Value, "-") {
					i++
					removed[i] = true
				}
			}
			// A statement with only its command left is commented out.
			if len(removed) > 0 && len(removed) == len(st.Words)-1 {
				continue
			}
			var values []string
			for i, w := range st.Words {
				if w.End > st.End {
					t.Fatalf("word %q ends at %d, past its statement at %d", w.Value, w.End, st.End)
				}
				if !removed[i] {
					values = append(values, w.Value)
				}
			}
			if values != nil {
				out = append(out, values)
			}
		}
		return out
	}
	f.Fuzz(func(t *testing.T, in string) {
		// Bazel joins CRLF and LF continuations in two passes; Scan in one.
		if strings.Contains(in, "\r") && strings.Contains(strings.ReplaceAll(in, "\r\n", ""), "\n") {
			t.Skip()
		}
		want := words(t, []byte(in), "legacy")
		out := commentFlags([]byte(in), []*CommentFlagTransform{{FlagName: "legacy"}})
		if got := words(t, out, ""); !reflect.DeepEqual(got, want) {
			t.Errorf("commentFlags(%q) = %q\nwords %q\nwant  %q", in, out, got, want)
		}
		out = removeFlag([]byte(in), "legacy")
		if got := words(t, out, ""); !reflect.DeepEqual(got, want) {
			t.Errorf("removeFlag(%q) = %q\nwords %q\nwant  %q", in, out, got, want)
		}
	})
}

// Removing or renaming a flag must not touch a longer name or cut a value.
func TestEditExactFlag(t *testing.T) {
	remove := &RemoveFlagTransform{FlagName: "cache"}
	replace := &ReplaceFlagTransform{OldFlag: "cache", NewFlag: "store"}
	tests := []struct {
		name, in, want string
		transform      Transform
	}{
		{
			"longer name kept", "build --cache --cache_size=1000 --nocached\n",
			"build --cache_size=1000 --nocached\n", remove,
		},
		{"quoted value", "build --cache=\"a b\" --jobs=4\n", "build --jobs=4\n", remove},
		{"separate quoted value", "build --cache \"a b\" --jobs=4\n", "build --jobs=4\n", remove},
		{"negated takes no value", "build --nocache //a\n", "build //a\n", remove},
		{"only flag, CRLF", "build --cache\r\ntest --x\r\n", "test --x\r\n", remove},
		{"only flag with comment", "build --cache # why\n", "# why\n", remove},
		{
			"continued", "build --jobs=4 \\\n  --cache=1 \\\n  --x\n",
			"build --jobs=4 \\\n  --x\n", remove,
		},
		{"comment untouched", "# build --cache\n", "# build --cache\n", remove},
		{
			"rename", "build --cache=\"x --cache\" --nocache --cache_size=1 # --cache\n",
			"build --store=\"x --cache\" --nostore --cache_size=1 # --cache\n", replace,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.transform.Apply([]byte(tt.in))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestGeneratePatchesLeavesOutsideFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.bazelrc")
	if err := os.WriteFile(path, []byte("build --dead\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	patches, err := GeneratePatches([]*analysis.FlagIssue{
		{FlagName: "dead", IssueType: analysis.FlagRemoved, File: path, Line: 1, Outside: true},
	})
	if err != nil || len(patches) != 0 {
		t.Errorf("patches = %+v, err = %v, want none", patches, err)
	}
}
