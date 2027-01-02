// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package starlark

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"go.starlark.net/starlark"
)

// RuleDepPlanner determines whether and where to remove one dependency.
// The host supplies a trusted planner that checks BUILD semantics and never
// writes. A refusal or ambiguous match must return an error.
type RuleDepPlanner func(RuleDepRequest) (RuleDepPlan, error)

// RuleDepRequest contains the current (possibly previewed) source. Path is
// slash-separated and relative to ProjectPath, the Bazel repository root.
type RuleDepRequest struct {
	ProjectPath, Path     string
	Target, Label, Branch string
	Direct                bool
	Source                []byte
}

// RuleDepPlan names the requested path. A nil Delete means already absent.
type RuleDepPlan struct {
	Path   string
	Delete *ByteRange
}

// ByteRange is a non-empty half-open byte interval in the supplied source.
type ByteRange struct{ Start, End int }

type removeRuleDepOp struct {
	baseOperation
	pkg, target, label, branch string
}

const missingRuleDepPlanner = "remove_rule_dep requires a configured source planner"

var labelSegment = regexp.MustCompile(`^[A-Za-z0-9_+.-]+$`)

// Require an explicit name and reject empty and dot-only components before
// any part of a recipe label is used as a filesystem path.
func localLabel(s string) (pkg string, ok bool) {
	prefix, name, ok := strings.Cut(s, ":")
	if !ok || (prefix != "" && !strings.HasPrefix(prefix, "//")) {
		return "", false
	}
	pkg = strings.TrimPrefix(prefix, "//")
	if pkg != "" {
		name = pkg + "/" + name
	}
	for part := range strings.SplitSeq(name, "/") {
		if !labelSegment.MatchString(part) || strings.Trim(part, ".") == "" {
			return "", false
		}
	}
	return pkg, true
}

func builtinRemoveRuleDep(_ *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	op := &removeRuleDepOp{baseOperation: baseOperation{Type: fn.Name()}}
	var branch, direct starlark.Value
	if err := starlark.UnpackArgs(fn.Name(), args, kwargs,
		"target", &op.target, "label", &op.label,
		"branch?", &branch, "direct?", &direct,
	); err != nil {
		return nil, err
	}
	pkg, targetOK := localLabel(op.target)
	if _, ok := localLabel(op.label); !ok || !targetOK || !strings.HasPrefix(op.target, "//") {
		return nil, errors.New("remove_rule_dep requires target //pkg:name and label :dep or //pkg:dep")
	}
	op.pkg = pkg
	op.branch, _ = starlark.AsString(branch)
	_, branchOK := localLabel(op.branch)
	directOnly := branch == nil && direct == starlark.True
	branchOnly := direct == nil && branchOK
	if !directOnly && !branchOnly {
		return nil, errors.New("remove_rule_dep requires exactly one of branch=LABEL or direct=True")
	}
	return operationValue{op: op}, nil
}

const (
	ruleDepLimit       = 4 << 20
	buildName          = "BUILD"
	buildBazelName     = "BUILD.bazel"
	ignoreName         = ".bazelignore"
	repoName           = "REPO.bazel"
	moduleName         = "MODULE.bazel"
	workspaceName      = "WORKSPACE"
	workspaceBazelName = "WORKSPACE.bazel"
)

// Check directory entries by exact spelling even on case-insensitive volumes.
// The planner also resolves repository policy from disk, so a preview cannot
// change ownership or exclusion files underneath it.
func (c *Context) ruleDepFile(root *os.Root, pkg string) (file string, info os.FileInfo, err error) {
	parent, err := os.Lstat(filepath.Clean(c.ProjectPath))
	if err != nil {
		return "", nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !parent.IsDir() || !os.SameFile(parent, opened) {
		return "", nil, errors.New("project root is a symlink or changed during planning")
	}
	dir := "."
	for part := range strings.SplitSeq(pkg, "/") {
		if part == "" {
			break
		}
		entries, readErr := fs.ReadDir(root.FS(), dir)
		if readErr != nil {
			return "", nil, readErr
		}
		if !slices.ContainsFunc(entries, func(entry fs.DirEntry) bool {
			return entry.Name() == part && entry.IsDir()
		}) {
			return "", nil, fmt.Errorf("expected package directory %q without symlinks", path.Join(dir, part))
		}
		dir = path.Join(dir, part)
		for _, base := range []string{workspaceName, workspaceBazelName, repoName, moduleName} {
			marker := path.Join(dir, base)
			if _, statErr := root.Lstat(filepath.FromSlash(marker)); !os.IsNotExist(statErr) || c.preview[filepath.Join(c.ProjectPath, marker)] != nil || c.hasPreviewAlias(marker) {
				return "", nil, fmt.Errorf("cannot rule out nested repository at %s", marker)
			}
		}
	}
	entries, err := fs.ReadDir(root.FS(), dir)
	if err != nil {
		return "", nil, err
	}
	for _, entry := range entries {
		if entry.Name() != buildName && entry.Name() != buildBazelName {
			continue
		}
		if file != "" {
			return "", nil, fmt.Errorf("ambiguous BUILD files in %s", dir)
		}
		file = path.Join(dir, entry.Name())
		info, err = entry.Info()
		if err != nil {
			return "", nil, err
		}
		if info.Mode().Perm()&0o200 == 0 {
			return "", nil, fmt.Errorf("refuse read-only BUILD file at %s", file)
		}
		if !info.Mode().IsRegular() || info.Size() > ruleDepLimit {
			return "", nil, fmt.Errorf("expected regular BUILD file up to 4 MiB at %s", file)
		}
	}
	if file == "" {
		return "", nil, fmt.Errorf("no BUILD or BUILD.bazel in %s", dir)
	}
	// Replacing the inode would strand earlier in-place edits on any
	// other links, leaving rollback unable to restore the original bytes.
	single, err := singleFileLink(filepath.Join(c.ProjectPath, file))
	if err != nil {
		return "", nil, fmt.Errorf("check hard links for %s: %w", file, err)
	}
	if !single {
		return "", nil, fmt.Errorf("cannot replace %s with multiple hard links", file)
	}
	for _, name := range []string{
		path.Join(dir, buildName), path.Join(dir, buildBazelName),
		ignoreName, repoName, workspaceName, workspaceBazelName, moduleName,
	} {
		change := c.preview[filepath.Join(c.ProjectPath, name)]
		alternate := (path.Base(name) == buildName || path.Base(name) == buildBazelName) && name != file
		if c.hasPreviewAlias(name) || change != nil && (alternate || change.Created || change.deleted || name == ignoreName || name == repoName) {
			return "", nil, fmt.Errorf("cannot plan after a repository layout or policy change to %s", name)
		}
	}
	return file, info, nil
}

// A newly staged path may not exist yet, so conservatively reject case
// variants even on case-sensitive volumes. Existing inputs can also have
// unrelated spellings through hard links.
func (c *Context) hasPreviewAlias(name string) bool {
	if len(c.preview) == 0 {
		return false
	}
	input := filepath.Join(c.ProjectPath, name)
	info, err := os.Lstat(input)
	for staged := range c.preview {
		if staged == input {
			continue
		}
		if strings.EqualFold(staged, input) {
			return true
		}
		if err == nil {
			alias, statErr := os.Lstat(staged)
			if statErr == nil && os.SameFile(info, alias) {
				return true
			}
		}
	}
	return false
}

func readRuleDepFile(root *os.Root, name string, info os.FileInfo) ([]byte, error) {
	f, err := root.Open(filepath.FromSlash(name))
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || !os.SameFile(info, st) {
		return nil, fmt.Errorf("BUILD file changed while opening %s", name)
	}
	return io.ReadAll(io.LimitReader(f, ruleDepLimit+1))
}

// Repository ownership depends on marker presence and on the contents of
// exclusion files. Do not publish a decision after those inputs change.
type ruleDepPolicy struct {
	markers      [5]bool
	ignore, repo [sha256.Size]byte
}

func policySnapshot(root *os.Root) (ruleDepPolicy, error) {
	var p ruleDepPolicy
	for i, name := range []string{ignoreName, repoName, moduleName, workspaceBazelName, workspaceName} {
		st, err := root.Lstat(name)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return p, err
		}
		if !st.Mode().IsRegular() {
			return p, fmt.Errorf("expected regular policy file %s", name)
		}
		p.markers[i] = true
		if name != ignoreName && name != repoName {
			continue
		}
		data, err := readRuleDepFile(root, name, st)
		if err != nil {
			return p, err
		}
		if len(data) > ruleDepLimit {
			return p, fmt.Errorf("policy file %s exceeds 4 MiB", name)
		}
		if name == ignoreName {
			p.ignore = sha256.Sum256(data)
		} else {
			p.repo = sha256.Sum256(data)
		}
	}
	return p, nil
}

func (e *Executor) opRemoveRuleDep(ctx *Context, op *removeRuleDepOp) ([]*FileChange, error) {
	if e.planRuleDep == nil {
		return nil, errors.New(missingRuleDepPlanner)
	}
	root, err := os.OpenRoot(ctx.ProjectPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	name, info, err := ctx.ruleDepFile(root, op.pkg)
	if err != nil {
		return nil, err
	}
	file := filepath.Join(ctx.ProjectPath, name)
	var src []byte
	if ctx.preview[file] != nil {
		src, err = ctx.readFile(file)
	} else {
		src, err = readRuleDepFile(root, name, info)
	}
	if err != nil {
		return nil, err
	}
	if len(src) > ruleDepLimit || !utf8.Valid(src) {
		return nil, fmt.Errorf("expected UTF-8 BUILD file up to 4 MiB at %s", name)
	}
	policy, err := policySnapshot(root)
	if err != nil {
		return nil, err
	}
	plan, err := e.planRuleDep(RuleDepRequest{
		ProjectPath: ctx.ProjectPath, Path: name, Target: op.target, Label: op.label,
		Branch: op.branch, Direct: op.branch == "", Source: bytes.Clone(src),
	})
	if err != nil {
		return nil, fmt.Errorf("remove_rule_dep %s: %w", op.target, err)
	}
	if plan.Path != name {
		return nil, fmt.Errorf("planner returned %q for %q", plan.Path, name)
	}
	// Check even an absence result against the source used by the planner.
	check := func() error {
		fresh, err := policySnapshot(root)
		if err != nil {
			return err
		}
		if policy != fresh {
			return errors.New("repository policy changed while planning")
		}
		current, st, err := ctx.ruleDepFile(root, op.pkg)
		if err != nil {
			return err
		}
		if current != name || !os.SameFile(info, st) || info.Mode() != st.Mode() {
			return fmt.Errorf("BUILD selection changed while planning %s", name)
		}
		now, err := readRuleDepFile(root, name, info)
		if err != nil {
			return err
		}
		if !bytes.Equal(now, src) {
			return fmt.Errorf("%s changed while planning", name)
		}
		return nil
	}
	if !ctx.DryRun {
		if err := check(); err != nil {
			return nil, err
		}
	}
	d := plan.Delete
	if d == nil {
		return nil, nil
	}
	if d.Start < 0 || d.Start >= d.End || d.End > len(src) || !utf8.Valid(src[:d.Start]) || !utf8.Valid(src[d.End:]) {
		return nil, fmt.Errorf("invalid dependency deletion in %s", name)
	}
	change := &FileChange{
		Path:        file,
		OldContent:  src,
		NewContent:  append(bytes.Clone(src[:d.Start]), src[d.End:]...),
		Description: fmt.Sprintf("Remove %s from %s", op.label, op.target),
	}
	change.PopulateHunks()
	if !ctx.DryRun {
		if err := ctx.TrackFile(file); err != nil {
			return nil, fmt.Errorf("track %s: %w", name, err)
		}
		if err := applyRuleDep(root, name, info.Mode().Perm(), change.NewContent, check); err != nil {
			return nil, err
		}
	}
	return []*FileChange{change}, nil
}

// Replace via a sibling so a failed write cannot leave a truncated BUILD.
// Recheck ownership and contents before tracking and again before rename.
// Like other recipe edits this assumes no concurrent writer at publication.
func applyRuleDep(root *os.Root, name string, mode os.FileMode, src []byte, check func() error) error {
	file := filepath.FromSlash(name)
	temp := file + ".bazelbump-" + rand.Text()
	const tempMode = 0o600
	f, err := root.OpenFile(temp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, tempMode)
	if err != nil {
		return err
	}
	defer func() { _ = root.Remove(temp) }()
	if _, err = f.Write(src); err == nil {
		err = f.Chmod(mode)
	}
	if writeErr := errors.Join(err, f.Close()); writeErr != nil {
		return writeErr
	}
	if err := check(); err != nil {
		return err
	}
	return root.Rename(temp, file)
}
