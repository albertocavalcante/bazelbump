// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package transform

import (
	"slices"
	"strings"

	"github.com/albertocavalcante/bazelbump/bazelrc"
)

// literalWords returns the words of a flag written as Bazel reads it, such as
// "-c opt" or "--copt -O2", or nil for a flag name.
func literalWords(flag string) []string {
	words := strings.Fields(flag)
	short := strings.HasPrefix(flag, "-") && !strings.HasPrefix(flag, "--")
	if len(words) > 1 || short {
		return words
	}
	return nil
}

// wordsAt reports whether the words at i of the statement are exactly want.
func wordsAt(words []bazelrc.Word, i int, want []string) bool {
	if len(want) == 0 || i+len(want) > len(words) {
		return false
	}
	for j, value := range want {
		if words[i+j].Value != value {
			return false
		}
	}
	return true
}

// replaceWords writes text over each run of words equal to want.
func replaceWords(content []byte, want []string, text string) []byte {
	return rewriteStatements(content, func(st bazelrc.Statement) (string, bool) {
		var out strings.Builder
		last := st.Start
		for i := 1; i < len(st.Words); i++ {
			if !wordsAt(st.Words, i, want) {
				continue
			}
			out.Write(content[last:st.Words[i].Start])
			out.WriteString(text)
			i += len(want) - 1
			last = st.Words[i].End
		}
		if last == st.Start {
			return "", false
		}
		out.Write(content[last:st.End])
		return out.String(), true
	})
}

// RemoveFlag removes --flag, --noflag and their values. A config limits it to
// the lines of that config: "ci" matches "build:ci" and "test:ci", while
// "build:ci" or "build" match only that command. Dashes before a name are
// optional, "name=value" removes only that setting, and words such as "-c opt"
// are removed where they appear exactly.
func RemoveFlag(content []byte, flag, config string) []byte {
	if literalWords(flag) == nil {
		flag = strings.TrimSuffix(strings.TrimPrefix(flag, "--"), "=")
	}
	return removeFlagWhere(content, flag, func(command string) bool {
		switch {
		case config == "":
			return true
		case strings.Contains(config, ":") || isCommand(config):
			return command == config
		}
		_, name, _ := strings.Cut(command, ":")
		return name == config
	})
}

// ReplaceFlag renames a flag on every line, keeping its value. An empty newFlag
// removes it. With "name=value", or words such as "-c opt", only that exact
// setting is replaced, by newFlag as given. A new flag with its own value
// replaces the old one and its value, and leaves "--noname" alone.
func ReplaceFlag(content []byte, oldFlag, newFlag string) []byte {
	if newFlag == "" {
		return RemoveFlag(content, oldFlag, "")
	}
	if words := literalWords(oldFlag); words != nil {
		return replaceWords(content, words, newFlag)
	}
	oldName := strings.TrimSuffix(strings.TrimPrefix(oldFlag, "--"), "=")
	newName := strings.TrimSuffix(strings.TrimPrefix(newFlag, "--"), "=")
	literal := literalWords(newFlag) != nil
	if strings.Contains(oldName, "=") {
		if !literal {
			newFlag = "--" + newName
		}
		return replaceWords(content, []string{"--" + oldName}, newFlag)
	}
	if literal {
		newName = newFlag
	}
	return replaceFlag(content, oldName, newName)
}

// EnsureFlag adds "command --flag[=value]" unless the flag is already set for
// that command. The config is a command such as "build" (the default) or
// "build:ci"; a bare config name such as "ci" means "build:ci".
func EnsureFlag(content []byte, flag, value, config string) (out []byte, command string, added bool) {
	name := strings.TrimPrefix(flag, "--")
	command = config
	switch {
	case command == "":
		command = "build"
	case !strings.Contains(command, ":") && !isCommand(command):
		command = "build:" + command
	}

	// "common" and "always" lines of the same config apply to the command too.
	_, section, hasSection := strings.Cut(command, ":")
	applies := []string{command, "common", "always"}
	if hasSection {
		applies = []string{command, "common:" + section, "always:" + section}
	}
	isSet := func(word string) bool {
		// "name=value" asks for that setting; a repeatable flag has many.
		if strings.Contains(name, "=") {
			return word == "--"+name
		}
		match, _, _ := matchFlag(word, name)
		return match
	}
	for _, st := range bazelrc.Scan(content) {
		if len(st.Words) == 0 || !slices.Contains(applies, st.Words[0].Value) {
			continue
		}
		if slices.ContainsFunc(st.Words[1:], func(w bazelrc.Word) bool { return isSet(w.Value) }) {
			return content, command, false
		}
	}

	line := command + " --" + name
	if value != "" {
		line += "=" + value
	}
	eol := "\n"
	if strings.Contains(string(content), "\r\n") {
		eol = "\r\n"
	}
	text := string(content)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += eol
	}
	// A last line ending in a backslash would take in the new one.
	if strings.HasSuffix(strings.TrimRight(text, "\r\n"), `\`) {
		text += eol
	}
	return []byte(text + line + eol), command, true
}
