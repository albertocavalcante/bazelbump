// Copyright 2027 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	recipestar "github.com/albertocavalcante/bazelbump/recipe/starlark"
)

// Only a caller-selected executable may receive a snapshot. Do not search
// the project, the user's PATH or a recipe's configuration for a planner.
func skyPlanner(binary string) (recipestar.RuleDepPlanner, error) {
	if !filepath.IsAbs(binary) {
		return nil, errors.New("--sky requires an absolute path to the full Sky binary")
	}
	resolved, err := filepath.EvalSymlinks(binary)
	if err != nil {
		return nil, fmt.Errorf("--sky: %w", err)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("--sky requires a regular executable")
	}
	return func(req recipestar.RuleDepRequest) (recipestar.RuleDepPlan, error) {
		var empty recipestar.RuleDepPlan
		root, err := filepath.Abs(req.ProjectPath)
		if err != nil {
			return empty, err
		}
		args := []string{"edit", "remove", "deps", "--workspace", root, "--target", req.Target, "--label", req.Label, "--stdin", "--output=json"}
		if req.Direct {
			args = append(args, "--direct")
		} else {
			args = append(args, "--branch", req.Branch)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, resolved, args...)
		cmd.WaitDelay = time.Second
		cmd.Stdin = bytes.NewReader(req.Source)
		var out skyOutput
		cmd.Stdout = &out
		err = cmd.Run()
		if ctx.Err() != nil {
			return empty, fmt.Errorf("Sky preview: %w", ctx.Err())
		}
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			return empty, fmt.Errorf("start Sky preview: %w", err)
		}
		if out.overflow {
			return empty, errors.New("Sky preview exceeded 64 KiB")
		}
		return decodePreview(req, out.buf.Bytes(), cmd.ProcessState.ExitCode())
	}, nil
}

type skyOutput struct {
	buf      bytes.Buffer
	overflow bool
}

func (o *skyOutput) Write(p []byte) (int, error) {
	if len(p) > 65536-o.buf.Len() {
		o.overflow = true
		return 0, errors.New("oversized Sky response")
	}
	return o.buf.Write(p)
}

type skyEdit struct {
	Start       *int    `json:"start"`
	End         *int    `json:"end"`
	Replacement *string `json:"replacement"`
}

type skyPreview struct {
	Schema    string    `json:"schema"`
	Operation string    `json:"operation"`
	Scope     string    `json:"scope"`
	Status    string    `json:"status"`
	Reason    string    `json:"reason"`
	Exit      *int      `json:"exit"`
	Path      string    `json:"path"`
	Before    string    `json:"before_sha256"`
	After     string    `json:"after_sha256"`
	Edits     []skyEdit `json:"edits"`
}

func skyDigest(src []byte) string { return fmt.Sprintf("%x", sha256.Sum256(src)) }

func decodePreview(req recipestar.RuleDepRequest, data []byte, code int) (recipestar.RuleDepPlan, error) {
	var empty recipestar.RuleDepPlan
	var r skyPreview
	if err := json.Unmarshal(data, &r); err != nil || r.Schema != "sky.edit.result.v1" || r.Operation != "remove" || r.Scope != "bazel" || r.Exit == nil || *r.Exit != code || r.Edits == nil {
		return empty, errors.New("invalid Sky preview response, check that --sky points to a compatible full bundle")
	}
	if code != 0 {
		return empty, fmt.Errorf("Sky preview failed (exit %d, reason %q)", code, r.Reason)
	}
	if r.Path != req.Path || r.Before != skyDigest(req.Source) {
		return empty, errors.New("Sky preview did not match the BUILD snapshot")
	}
	plan := recipestar.RuleDepPlan{Path: req.Path}
	if r.Status == "unchanged" && r.Reason == "already_absent" && len(r.Edits) == 0 && r.Before == r.After {
		return plan, nil
	}
	if r.Status != "change" || r.Reason != "would_change" || len(r.Edits) != 1 {
		return empty, errors.New("expected exactly one Sky removal")
	}
	d := r.Edits[0]
	if d.Start == nil || d.End == nil || d.Replacement == nil || *d.Replacement != "" || *d.Start < 0 || *d.Start >= *d.End || *d.End > len(req.Source) {
		return empty, errors.New("invalid Sky deletion range")
	}
	after := append(bytes.Clone(req.Source[:*d.Start]), req.Source[*d.End:]...)
	if skyDigest(after) != r.After {
		return empty, errors.New("Sky result digest mismatch")
	}
	plan.Delete = &recipestar.ByteRange{Start: *d.Start, End: *d.End}
	return plan, nil
}
