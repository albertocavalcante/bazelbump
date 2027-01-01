// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package ast

import (
	"bytes"
	"cmp"
	"slices"
	"strings"

	"github.com/albertocavalcante/starlark-syntax-go/bzl"
)

// loadArg is one symbol of a load statement.
type loadArg struct{ from, to *bzl.Ident }

// textEdit replaces src[start:end] with text.
type textEdit struct {
	start, end int
	text       string
}

// remember records the parsed state that splice compares against.
func (f *File) remember(src []byte) {
	f.src = src
	f.stmts = slices.Clone(f.Stmt)
	f.loadArgs = make(map[*bzl.LoadStmt][]loadArg)
	for _, stmt := range f.Stmt {
		if load, ok := stmt.(*bzl.LoadStmt); ok {
			for i := range load.From {
				f.loadArgs[load] = append(f.loadArgs[load], loadArg{load.From[i], load.To[i]})
			}
		}
	}
}

// splice applies the differences between the parsed and the current statements
// to the source text.
func (f *File) splice() []byte {
	var edits []textEdit

	present := make(map[bzl.Expr]bool, len(f.Stmt))
	for _, stmt := range f.Stmt {
		present[stmt] = true
	}
	original := make(map[bzl.Expr]bool, len(f.stmts))
	for _, stmt := range f.stmts {
		original[stmt] = true
		load, ok := stmt.(*bzl.LoadStmt)
		if !ok {
			continue
		}
		if present[stmt] {
			edits = append(edits, f.argEdits(load)...)
		} else {
			edits = append(edits, f.removeStmt(load))
		}
	}

	// New loads go before the next statement that was already there.
	var added []*bzl.LoadStmt
	for _, stmt := range f.Stmt {
		if !original[stmt] {
			if load, ok := stmt.(*bzl.LoadStmt); ok {
				added = append(added, load)
			}
			continue
		}
		if len(added) > 0 {
			edits = append(edits, f.insertLoads(added, stmt))
			added = nil
		}
	}
	if len(added) > 0 {
		edits = append(edits, f.insertLoads(added, nil))
	}

	// An insertion goes before a removal that starts at the same place.
	slices.SortStableFunc(edits, func(a, b textEdit) int {
		return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(a.end, b.end))
	})

	var out bytes.Buffer
	last := 0
	for _, e := range edits {
		out.Write(f.src[last:e.start])
		out.WriteString(e.text)
		last = e.end
	}
	out.Write(f.src[last:])
	return out.Bytes()
}

// eol returns the line ending the file uses.
func (f *File) eol() string {
	if bytes.Contains(f.src, []byte("\r\n")) {
		return "\r\n"
	}
	return "\n"
}

func (f *File) lineStart(pos int) int {
	return bytes.LastIndexByte(f.src[:pos], '\n') + 1
}

// lineEnd returns the position of the newline ending the line of pos, or the
// length of the file.
func (f *File) lineEnd(pos int) int {
	if i := bytes.IndexByte(f.src[pos:], '\n'); i >= 0 {
		return pos + i
	}
	return len(f.src)
}

func (f *File) blank(start, end int) bool {
	return len(bytes.TrimSpace(f.src[start:end])) == 0
}

// insertLoads writes loads before next, or at the end of the file if next is nil.
func (f *File) insertLoads(loads []*bzl.LoadStmt, next bzl.Expr) textEdit {
	eol := f.eol()
	slices.SortStableFunc(loads, compareLoadOrder)
	var text strings.Builder
	for _, load := range loads {
		var buf strings.Builder
		formatLoad(&buf, load, "")
		text.WriteString(strings.ReplaceAll(buf.String(), "\n", eol))
		text.WriteString(eol)
	}

	if next == nil {
		prefix := ""
		if len(f.src) > 0 && f.src[len(f.src)-1] != '\n' {
			prefix = eol
		}
		return textEdit{len(f.src), len(f.src), prefix + text.String()}
	}

	start, _ := next.Span()
	pos := start.Byte
	if before := next.Comment().Before; len(before) > 0 {
		pos = before[0].Start.Byte
	}
	if _, ok := next.(*bzl.LoadStmt); !ok {
		text.WriteString(eol)
	}
	pos = f.lineStart(pos)
	return textEdit{pos, pos, text.String()}
}

// removeStmt removes a load statement together with the lines it occupies.
func (f *File) removeStmt(load *bzl.LoadStmt) textEdit {
	start, end := load.Span()
	from, to := start.Byte, end.Byte
	if f.blank(f.lineStart(from), from) {
		from = f.lineStart(from)
	}
	rest := bytes.TrimSpace(f.src[to:f.lineEnd(to)])
	if len(rest) == 0 || rest[0] == '#' {
		to = min(f.lineEnd(to)+1, len(f.src))
	}
	return textEdit{from, to, ""}
}

// argSpan returns the source range of one load argument, quotes included.
func (f *File) argSpan(arg loadArg) (start, end int) {
	isQuote := func(c byte) bool { return c == '"' || c == '\'' }
	start = arg.from.NamePos.Byte
	end = start + len(arg.from.Name)
	for end < len(f.src) && isQuote(f.src[end]) {
		end++
	}
	if arg.to.NamePos.Byte != arg.from.NamePos.Byte {
		return arg.to.NamePos.Byte, end // a renamed symbol
	}
	for start > 0 && isQuote(f.src[start-1]) {
		start--
	}
	return start, end
}

// argEdits returns the edits for symbols removed from or added to load.
func (f *File) argEdits(load *bzl.LoadStmt) []textEdit {
	var edits []textEdit

	kept := make(map[*bzl.Ident]bool, len(load.From))
	for _, from := range load.From {
		kept[from] = true
	}

	before := f.loadArgs[load]
	previousEnd := load.Module.End.Byte
	original := make(map[*bzl.Ident]bool, len(before))
	for _, arg := range before {
		original[arg.from] = true
		start, end := f.argSpan(arg)
		if !kept[arg.from] {
			after := end
			if rest := bytes.TrimLeft(f.src[end:], " \t"); len(rest) > 0 && rest[0] == ',' {
				after = len(f.src) - len(rest) + 1
			}
			tail := bytes.TrimSpace(f.src[after:f.lineEnd(after)])
			if f.blank(f.lineStart(start), start) && (len(tail) == 0 || tail[0] == '#') {
				// The symbol has its own line.
				edits = append(edits, textEdit{f.lineStart(start), min(f.lineEnd(after)+1, len(f.src)), ""})
			} else {
				edits = append(edits, textEdit{previousEnd, end, ""})
			}
		}
		previousEnd = end
	}

	var added []string
	for i, from := range load.From {
		if original[from] {
			continue
		}
		symbol := `"` + from.Name + `"`
		if to := load.To[i].Name; to != from.Name {
			symbol = to + " = " + symbol
		}
		added = append(added, symbol)
	}
	if len(added) == 0 {
		return edits
	}

	// Add after the last symbol, following the layout of the statement.
	lastStart, lastEnd := load.Module.Start.Byte, load.Module.End.Byte
	if len(before) > 0 {
		lastStart, lastEnd = f.argSpan(before[len(before)-1])
	}
	rest := bytes.TrimLeft(f.src[lastEnd:], " \t")
	comma := len(rest) > 0 && rest[0] == ','
	afterComma := lastEnd
	if comma {
		afterComma = len(f.src) - len(rest) + 1
	}
	tail := bytes.TrimSpace(f.src[afterComma:f.lineEnd(afterComma)])

	if len(tail) == 0 || tail[0] == '#' {
		// One symbol per line: append lines, leaving comments where they are.
		indent := string(f.src[f.lineStart(lastStart):lastStart])
		if strings.TrimSpace(indent) != "" {
			indent = "    "
		}
		var lines strings.Builder
		for _, symbol := range added {
			lines.WriteString(indent + symbol + "," + f.eol())
		}
		if !comma {
			edits = append(edits, textEdit{lastEnd, lastEnd, ","})
		}
		next := min(f.lineEnd(afterComma)+1, len(f.src))
		return append(edits, textEdit{next, next, lines.String()})
	}

	if comma {
		return append(edits, textEdit{afterComma, afterComma, " " + strings.Join(added, ", ") + ","})
	}
	return append(edits, textEdit{lastEnd, lastEnd, ", " + strings.Join(added, ", ")})
}
