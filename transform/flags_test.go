// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package transform

import "testing"

func TestRemoveFlag(t *testing.T) {
	tests := []struct{ name, flag, config, in, want string }{
		{
			"only the flag", "old_flag", "",
			"# --old_flag note\nbuild --old_flag --jobs=4\nbuild --old_flag_threshold=1\n",
			"# --old_flag note\nbuild --jobs=4\nbuild --old_flag_threshold=1\n",
		},
		{
			"config name", "old_flag", "ci",
			"build --old_flag\nbuild:ci --old_flag\ntest:ci --noold_flag --x\n",
			"build --old_flag\ntest:ci --x\n",
		},
		{
			"command and config", "--old_flag", "build:ci",
			"build:ci --old_flag\ntest:ci --old_flag\n", "test:ci --old_flag\n",
		},
		{"one setting", "--d=a", "", "build --d=a --d=b\n", "build --d=b\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := string(RemoveFlag([]byte(tt.in), tt.flag, tt.config)); got != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestReplaceFlag(t *testing.T) {
	tests := []struct{ name, old, new, in, want string }{
		{
			"longer name kept", "--foo", "--bar",
			"build --foo_mode=x --foo=1 # --foo\n", "build --foo_mode=x --bar=1 # --foo\n",
		},
		{"one setting", "--d=a", "--d=c", "build --d=a --d=ab\n", "build --d=c --d=ab\n"},
		{"empty removes", "foo", "", "build --foo --x\n", "build --x\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := string(ReplaceFlag([]byte(tt.in), tt.old, tt.new)); got != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestEnsureFlag(t *testing.T) {
	tests := []struct{ name, config, in, want string }{
		{
			"comment and longer name do not count", "",
			"# tune jobs later\nbuild --local_test_jobs=2\n",
			"# tune jobs later\nbuild --local_test_jobs=2\nbuild --jobs=4\n",
		},
		{"already set", "", "build --jobs=8\n", "build --jobs=8\n"},
		{"set by common", "", "common --jobs=8\n", "common --jobs=8\n"},
		{"other config", "", "build:ci --jobs=8\n", "build:ci --jobs=8\nbuild --jobs=4\n"},
		{"config name", "ci", "build --jobs=8\r\n", "build --jobs=8\r\nbuild:ci --jobs=4\r\n"},
		{"after a dangling backslash", "", "build --x \\", "build --x \\\n\nbuild --jobs=4\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _, added := EnsureFlag([]byte(tt.in), "jobs", "4", tt.config)
			if string(got) != tt.want || added != (tt.in != tt.want) {
				t.Errorf("added = %v, got  %q\nwant %q", added, got, tt.want)
			}
		})
	}
}
