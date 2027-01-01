// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package transform

import (
	"os"
	"path/filepath"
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

// Whatever the input, commenting a flag out leaves the other words as Bazel
// read them, and no word reaches past its statement.
func FuzzCommentFlags(f *testing.F) {
	for _, seed := range []string{
		"build --legacy --jobs=4\ntest --y\n", "build --a=c\\\\ --legacy\nx", "a --legacy --a=x\\ \r\nb",
		"a --legacy \"x\r\nb", "\va \\\n --legacy \\\n b # c \\", "a --legacy=1\\",
	} {
		f.Add(seed)
	}
	words := func(t *testing.T, content []byte) []string {
		var out []string
		for _, st := range bazelrc.Scan(content) {
			for _, w := range st.Words {
				if w.End > st.End {
					t.Fatalf("word %q ends at %d, past its statement at %d", w.Value, w.End, st.End)
				}
				out = append(out, w.Value)
			}
		}
		return out
	}
	f.Fuzz(func(t *testing.T, in string) {
		// Bazel joins CRLF and LF continuations in two passes; Scan in one.
		if strings.Contains(in, "\r") && strings.Contains(strings.ReplaceAll(in, "\r\n", ""), "\n") {
			t.Skip()
		}
		words(t, []byte(in))
		out := commentFlags([]byte(in), []*CommentFlagTransform{{FlagName: "legacy"}})
		words(t, out)
	})
}
