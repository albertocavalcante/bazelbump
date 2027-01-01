// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package ast

import (
	"strings"
	"testing"
)

const ccModule = "@rules_cc//cc:defs.bzl"

// untouched holds syntax and layout that a reprint would lose or change.
const untouched = `cc_library(
    name = "a",
    srcs = [
        "a.cc",
        # needed on arm
        "b.cc",  # keep
    ],
    linkstatic = not False,
    t = (1,),
    v = x if y else z[1:2],
    s = {1, 2},
    f = lambda a: a,
)

def _impl(ctx):  # why
    pass
`

func TestFormatChangesOnlyLoads(t *testing.T) {
	ensure := func(symbols ...string) func(*File) (bool, error) {
		return func(f *File) (bool, error) {
			return EnsureLoad(f, EnsureLoadOptions{Module: ccModule, Symbols: symbols})
		}
	}
	remove := func(symbols ...string) func(*File) (bool, error) {
		return func(f *File) (bool, error) {
			return RemoveLoad(f, RemoveLoadOptions{Symbols: symbols})
		}
	}
	tests := []struct {
		name, in, want string
		change         func(*File) (bool, error)
	}{
		{
			name:   "new load",
			in:     untouched,
			change: ensure("cc_library"),
			want:   "load(\"" + ccModule + "\", \"cc_library\")\n\n" + untouched,
		},
		{
			name:   "new load after header and docstring, before the comment of a rule",
			in:     "# Copyright\n\n\"\"\"Doc.\"\"\"\n\n# the lib\ncc_library(name = \"a\")",
			change: ensure("cc_library"),
			want:   "# Copyright\n\n\"\"\"Doc.\"\"\"\n\nload(\"" + ccModule + "\", \"cc_library\")\n\n# the lib\ncc_library(name = \"a\")",
		},
		{
			name:   "new load before existing load, CRLF",
			in:     "load(\"//a:b.bzl\", \"b\")\r\nb()\r\n",
			change: ensure("cc_library"),
			want:   "load(\"" + ccModule + "\", \"cc_library\")\r\nload(\"//a:b.bzl\", \"b\")\r\nb()\r\n",
		},
		{
			name:   "symbol added on one line",
			in:     "load(\"" + ccModule + "\", \"cc_test\")  # c\n" + untouched,
			change: ensure("cc_library"),
			want:   "load(\"" + ccModule + "\", \"cc_test\", \"cc_library\")  # c\n" + untouched,
		},
		{
			name:   "symbol added to a multi-line load",
			in:     "load(\n  \"" + ccModule + "\",\n  \"cc_test\"  # t\n)\n",
			change: ensure("cc_library"),
			want:   "load(\n  \"" + ccModule + "\",\n  \"cc_test\",  # t\n  \"cc_library\",\n)\n",
		},
		{
			name:   "symbol removed on one line",
			in:     "load(\"" + ccModule + "\", \"a\", x = \"b\", \"c\")\n",
			change: remove("x"),
			want:   "load(\"" + ccModule + "\", \"a\", \"c\")\n",
		},
		{
			name:   "symbol removed from a multi-line load",
			in:     "load(\n    \"" + ccModule + "\",\n    \"a\",  # why\n    \"b\",\n)\n",
			change: remove("a"),
			want:   "load(\n    \"" + ccModule + "\",\n    \"b\",\n)\n",
		},
		{
			name:   "load removed",
			in:     "# header\n\nload(\"" + ccModule + "\", \"a\")  # why\n" + untouched,
			change: remove("a"),
			want:   "# header\n\n" + untouched,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, err := ParseFileContent("BUILD", []byte(tt.in))
			if err != nil {
				t.Fatal(err)
			}
			if got := string(f.Format()); got != tt.in {
				t.Fatalf("unchanged file differs:\n%s", got)
			}
			if modified, err := tt.change(f); err != nil || !modified {
				t.Fatalf("modified = %v, err = %v", modified, err)
			}
			got := string(f.Format())
			if got != tt.want {
				t.Errorf("got:\n%q\nwant:\n%q", got, tt.want)
			}
			if _, err := ParseFileContent("BUILD", []byte(strings.ReplaceAll(got, "\r", ""))); err != nil {
				t.Errorf("result does not parse: %v", err)
			}
		})
	}
}
