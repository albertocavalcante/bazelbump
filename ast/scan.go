// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package ast

import (
	"bytes"
	"strings"

	"github.com/albertocavalcante/starlark-syntax-go/bzl"
)

// ScanLine is a line of a BUILD or .bzl file, prepared for pattern matching.
type ScanLine struct {
	Text string // as written
	Code string // without comments, string contents and load statements
	Load bool   // part of a load statement
}

// ScanLines splits src into lines and returns the names the file binds itself:
// those it loads, and those it defines by def or assignment. For a file that
// does not parse, it returns the parse error along with the lines, and no name
// or load.
func ScanLines(path string, src []byte) (lines []ScanLine, loaded, defined map[string]bool, err error) {
	code := maskLiterals(src)
	loaded, defined = make(map[string]bool), make(map[string]bool)
	var loads [][2]int // first and last line, from 1
	f, err := bzl.Parse(path, src)
	if err == nil {
		for _, stmt := range f.Stmt {
			switch s := stmt.(type) {
			case *bzl.LoadStmt:
				for _, to := range s.To {
					loaded[to.Name] = true
				}
				start, end := s.Span()
				blank(code, start.Byte, end.Byte)
				loads = append(loads, [2]int{start.Line, end.Line})
			case *bzl.DefStmt:
				defined[s.Name] = true
			case *bzl.AssignExpr:
				if name, ok := s.LHS.(*bzl.Ident); ok {
					defined[name.Name] = true
				}
			}
		}
	}

	masked := strings.Split(string(code), "\n")
	for i, text := range strings.Split(string(src), "\n") {
		line := ScanLine{Text: strings.TrimSuffix(text, "\r"), Code: strings.TrimSuffix(masked[i], "\r")}
		for _, load := range loads {
			line.Load = line.Load || (load[0] <= i+1 && i < load[1])
		}
		lines = append(lines, line)
	}
	return lines, loaded, defined, err
}

// blank overwrites src[from:to] with spaces, keeping line breaks.
func blank(src []byte, from, to int) {
	for i := from; i < to && i < len(src); i++ {
		if src[i] != '\n' && src[i] != '\r' {
			src[i] = ' '
		}
	}
}

// maskLiterals returns a copy of src with comments and the contents of strings
// blanked.
func maskLiterals(src []byte) []byte {
	out := bytes.Clone(src)
	for i := 0; i < len(src); i++ {
		switch c := src[i]; c {
		case '#':
			end := i + 1
			for end < len(src) && src[end] != '\n' {
				end++
			}
			blank(out, i, end)
			i = end - 1
		case '"', '\'':
			quote := src[i : i+1]
			if triple := bytes.Repeat(quote, 3); bytes.HasPrefix(src[i:], triple) {
				quote = triple
			}
			end := i + len(quote)
			for end < len(src) && !bytes.HasPrefix(src[end:], quote) {
				if src[end] == '\\' {
					end++
				}
				end++
			}
			blank(out, i+len(quote), end)
			i = end + len(quote) - 1
		}
	}
	return out
}
