// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package starlark

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFlagOperationsTouchOnlyTheFlag(t *testing.T) {
	const before = "# tune jobs later\nbuild --old_flag --local_test_jobs=2\nbuild:ci --old_flag --foo_mode=x\n"
	base := func(kind string) baseOperation { return baseOperation{Type: kind} }
	tests := []struct {
		name, want string
		op         Operation
	}{
		{
			"remove_flag",
			"# tune jobs later\nbuild --old_flag --local_test_jobs=2\nbuild:ci --foo_mode=x\n",
			&RemoveFlagOp{baseOperation: base("remove_flag"), Flag: "old_flag", Config: "ci"},
		},
		{
			"replace_flag", before,
			&ReplaceFlagOp{baseOperation: base("replace_flag"), Old: "--foo", New: "--bar"},
		},
		{
			"ensure_flag", before + "build --jobs=4\n",
			&EnsureFlagOp{baseOperation: base("ensure_flag"), Flag: "jobs", Value: "4"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, ".bazelrc")
			if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
				t.Fatal(err)
			}
			step := &EditStep{Operations: []Operation{tt.op}}
			step.ID, step.Name = "edit", "Edit"
			recipe := &Recipe{Name: "flags", Version: "1.0.0", Steps: []Step{step}}
			if _, err := NewExecutor(dir, Options{}).Execute(recipe, Options{}); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("got:\n%q\nwant:\n%q", got, tt.want)
			}
		})
	}
}
