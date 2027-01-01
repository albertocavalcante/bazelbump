// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package transform

import (
	"bytes"
	"strings"

	"github.com/albertocavalcante/bazelbump/bazelrc"
)

// rewriteStatements replaces each statement for which rewrite returns true.
// An empty replacement drops the statement's lines.
func rewriteStatements(content []byte, rewrite func(bazelrc.Statement) (string, bool)) []byte {
	var out strings.Builder
	last := 0
	for _, st := range bazelrc.Scan(content) {
		text, ok := rewrite(st)
		if !ok {
			continue
		}
		out.Write(content[last:st.Start])
		out.WriteString(text)
		last = st.End
		if text == "" {
			if i := bytes.IndexByte(content[last:], '\n'); i >= 0 {
				last += i + 1
			} else {
				last = len(content)
			}
		}
	}
	out.Write(content[last:])
	return []byte(out.String())
}

// matchFlag reports whether word sets the flag, whether it is the negated
// "--noname" form, and whether it carries its value after "=".
func matchFlag(word, flag string) (match, negated, hasValue bool) {
	name, _, hasValue := strings.Cut(word, "=")
	negated = name == "--no"+flag
	return negated || name == "--"+flag, negated, hasValue
}

// flagWords returns the indexes of the words at i that make up the flag, or
// none if the word at i is not it. "--name value" takes two words.
func flagWords(words []bazelrc.Word, i int, flag string) []int {
	match, negated, hasValue := matchFlag(words[i].Value, flag)
	if !match {
		return nil
	}
	if !hasValue && !negated && i+1 < len(words) && !strings.HasPrefix(words[i+1].Value, "-") {
		return []int{i, i + 1}
	}
	return []int{i}
}

// withoutWords returns the statement's text without the removed words, keeping
// each remaining word together with the space before it.
func withoutWords(src []byte, st bazelrc.Statement, removed map[int]bool) string {
	var kept strings.Builder
	last := st.Start
	for i, w := range st.Words {
		if !removed[i] {
			kept.Write(src[last:w.End])
		}
		last = w.End
	}
	// A word that ended before a removed one now ends the line. There a
	// backslash would take in the next line and a space would be stripped.
	lastKept := len(st.Words) - 1
	for removed[lastKept] {
		lastKept--
	}
	if lastKept < len(st.Words)-1 && strings.ContainsRune("\\ \t\r\v\f", rune(src[st.Words[lastKept].End-1])) {
		kept.WriteString(" #")
	}
	kept.Write(src[last:st.End])
	return kept.String()
}

// removeFlag removes the flag and its value from every statement.
func removeFlag(content []byte, flag string) []byte {
	return removeFlagWhere(content, flag, func(string) bool { return true })
}

// removeFlagWhere removes the flag from the statements whose command, such as
// "build" or "build:ci", is accepted.
func removeFlagWhere(content []byte, flag string, accept func(command string) bool) []byte {
	return rewriteStatements(content, func(st bazelrc.Statement) (string, bool) {
		if len(st.Words) == 0 || !accept(st.Words[0].Value) {
			return "", false
		}
		removed := make(map[int]bool)
		literal := literalWords(flag)
		for i := 1; i < len(st.Words); i++ {
			if literal != nil {
				if wordsAt(st.Words, i, literal) {
					for range literal {
						removed[i] = true
						i++
					}
					i--
				}
				continue
			}
			if name, value, ok := strings.Cut(flag, "="); ok {
				// A flag given with a value names only that setting.
				if st.Words[i].Value == "--"+name+"="+value {
					removed[i] = true
				}
				continue
			}
			for _, j := range flagWords(st.Words, i, flag) {
				removed[j] = true
				i = j
			}
		}
		switch len(removed) {
		case 0:
			return "", false
		case len(st.Words) - 1:
			// Only the command is left; a comment is still worth keeping.
			return closed(st.Comment), true
		}
		return withoutWords(content, st, removed), true
	})
}

// switchedOff reports whether the word sets a boolean flag to false.
func switchedOff(word string) bool {
	_, value, _ := strings.Cut(word, "=")
	switch strings.ToLower(value) {
	case "false", "0", "no", "f", "n":
		return true
	}
	return false
}

// replaceFlag renames the flag, keeping its value and the way it is written.
func replaceFlag(content []byte, oldName, newName string) []byte {
	return rewriteStatements(content, func(st bazelrc.Statement) (string, bool) {
		var text strings.Builder
		last := st.Start
		for _, w := range st.Words[min(1, len(st.Words)):] {
			match, negated, _ := matchFlag(w.Value, oldName)
			// A new flag with a value or written as words replaces the whole
			// word, so it cannot stand for a flag that is switched off.
			whole := strings.Contains(newName, "=") || literalWords(newName) != nil
			if !match || (whole && (negated || switchedOff(w.Value))) {
				continue
			}
			prefix, replacement := "--", "--"+newName
			if literalWords(newName) != nil {
				replacement = newName
			}
			if negated {
				prefix, replacement = "--no", "--no"+newName
				// The opposite of "--noother" is "--other".
				if positive, ok := strings.CutPrefix(newName, "no"); ok {
					replacement = "--" + positive
				}
			}
			raw := string(content[w.Start:w.End])
			text.Write(content[last:w.Start])
			if whole {
				text.WriteString(replacement)
			} else {
				text.WriteString(strings.Replace(raw, prefix+oldName, replacement, 1))
			}
			last = w.End
		}
		if last == st.Start {
			return "", false
		}
		text.Write(content[last:st.End])
		return text.String(), true
	})
}

// commentFlags moves each flag named by a transform into a comment line of its
// own, above its statement, and leaves the other flags active.
func commentFlags(content []byte, transforms []*CommentFlagTransform) []byte {
	return rewriteStatements(content, func(st bazelrc.Statement) (string, bool) {
		return commentStatement(content, st, transforms)
	})
}

// commentStatement returns the text replacing the statement, or false if none
// of its flags is to be commented out.
func commentStatement(src []byte, st bazelrc.Statement, transforms []*CommentFlagTransform) (string, bool) {
	raw := func(i int) string { return string(src[st.Words[i].Start:st.Words[i].End]) }
	eol := "\n"
	if strings.HasPrefix(string(src[st.End:]), "\r") {
		eol = "\r\n"
	}

	var reasons, comments []string
	removed := make(map[int]bool)
	for i := 1; i < len(st.Words); i++ {
		for _, t := range transforms {
			words := flagWords(st.Words, i, t.FlagName)
			if words == nil {
				continue
			}
			// The reason may hold Bazel's own text; keep it on one line.
			reason := strings.Join(strings.Fields(t.Reason), " ")
			if reason == "" {
				reason = "deprecated"
			}
			comment := "# " + raw(0)
			for _, j := range words {
				comment += " " + raw(j)
				removed[j] = true
				i = j
			}
			reasons = append(reasons, closed("# DEPRECATED: "+reason))
			comments = append(comments, closed("# DEPRECATED: "+reason), closed(comment))
			break
		}
	}

	switch len(removed) {
	case 0:
		return "", false
	case len(st.Words) - 1:
		// Nothing stays active, so the statement is commented out as written.
		old := strings.Split(string(src[st.Start:st.End]), "\n")
		for i, line := range old {
			line = "# " + strings.TrimSuffix(line, "\r")
			if i == len(old)-1 {
				line = closed(line)
			}
			reasons = append(reasons, line)
		}
		return strings.Join(reasons, eol), true
	}

	return strings.Join(append(comments, withoutWords(src, st, removed)), eol), true
}

// closed keeps a comment line from continuing onto the next one: Bazel joins
// lines ending in a backslash before it looks for comments.
func closed(line string) string {
	// A trailing "\r" does not help: "\\\r\n" continues a line too.
	if strings.HasSuffix(strings.TrimSuffix(line, "\r"), "\\") {
		return line + " #"
	}
	return line
}
