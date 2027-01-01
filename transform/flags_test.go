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
		{"two words", "--copt -O2", "", "build --copt -O2 --copt -g\n", "build --copt -g\n"},
		{"unlisted command", "x", "query", "query --x --y\nbuild --x\n", "query --y\nbuild --x\n"},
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
		{"to a negated name", "--foo", "--nobar", "build --foo --nofoo\n", "build --nobar --bar\n"},
		{"to a value", "--foo", "--bar=baz", "build --foo --foo=1 --nofoo\n", "build --bar=baz --bar=baz --nofoo\n"},
		{"to a short flag", "--foo", "-c opt", "build --foo --nofoo\n", "build -c opt --nofoo\n"},
		{"to one short flag", "foo", "-k", "build --foo=1\n", "build -k\n"},
		{"to two words", "--foo", "--copt -O2", "build --nofoo --foo\n", "build --nofoo --copt -O2\n"},
		{"switched off stays", "--foo", "--bar=baz", "build --foo=false --foo=0\n", "build --foo=false --foo=0\n"},
		{"short flag", "-c opt", "-c dbg", "build -c opt -c optimize\n", "build -c dbg -c optimize\n"},
		{"trailing equals", "--foo=", "--bar=", "build --foo=1\n", "build --bar=1\n"},
		{"every equal setting", "--d=a", "--d=c", "build --d=a --d=a\n", "build --d=c --d=c\n"},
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
		{"query is a command", "query", "build --jobs=8\n", "build --jobs=8\nquery --jobs=4\n"},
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

func TestEnsureFlagWithValueInName(t *testing.T) {
	once, _, added := EnsureFlag([]byte("build --copt=-g\n"), "copt=-O2", "", "")
	if want := "build --copt=-g\nbuild --copt=-O2\n"; !added || string(once) != want {
		t.Fatalf("added = %v, got %q", added, once)
	}
	if twice, _, added := EnsureFlag(once, "--copt=-O2", "", ""); added {
		t.Errorf("added again: %q", twice)
	}
}
