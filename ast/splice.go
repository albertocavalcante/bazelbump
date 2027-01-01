// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package ast

import (
	"bytes"
	"cmp"
	"slices"
	"strconv"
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
	// Move to the start of the line, unless other code shares it.
	if f.blank(f.lineStart(pos), pos) {
		pos = f.lineStart(pos)
	}
	return textEdit{pos, pos, text.String()}
}

// removeStmt removes a load statement together with the lines it occupies.
func (f *File) removeStmt(load *bzl.LoadStmt) textEdit {
	start, end := load.Span()
	from, to := start.Byte, end.Byte
	if f.blank(f.lineStart(from), from) {
		from = f.lineStart(from)
	}
	rest := bytes.TrimLeft(f.src[to:f.lineEnd(to)], " \t")
	if len(rest) > 0 && rest[0] == ';' {
		rest = bytes.TrimLeft(rest[1:], " \t")
		to = f.lineEnd(to) - len(rest)
	}
	rest = bytes.TrimSpace(rest)
	// The newline goes too, unless other code comes before on this line.
	if from == f.lineStart(from) && (len(rest) == 0 || rest[0] == '#') {
		to = min(f.lineEnd(to)+1, len(f.src))
	}
	return textEdit{from, to, ""}
}

// srcArg is the source range of one argument of a load statement, and the
// position of the comma after it, or -1.
type srcArg struct{ start, end, comma int }

// scanArgs finds the arguments written between pos and end, the text of a
// load statement. The first one is the module.
func (f *File) scanArgs(pos, end int) []srcArg {
	var args []srcArg
	open, current := false, srcArg{-1, -1, -1}
	for pos < end {
		next := pos + 1
		switch c := f.src[pos]; c {
		case ' ', '\t', '\r', '\n', '\\':
		case '#':
			next = f.lineEnd(pos)
		case '(':
			open = true
		case ',', ')':
			if current.start >= 0 {
				if c == ',' {
					current.comma = pos
				}
				args = append(args, current)
				current = srcArg{-1, -1, -1}
			}
		default:
			if c == '"' || c == '\'' {
				next = f.stringEnd(pos, end)
			}
			if open {
				if current.start < 0 {
					current.start = pos
				}
				current.end = next
			}
		}
		pos = next
	}
	return args
}

// stringEnd returns the position after the string literal whose quote is at pos.
func (f *File) stringEnd(pos, end int) int {
	quote := f.src[pos : pos+1]
	if triple := bytes.Repeat(quote, 3); bytes.HasPrefix(f.src[pos:end], triple) {
		quote = triple
	}
	for i := pos + len(quote); i < end; i++ {
		if f.src[i] == '\\' {
			i++
		} else if bytes.HasPrefix(f.src[i:end], quote) {
			return i + len(quote)
		}
	}
	return end
}

// argEdits returns the edits for symbols removed from or added to load.
func (f *File) argEdits(load *bzl.LoadStmt) []textEdit {
	before := f.loadArgs[load]
	kept := make(map[*bzl.Ident]bool, len(load.From))
	for _, from := range load.From {
		kept[from] = true
	}
	original := make(map[*bzl.Ident]bool, len(before))
	var removed []int // indexes into the scanned arguments
	last := 0         // the last argument that stays
	for i, arg := range before {
		original[arg.from] = true
		if kept[arg.from] {
			last = i + 1
		} else {
			removed = append(removed, i+1)
		}
	}
	var added []string
	for i, from := range load.From {
		if original[from] {
			continue
		}
		symbol := strconv.Quote(from.Name)
		if to := load.To[i].Name; to != from.Name {
			symbol = to + " = " + symbol
		}
		added = append(added, symbol)
	}
	if len(removed) == 0 && len(added) == 0 {
		return nil
	}

	start, end := load.Span()
	args := f.scanArgs(start.Byte, end.Byte)
	if len(args) != len(before)+1 {
		var buf strings.Builder
		formatLoad(&buf, load, "")
		return []textEdit{{start.Byte, end.Byte, buf.String()}}
	}

	deleted := make([]bool, len(f.src))
	edits := f.removeArgs(args, removed, deleted)
	if len(added) > 0 {
		edits = append(edits, f.addArgs(args[last], added, deleted)...)
	}
	return edits
}

// removeArgs deletes the arguments at the indexes in removed, each with one
// comma, and marks what it deletes. Comments on other lines are kept.
func (f *File) removeArgs(args []srcArg, removed []int, deleted []bool) []textEdit {
	mark := func(from, to int) {
		for i := from; i < to; i++ {
			deleted[i] = true
		}
	}
	space := func(i int) bool { return i < len(f.src) && (f.src[i] == ' ' || f.src[i] == '\t') }
	// gone reports whether nothing but spaces is left between from and to.
	gone := func(from, to int) bool {
		for i := from; i < to; i++ {
			if !deleted[i] && !f.blank(i, i+1) {
				return false
			}
		}
		return true
	}

	for _, i := range removed {
		arg := args[i]
		mark(arg.start, arg.end)

		// previous is the nearest comma before the argument that is left.
		previous := -1
		for j := i - 1; j >= 0 && previous < 0; j-- {
			if c := args[j].comma; c >= 0 && !deleted[c] {
				previous = c
			}
		}
		leading := previous >= f.lineStart(arg.start) && gone(f.lineStart(arg.start), previous)
		comma := arg.comma
		if leading || comma < 0 {
			comma = previous
		}
		if comma < 0 {
			continue
		}
		mark(comma, comma+1)
		if comma > arg.start {
			for j := comma + 1; space(j); j++ {
				deleted[j] = true
			}
		} else if comma >= f.lineStart(arg.start) {
			for j := arg.start - 1; j > comma && space(j); j-- {
				deleted[j] = true
			}
		}
	}

	// A line with nothing left but a comment goes away with its argument.
	for _, i := range removed {
		from, to := f.lineStart(args[i].start), f.lineEnd(args[i].end)
		code := to
		if c := bytes.IndexByte(f.src[args[i].end:to], '#'); c >= 0 {
			code = args[i].end + c
		}
		if gone(from, code) {
			mark(from, min(to+1, len(f.src)))
		}
	}

	var edits []textEdit
	for i := 0; i < len(deleted); i++ {
		if !deleted[i] {
			continue
		}
		from := i
		for i < len(deleted) && deleted[i] {
			i++
		}
		edits = append(edits, textEdit{from, i, ""})
	}
	return edits
}

// addArgs adds symbols after the argument last, following the layout there.
func (f *File) addArgs(last srcArg, added []string, deleted []bool) []textEdit {
	comma := last.comma >= 0 && !deleted[last.comma]
	after := last.end
	if last.comma >= 0 {
		after = last.comma + 1
	}
	tail := bytes.TrimSpace(f.src[after:f.lineEnd(after)])

	if len(tail) > 0 && tail[0] != '#' {
		if comma {
			return []textEdit{{after, after, " " + strings.Join(added, ", ") + ","}}
		}
		return []textEdit{{last.end, last.end, ", " + strings.Join(added, ", ")}}
	}

	// One symbol per line: append lines, leaving comments where they are.
	indent := string(f.src[f.lineStart(last.start):last.start])
	if strings.TrimSpace(indent) != "" {
		indent = "    "
	}
	var lines strings.Builder
	for _, symbol := range added {
		lines.WriteString(indent + symbol + "," + f.eol())
	}
	next := min(f.lineEnd(after)+1, len(f.src))
	edits := []textEdit{{next, next, lines.String()}}
	if !comma {
		edits = append(edits, textEdit{last.end, last.end, ","})
	}
	return edits
}
