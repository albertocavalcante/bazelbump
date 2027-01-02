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
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	recipestar "github.com/albertocavalcante/bazelbump/recipe/starlark"
)

const (
	skyEditCommand     = "edit"
	skyRemoveOperation = "remove"
	skyTimeout         = 30 * time.Second
	skyOutputLimit     = 64 << 10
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
	identity, err := identifySky(resolved)
	if err != nil {
		return nil, fmt.Errorf("--sky: %w", err)
	}
	return func(req recipestar.RuleDepRequest) (recipestar.RuleDepPlan, error) {
		var empty recipestar.RuleDepPlan
		root, err := filepath.Abs(req.ProjectPath)
		if err != nil {
			return empty, err
		}
		args := []string{skyEditCommand, skyRemoveOperation, "deps", "--workspace", root, "--target", req.Target, "--label", req.Label, "--stdin", "--output=json"}
		if req.Direct {
			args = append(args, "--direct")
		} else {
			args = append(args, "--branch", req.Branch)
		}
		if current, checkErr := identifySky(resolved); checkErr != nil || !os.SameFile(identity.file, current.file) || identity.digest != current.digest {
			return empty, errors.New("--sky executable changed after recipe initialization")
		}
		ctx, cancel := context.WithTimeout(context.Background(), skyTimeout)
		defer cancel()
		// #nosec G204 -- The caller explicitly trusts this exact absolute executable.
		// Rechecked above. Fixed subcommand and flags, no shell or PATH search.
		cmd := exec.CommandContext(ctx, resolved, args...)
		cmd.WaitDelay = time.Second
		cmd.Stdin = bytes.NewReader(req.Source)
		var out skyOutput
		cmd.Stdout = &out
		err = cmd.Run()
		if ctx.Err() != nil {
			return empty, fmt.Errorf("dependency preview: %w", ctx.Err())
		}
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			return empty, fmt.Errorf("start dependency preview: %w", err)
		}
		if out.overflow {
			return empty, errors.New("dependency preview exceeded 64 KiB")
		}
		return decodePreview(req, out.buf.Bytes(), cmd.ProcessState.ExitCode())
	}, nil
}

type skyIdentity struct {
	file   os.FileInfo
	digest [sha256.Size]byte
}

// Recipe steps can replace a binary or overwrite it in place. Recheck both
// identity and bytes before launch. The caller still owns the trust decision.
func identifySky(path string) (skyIdentity, error) {
	var id skyIdentity
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return id, errors.New("expected a regular executable")
	}
	if found, lookErr := exec.LookPath(path); lookErr != nil || found != path {
		return id, errors.New("not executable at the exact path")
	}
	file, err := os.Open(path)
	if err != nil {
		return id, err
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return id, errors.New("executable changed while opening")
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return id, err
	}
	copy(id.digest[:], hash.Sum(nil))
	id.file = opened
	return id, nil
}

type skyOutput struct {
	buf      bytes.Buffer
	overflow bool
}

func (o *skyOutput) Write(p []byte) (int, error) {
	if len(p) > skyOutputLimit-o.buf.Len() {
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
	if err := json.Unmarshal(data, &r); err != nil || r.Schema != "sky.edit.result.v1" || r.Operation != skyRemoveOperation || r.Scope != "bazel" || r.Exit == nil || *r.Exit != code || r.Edits == nil {
		return empty, errors.New("invalid Sky preview response, check that --sky points to a compatible full bundle")
	}
	if code != 0 {
		return empty, fmt.Errorf("dependency preview failed (exit %d, reason %q)", code, r.Reason)
	}
	if r.Path != req.Path || r.Before != skyDigest(req.Source) {
		return empty, errors.New("dependency preview did not match the BUILD snapshot")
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
		return empty, errors.New("dependency result digest mismatch")
	}
	plan.Delete = &recipestar.ByteRange{Start: *d.Start, End: *d.End}
	return plan, nil
}
