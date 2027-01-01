// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package transform

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/albertocavalcante/bazelbump/analysis"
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
