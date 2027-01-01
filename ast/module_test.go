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
