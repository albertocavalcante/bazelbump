// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package transform

import (
	"strings"

	"github.com/albertocavalcante/bazelbump/bazelrc"
)

// commentFlags moves each flag named by a transform into a comment line of its
// own, above its statement, and leaves the other flags active.
func commentFlags(content []byte, transforms []*CommentFlagTransform) []byte {
	var out strings.Builder
	last := 0
	for _, st := range bazelrc.Scan(content) {
		text, ok := commentStatement(content, st, transforms)
		if !ok {
			continue
		}
		out.Write(content[last:st.Start])
		out.WriteString(text)
		last = st.End
	}
	out.Write(content[last:])
	return []byte(out.String())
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
			name, _, hasValue := strings.Cut(st.Words[i].Value, "=")
			if name != "--"+t.FlagName && name != "--no"+t.FlagName {
				continue
			}
			reason := t.Reason
			if reason == "" {
				reason = "deprecated"
			}
			comment := "# " + raw(0) + " " + raw(i)
			removed[i] = true
			// "--name value" takes the next word with it.
			if !hasValue && name == "--"+t.FlagName && i+1 < len(st.Words) && !strings.HasPrefix(st.Words[i+1].Value, "-") {
				i++
				comment += " " + raw(i)
				removed[i] = true
			}
			reasons = append(reasons, "# DEPRECATED: "+reason)
			comments = append(comments, "# DEPRECATED: "+reason, comment)
			break
		}
	}

	switch len(removed) {
	case 0:
		return "", false
	case len(st.Words) - 1:
		// Nothing stays active, so the statement is commented out as written.
		old := strings.Split(string(src[st.Start:st.End]), "\n")
		for _, line := range old {
			reasons = append(reasons, "# "+strings.TrimSuffix(line, "\r"))
		}
		return strings.Join(reasons, eol), true
	}

	// Keep each remaining word together with the space before it.
	var kept strings.Builder
	last := st.Start
	for i, w := range st.Words {
		if !removed[i] {
			kept.Write(src[last:w.End])
		}
		last = w.End
	}
	kept.Write(src[last:st.End])
	return strings.Join(append(comments, kept.String()), eol), true
}
