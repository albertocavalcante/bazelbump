// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package ast

import (
	"bytes"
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
