// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package ast

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/albertocavalcante/starlark-syntax-go/bzl"
)

// bazelDep is one top-level bazel_dep call.
type bazelDep struct {
	call *bzl.CallExpr
	name string
}

// bazelDeps parses a MODULE.bazel file and returns its bazel_dep calls.
func bazelDeps(src []byte) ([]bazelDep, error) {
	f, err := bzl.ParseModule("MODULE.bazel", src)
	if err != nil {
		return nil, fmt.Errorf("parse MODULE.bazel: %w", err)
	}
	var deps []bazelDep
	for _, stmt := range f.Stmt {
		call, ok := stmt.(*bzl.CallExpr)
		if !ok {
			continue
		}
		if fn, ok := call.X.(*bzl.Ident); !ok || fn.Name != "bazel_dep" {
			continue
		}
		dep := bazelDep{call: call}
		if name := stringArg(call, "name", 0); name != nil {
			dep.name = name.Value
		}
		deps = append(deps, dep)
	}
	return deps, nil
}

// stringArg returns the string passed as the named or positional parameter.
func stringArg(call *bzl.CallExpr, name string, position int) *bzl.StringExpr {
	for i, arg := range call.List {
		if assign, ok := arg.(*bzl.AssignExpr); ok {
			if lhs, ok := assign.LHS.(*bzl.Ident); ok && lhs.Name == name {
				value, _ := assign.RHS.(*bzl.StringExpr)
				return value
			}
		} else if i == position {
			value, _ := arg.(*bzl.StringExpr)
			return value
		}
	}
	return nil
}

// AddBazelDep adds a bazel_dep to a MODULE.bazel file, after the last one or at
// the end. It reports false, with src unchanged, if the module is already there.
func AddBazelDep(src []byte, name, version string) (out []byte, added bool, err error) {
	deps, err := bazelDeps(src)
	if err != nil {
		return nil, false, err
	}
	if slices.ContainsFunc(deps, func(d bazelDep) bool { return d.name == name }) {
		return src, false, nil
	}

	eol := "\n"
	if bytes.Contains(src, []byte("\r\n")) {
		eol = "\r\n"
	}
	pos := len(src)
	if len(deps) > 0 {
		_, end := deps[len(deps)-1].call.Span()
		if i := bytes.IndexByte(src[end.Byte:], '\n'); i >= 0 {
			pos = end.Byte + i + 1
		}
	}

	line := fmt.Sprintf("bazel_dep(name = %s, version = %s)%s", strconv.Quote(name), strconv.Quote(version), eol)
	if pos > 0 && src[pos-1] != '\n' {
		line = eol + line
	}
	out = slices.Concat(src[:pos], []byte(line), src[pos:])

	// Code sharing a line with the last call can put the new line inside
	// another expression, so check that it is a call of its own.
	after, err := bazelDeps(out)
	if err != nil || len(after) != len(deps)+1 {
		return nil, false, fmt.Errorf("cannot add bazel_dep %q: put each bazel_dep on its own lines", name)
	}
	return out, true, nil
}

// UpdateBazelDep sets the version of every bazel_dep with the given name. It
// reports false if there is no such dep.
func UpdateBazelDep(src []byte, name, version string) (out []byte, found bool, err error) {
	deps, err := depsNamed(src, name)
	if err != nil {
		return nil, false, err
	}
	out = src
	quoted := strconv.Quote(version)
	// Backwards, so that earlier positions stay valid.
	for _, dep := range slices.Backward(deps.named) {
		old := stringArg(dep.call, "version", 1)
		switch {
		case old != nil && old.Value == version:
			continue
		case old != nil:
			start, end := old.Span()
			out = slices.Concat(out[:start.Byte], []byte(quoted), out[end.Byte:])
		case hasArg(dep.call, "version", 1):
			return nil, true, fmt.Errorf("cannot update bazel_dep %q: its version is not a string", name)
		default:
			// Add one after the name, which is the first argument or a keyword.
			_, end := stringArg(dep.call, "name", 0).Span()
			out = slices.Concat(out[:end.Byte], []byte(", version = "+quoted), out[end.Byte:])
		}
	}
	return out, len(deps.named) > 0, nil
}

type namedDeps struct {
	all   int
	named []bazelDep
}

// depsNamed returns the bazel_dep calls with the given name, which must not be
// empty: a name that cannot be read is empty too.
func depsNamed(src []byte, name string) (namedDeps, error) {
	if name == "" {
		return namedDeps{}, errors.New("bazel_dep name is empty")
	}
	deps, err := bazelDeps(src)
	found := namedDeps{all: len(deps)}
	for _, dep := range deps {
		if dep.name == name {
			found.named = append(found.named, dep)
		}
	}
	return found, err
}

// hasArg reports whether the call passes the parameter in any form.
func hasArg(call *bzl.CallExpr, name string, position int) bool {
	for i, arg := range call.List {
		if assign, ok := arg.(*bzl.AssignExpr); ok {
			if lhs, ok := assign.LHS.(*bzl.Ident); ok && lhs.Name == name {
				return true
			}
		} else if i == position {
			return true
		}
	}
	return false
}

// RemoveBazelDep removes every bazel_dep with the given name, with the lines
// it occupies. Comments above it stay. It reports false if there is none.
func RemoveBazelDep(src []byte, name string) (out []byte, found bool, err error) {
	deps, err := depsNamed(src, name)
	if err != nil {
		return nil, false, err
	}
	if len(deps.named) == 0 {
		return src, false, nil
	}
	out = src
	// Backwards, so that earlier positions stay valid.
	for _, dep := range slices.Backward(deps.named) {
		start, end := dep.call.Span()
		from, to := callLines(out, start.Byte, end.Byte)
		out = slices.Concat(out[:from], out[to:])
	}

	// Code sharing a line with the call can be left broken, so check.
	after, err := bazelDeps(out)
	if err != nil || len(after) != deps.all-len(deps.named) {
		return nil, false, fmt.Errorf("cannot remove bazel_dep %q: put each bazel_dep on its own lines", name)
	}
	return out, true, nil
}

// callLines widens the range of a top-level call to the whole lines it has to
// itself, or to the ";" that ends it.
func callLines(src []byte, from, to int) (start, end int) {
	lineStart := bytes.LastIndexByte(src[:from], '\n') + 1
	lineEnd := len(src)
	if i := bytes.IndexByte(src[to:], '\n'); i >= 0 {
		lineEnd = to + i + 1
	}
	rest := bytes.TrimLeft(src[to:lineEnd], " \t")
	if len(rest) > 0 && rest[0] == ';' {
		rest = bytes.TrimLeft(rest[1:], " \t")
		to = lineEnd - len(rest)
	}
	if len(bytes.TrimSpace(src[lineStart:from])) == 0 {
		if tail := bytes.TrimSpace(rest); len(tail) == 0 || tail[0] == '#' {
			return lineStart, lineEnd
		}
	}
	return from, to
}
