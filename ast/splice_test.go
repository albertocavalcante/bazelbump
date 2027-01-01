// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package ast

import (
	"testing"

	"go.starlark.net/syntax"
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
		{
			name:   "comma on the next line, removed",
			in:     "load(\"m\",\n    \"a\"\n    , \"b\")\n",
			change: remove("a"),
			want:   "load(\"m\",\n    \"b\")\n",
		},
		{
			name:   "comma on the next line, added",
			in:     "load(\"" + ccModule + "\",\n  \"a\"\n  ,)\n",
			change: ensure("z"),
			want:   "load(\"" + ccModule + "\",\n  \"a\"\n  , \"z\",)\n",
		},
		{
			name:   "last symbol removed keeps the neighbour comment",
			in:     "load(\"m\",\n    \"a\",  # why a\n    \"b\")\n",
			change: remove("b"),
			want:   "load(\"m\",\n    \"a\"  # why a\n    )\n",
		},
		{
			name:   "leading commas",
			in:     "load(\"m\"\n    , \"a\"  # A\n    , \"b\"  # B\n    , \"c\"\n)\n",
			change: remove("b"),
			want:   "load(\"m\"\n    , \"a\"  # A\n    , \"c\"\n)\n",
		},
		{
			name:   "two symbols removed",
			in:     "load(\"m\", \"c\",\n    \"a\",\n    \"b\")\n",
			change: remove("a", "b"),
			want:   "load(\"m\", \"c\"\n    )\n",
		},
		{
			name: "last symbol removed, then one added",
			in:   "load(\"" + ccModule + "\",\n    \"a\",\n    \"b\"\n)\n",
			change: func(f *File) (bool, error) {
				if _, err := remove("b")(f); err != nil {
					return false, err
				}
				return ensure("z")(f)
			},
			want: "load(\"" + ccModule + "\",\n    \"a\",\n    \"z\",\n)\n",
		},
		{
			name:   "raw string symbol removed",
			in:     "load(\"m\", r\"a\", \"b\")\n",
			change: remove("a"),
			want:   "load(\"m\", \"b\")\n",
		},
		{
			name:   "symbol added after a raw string",
			in:     "load(\"" + ccModule + "\", r\"a\")\n",
			change: ensure("z"),
			want:   "load(\"" + ccModule + "\", r\"a\", \"z\")\n",
		},
		{
			name:   "load followed by a semicolon removed",
			in:     "load(\"m\", \"a\"); x = 1\n",
			change: remove("a"),
			want:   "x = 1\n",
		},
		{
			name:   "load ending a shared line removed",
			in:     "x = 1; load(\"m\", \"a\")\ndef f():\n    pass\n",
			change: remove("a"),
			want:   "x = 1; \ndef f():\n    pass\n",
		},
		{
			name:   "statement sharing a line with the docstring",
			in:     "\"\"\"Doc\nmore\n\"\"\"; cc_library()\n",
			change: ensure("cc_library"),
			want:   "\"\"\"Doc\nmore\n\"\"\"; load(\"" + ccModule + "\", \"cc_library\")\n\ncc_library()\n",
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
			if _, err := syntax.Parse("BUILD", got, 0); err != nil {
				t.Errorf("result does not parse: %v", err)
			}
		})
	}
}
