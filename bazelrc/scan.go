// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package bazelrc

import "bytes"

// Word is one word of a statement, with its place in the source.
type Word struct {
	Value      string // without quotes and escapes, as Bazel reads it
	Start, End int    // source range, quotes included
	Line       int    // 1-indexed line the word starts on
}

// Statement is one line of a .bazelrc file as Bazel reads it: lines ending in a
// backslash are joined to the next one.
type Statement struct {
	Words      []Word // empty for a blank or comment line
	Start, End int    // source range, without the final line ending
	FirstLine  int    // 1-indexed
	LastLine   int
	Comment    string // from "#" to the end, empty if none
}

// Scan splits a .bazelrc file into statements the way Bazel does (rc_file.cc
// and blaze_util::Tokenize), keeping the source positions. Bazel joins all
// "\\\r\n" lines before all "\\\n" lines; Scan joins both in one pass, which
// differs only for files mixing the two line endings.
func Scan(src []byte) []Statement {
	s := scanner{src: src, line: 1}
	var statements []Statement
	for s.pos < len(s.src) {
		statements = append(statements, s.statement())
	}
	return statements
}

type scanner struct {
	src  []byte
	pos  int
	line int
}

// skipContinuations moves past any backslash that ends a line.
func (s *scanner) skipContinuations() {
	for {
		rest := s.src[s.pos:]
		switch {
		case bytes.HasPrefix(rest, []byte("\\\n")):
			s.pos += 2
		case bytes.HasPrefix(rest, []byte("\\\r\n")):
			s.pos += 3
		default:
			return
		}
		s.line++
	}
}

// peek returns the next byte of the statement, or false at its end. Bazel
// strips a line before reading it, so trailing whitespace is never returned.
func (s *scanner) peek() (byte, bool) {
	s.skipContinuations()
	if s.pos >= len(s.src) || s.src[s.pos] == '\n' {
		return 0, false
	}
	if isBlank(s.src[s.pos]) {
		ahead := *s
		for ahead.pos < len(ahead.src) && isBlank(ahead.src[ahead.pos]) {
			ahead.pos++
			ahead.skipContinuations()
		}
		if ahead.pos >= len(ahead.src) || ahead.src[ahead.pos] == '\n' {
			*s = ahead
			return 0, false
		}
	}
	return s.src[s.pos], true
}

// isBlank reports whether c is stripped from the ends of a line. A NUL byte
// separates words but is not stripped.
func isBlank(c byte) bool {
	return c != 0 && isSpace(c) || c == '\v' || c == '\f'
}

// isSpace reports whether c separates words.
func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == 0
}

func (s *scanner) statement() Statement {
	st := Statement{Start: s.pos, FirstLine: s.line}
	for {
		c, ok := s.peek()
		if !ok {
			break
		}
		switch {
		// Leading whitespace is stripped from a line, like trailing.
		case isSpace(c) || (len(st.Words) == 0 && isBlank(c)):
			s.pos++
		case c == '#':
			var comment []byte
			for ok {
				comment = append(comment, c)
				s.pos++
				c, ok = s.peek()
			}
			st.Comment = string(bytes.TrimRight(comment, " \t\r"))
		default:
			if w := s.word(); w.Value != "" {
				st.Words = append(st.Words, w)
			}
		}
	}
	st.LastLine = s.line
	st.End = s.pos
	if st.End > st.Start && s.src[st.End-1] == '\r' {
		st.End--
	}
	if s.pos < len(s.src) {
		s.pos++ // the newline
		s.line++
	}
	return st
}

func (s *scanner) word() Word {
	w := Word{Start: s.pos, Line: s.line}
	var value []byte
	var quote byte
	for {
		c, ok := s.peek()
		if !ok || (quote == 0 && (isSpace(c) || c == '#')) {
			break
		}
		s.pos++
		// peek may skip past whitespace that is no part of the word, so the
		// end moves only over bytes the word takes.
		w.End = s.pos
		switch {
		case c == '\\':
			if next, ok := s.peek(); ok {
				value = append(value, next)
				s.pos++
				w.End = s.pos
			}
		case quote != 0 && c == quote:
			quote = 0
		case quote == 0 && (c == '"' || c == '\''):
			quote = c
		default:
			value = append(value, c)
		}
	}
	w.Value = string(value)
	return w
}
