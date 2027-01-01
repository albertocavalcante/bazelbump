// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package ast

import (
	"strings"
	"testing"
)

func TestAddBazelDep(t *testing.T) {
	const add = "bazel_dep(name = \"rules_cc\", version = \"0.1.1\")\n"
	multi := "bazel_dep(\n    name = \"rules_go\",\n    version = \"0.50.1\",\n)\n"
	tests := []struct {
		name, in, want string
	}{
		{"empty", "", add},
		{"no deps, no final newline", `module(name = "m")`, "module(name = \"m\")\n" + add},
		{"after a multi-line dep", multi + "\nregister()\n", multi + add + "\nregister()\n"},
		{"last dep without final newline", `bazel_dep(name = "a", version = "1")`, "bazel_dep(name = \"a\", version = \"1\")\n" + add},
		{"CRLF", "bazel_dep(name = \"a\", version = \"1\")\r\n", "bazel_dep(name = \"a\", version = \"1\")\r\n" + strings.TrimSuffix(add, "\n") + "\r\n"},
		{"commented dep", "# bazel_dep(name = \"rules_cc\")\n", "# bazel_dep(name = \"rules_cc\")\n" + add},
		{"present, name second", "bazel_dep(version = \"0.0.9\", name = \"rules_cc\")\n", ""},
		{"present, positional", "bazel_dep(\"rules_cc\", \"0.0.9\")\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, added, err := AddBazelDep([]byte(tt.in), "rules_cc", "0.1.1")
			if err != nil {
				t.Fatal(err)
			}
			want := tt.want
			if want == "" {
				want = tt.in
			}
			if added != (tt.want != "") || string(got) != want {
				t.Errorf("added = %v, got:\n%q\nwant:\n%q", added, got, want)
			}
		})
	}

	if _, _, err := AddBazelDep([]byte("bazel_dep("), "rules_cc", "0.1.1"); err == nil {
		t.Error("expected an error for a file that does not parse")
	}

	const dep = "bazel_dep(name = \"a\", version = \"1\")"
	for _, in := range []string{
		dep + "; x(\n)\n",
		dep + "; X = \"\"\"\n\"\"\"\n",
		dep + " \\\n\n",
	} {
		if got, _, err := AddBazelDep([]byte(in), "rules_cc", "0.1.1"); err == nil {
			t.Errorf("AddBazelDep(%q) = %q, want an error", in, got)
		}
	}
}

func TestUpdateBazelDep(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{
			"version after repo_name",
			"bazel_dep(name = \"rules_go\", repo_name = \"go\", version = \"0.50.1\")  # c\n",
			"bazel_dep(name = \"rules_go\", repo_name = \"go\", version = \"2.0\")  # c\n",
		},
		{
			"multi-line, version first",
			"bazel_dep(\n    version = '0.50.1',\n    name = \"rules_go\",\n)\n",
			"bazel_dep(\n    version = \"2.0\",\n    name = \"rules_go\",\n)\n",
		},
		{"positional", "bazel_dep(\"rules_go\", \"1\")\n", "bazel_dep(\"rules_go\", \"2.0\")\n"},
		{"no version", "bazel_dep(name = \"rules_go\")\n", "bazel_dep(name = \"rules_go\", version = \"2.0\")\n"},
		{
			"every dep of that name",
			"bazel_dep(\"rules_go\", \"1\")\nbazel_dep(name = \"rules_go\", version = \"3\")\n",
			"bazel_dep(\"rules_go\", \"2.0\")\nbazel_dep(name = \"rules_go\", version = \"2.0\")\n",
		},
		{"other dep", "bazel_dep(name = \"x\", repo_name = \"rules_go\", version = \"1\")\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, found, err := UpdateBazelDep([]byte(tt.in), "rules_go", "2.0")
			if err != nil {
				t.Fatal(err)
			}
			want := tt.want
			if want == "" {
				want = tt.in
			}
			if found != (tt.want != "") || string(got) != want {
				t.Errorf("found = %v, got:\n%q\nwant:\n%q", found, got, want)
			}
		})
	}
	if _, _, err := UpdateBazelDep([]byte("bazel_dep(name = \"rules_go\", version = V)\n"), "rules_go", "2"); err == nil {
		t.Error("expected an error for a version that is not a string")
	}
}

func TestBazelDepEmptyName(t *testing.T) {
	src := []byte("bazel_dep(name = N)\n")
	if _, _, err := UpdateBazelDep(src, "", "1"); err == nil {
		t.Error("update: expected an error")
	}
	if _, _, err := RemoveBazelDep(src, ""); err == nil {
		t.Error("remove: expected an error")
	}
}

func TestRemoveBazelDep(t *testing.T) {
	const other = "bazel_dep(name = \"x\", version = \"1\", repo_name = \"rules_go\")\n"
	const dep = "bazel_dep(name = \"rules_go\", version = \"1\")"
	tests := []struct{ name, in, want string }{
		{"multi-line", "# go\nbazel_dep(\n    name = \"rules_go\",\n)  # c\n" + other, "# go\n" + other},
		{"positional, CRLF", "bazel_dep(\"rules_go\", \"1\")\r\nx()\r\n", "x()\r\n"},
		{"twice, no final newline", dep + "\n" + other + dep, other},
		{"shared line", dep + "; x()\n", "x()\n"},
		{"after other code", "x(); " + dep + "\ny()\n", "x(); \ny()\n"},
		{"only a repo_name", other, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, found, err := RemoveBazelDep([]byte(tt.in), "rules_go")
			if err != nil {
				t.Fatal(err)
			}
			want := tt.want
			if want == "" {
				want = tt.in
			}
			if found != (tt.want != "") || string(got) != want {
				t.Errorf("found = %v, got:\n%q\nwant:\n%q", found, got, want)
			}
		})
	}
}
