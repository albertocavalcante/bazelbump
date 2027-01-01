// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package transform

import (
	"slices"
	"strings"

	"github.com/albertocavalcante/bazelbump/bazelrc"
)

// RemoveFlag removes --flag, --noflag and their values. A config limits it to
// the lines of that config: "ci" matches "build:ci" and "test:ci", while
// "build:ci" or "build" match only that command. Dashes before flag are
// optional, and "name=value" removes only that setting.
func RemoveFlag(content []byte, flag, config string) []byte {
	return removeFlagWhere(content, strings.TrimPrefix(flag, "--"), func(command string) bool {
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
// removes it. With "name=value" only that setting is replaced, as a whole.
func ReplaceFlag(content []byte, oldFlag, newFlag string) []byte {
	oldName := strings.TrimPrefix(oldFlag, "--")
	newName := strings.TrimPrefix(newFlag, "--")
	switch {
	case newName == "":
		return RemoveFlag(content, oldName, "")
	case !strings.Contains(oldName, "="):
		return replaceFlag(content, oldName, newName)
	}
	return rewriteStatements(content, func(st bazelrc.Statement) (string, bool) {
		for i := len(st.Words) - 1; i > 0; i-- {
			if w := st.Words[i]; w.Value == "--"+oldName {
				text := string(content[st.Start:w.Start]) + "--" + newName + string(content[w.End:st.End])
				return text, true
			}
		}
		return "", false
	})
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
	for _, st := range bazelrc.Scan(content) {
		if len(st.Words) == 0 || !slices.Contains(applies, st.Words[0].Value) {
			continue
		}
		for _, w := range st.Words[1:] {
			if match, _, _ := matchFlag(w.Value, name); match {
				return content, command, false
			}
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
