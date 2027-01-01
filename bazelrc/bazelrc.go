// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

// Package bazelrc provides parsing for .bazelrc configuration files.
//
// The .bazelrc format is documented at https://bazel.build/run/bazelrc
//
// Example usage:
//
//	file, err := bazelrc.ParseFile(".bazelrc")
//	if err != nil {
//	    log.Fatal(err)
//	}
//
//	// Get all flags for the "build" command
//	flags := file.FlagsFor("build", "")
//
//	// Get flags for a specific config
//	flags := file.FlagsFor("build", "opt")
package bazelrc

import (
	"fmt"
	"io"
	"os"
	"strings"
)

// File represents a parsed .bazelrc file.
type File struct {
	Path    string
	Lines   []Line
	Imports []Import
}

// Line is a line of a .bazelrc file as Bazel reads it: lines ending in a
// backslash are joined to the next one.
type Line struct {
	Number    int      // 1-indexed line it starts on
	Raw       string   // Original source, continuation lines included
	Command   string   // Command (build, test, startup, common, always)
	Config    string   // Config name (empty for default)
	Flags     []string // Flag values
	FlagLines []int    // 1-indexed line of each flag
	Comment   string   // Trailing comment
	IsEmpty   bool     // Empty or whitespace-only line
}

// Import represents an import directive.
type Import struct {
	Line     int
	Path     string
	Optional bool  // try-import vs import
	Version  *VersionCondition // try-import-if-bazel-version
}

// VersionCondition represents a Bazel version condition for imports.
type VersionCondition struct {
	Operator string // >, >=, <, <=, ==, !=, ~
	Version  string
}

// ParseFile parses a .bazelrc file from the given path.
func ParseFile(path string) (*File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	file, err := Parse(f)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	file.Path = path
	return file, nil
}

// Parse parses a .bazelrc file from an io.Reader.
func Parse(r io.Reader) (*File, error) {
	src, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}

	file := &File{}
	for _, st := range Scan(src) {
		line := newLine(src, st)
		file.Lines = append(file.Lines, line)

		// Extract imports
		if imp := extractImport(line); imp != nil {
			file.Imports = append(file.Imports, *imp)
		}
	}

	return file, nil
}

// newLine converts a scanned statement to a Line.
func newLine(src []byte, st Statement) Line {
	line := Line{
		Number:  st.FirstLine,
		Raw:     string(src[st.Start:st.End]),
		Comment: st.Comment,
		IsEmpty: len(st.Words) == 0,
	}
	if line.IsEmpty {
		return line
	}

	// First word is command[:config]
	line.Command, line.Config, _ = strings.Cut(st.Words[0].Value, ":")

	// Remaining words are flags
	for _, word := range st.Words[1:] {
		line.Flags = append(line.Flags, word.Value)
		line.FlagLines = append(line.FlagLines, word.Line)
	}

	return line
}

// extractImport extracts an Import from a line if applicable.
func extractImport(line Line) *Import {
	cmd := line.Command // Bazel matches it case-sensitively

	switch {
	case cmd == "import":
		if len(line.Flags) > 0 {
			return &Import{
				Line:     line.Number,
				Path:     line.Flags[0],
				Optional: false,
			}
		}
	case cmd == "try-import":
		if len(line.Flags) > 0 {
			return &Import{
				Line:     line.Number,
				Path:     line.Flags[0],
				Optional: true,
			}
		}
	case cmd == "try-import-if-bazel-version":
		if len(line.Flags) >= 2 {
			cond := parseVersionCondition(line.Flags[0])
			return &Import{
				Line:     line.Number,
				Path:     line.Flags[1],
				Optional: true,
				Version:  cond,
			}
		}
	}

	return nil
}

// parseVersionCondition parses a version condition like ">=7.0.0" or "~8.0".
func parseVersionCondition(s string) *VersionCondition {
	for _, op := range []string{">=", "<=", "==", "!=", ">", "<", "~"} {
		if strings.HasPrefix(s, op) {
			return &VersionCondition{
				Operator: op,
				Version:  strings.TrimPrefix(s, op),
			}
		}
	}
	return nil
}

// FlagsFor returns all flags that apply to the given command and config.
// If config is empty, returns flags for the default (no config) lines.
// Results include inherited flags from parent commands.
func (f *File) FlagsFor(command, config string) []string {
	var flags []string

	// Inheritance hierarchy
	parents := commandParents(command)

	for _, line := range f.Lines {
		if line.IsEmpty || len(line.Flags) == 0 {
			continue
		}

		// Check if this line applies
		applies := false
		lineCmd := strings.ToLower(line.Command)

		// common applies to all
		if lineCmd == "common" || lineCmd == "always" {
			if config == "" || line.Config == "" || line.Config == config {
				applies = true
			}
		}

		// Direct command match
		if lineCmd == command {
			if config == "" && line.Config == "" {
				applies = true
			} else if config != "" && line.Config == config {
				applies = true
			}
		}

		// Parent command match (inheritance)
		for _, parent := range parents {
			if lineCmd == parent {
				if config == "" && line.Config == "" {
					applies = true
				} else if config != "" && line.Config == config {
					applies = true
				}
			}
		}

		if applies {
			flags = append(flags, line.Flags...)
		}
	}

	return flags
}

// commandParents returns the parent commands that a command inherits from.
func commandParents(cmd string) []string {
	// Inheritance hierarchy per Bazel docs
	hierarchy := map[string][]string{
		"test":           {"build"},
		"run":            {"build"},
		"clean":          {"build"},
		"mobile-install": {"build"},
		"info":           {"build"},
		"print_action":   {"build"},
		"config":         {"build"},
		"cquery":         {"build"},
		"aquery":         {"build"},
		"coverage":       {"test", "build"},
		"fetch":          {"test", "build"},
		"vendor":         {"test", "build"},
	}

	if parents, ok := hierarchy[cmd]; ok {
		return parents
	}
	return nil
}

// AllConfigs returns all unique config names defined in the file.
func (f *File) AllConfigs() []string {
	seen := make(map[string]bool)
	var configs []string

	for _, line := range f.Lines {
		if line.Config != "" && !seen[line.Config] {
			seen[line.Config] = true
			configs = append(configs, line.Config)
		}
	}

	return configs
}

// AllFlags returns all unique flag names used in the file.
func (f *File) AllFlags() []string {
	seen := make(map[string]bool)
	var flags []string

	for _, line := range f.Lines {
		for _, flag := range line.Flags {
			name := extractFlagName(flag)
			if name != "" && !seen[name] {
				seen[name] = true
				flags = append(flags, name)
			}
		}
	}

	return flags
}

// extractFlagName extracts the flag name from a flag string.
// e.g., "--foo=bar" -> "foo", "--nofoo" -> "foo", "-k" -> "k"
func extractFlagName(flag string) string {
	// Remove leading dashes
	s := strings.TrimLeft(flag, "-")
	if s == "" {
		return ""
	}

	// Handle --no prefix
	if strings.HasPrefix(s, "no") && len(s) > 2 {
		// Check if it's a negated boolean flag
		rest := s[2:]
		if len(rest) > 0 && rest[0] >= 'a' && rest[0] <= 'z' {
			s = rest
		}
	}

	// Extract name before = or space
	if idx := strings.IndexAny(s, "= "); idx != -1 {
		s = s[:idx]
	}

	return s
}

// FindFlag finds all occurrences of a flag in the file.
func (f *File) FindFlag(name string) []FlagOccurrence {
	var occurrences []FlagOccurrence

	for _, line := range f.Lines {
		for i, flag := range line.Flags {
			flagName := extractFlagName(flag)
			if flagName == name {
				occurrences = append(occurrences, FlagOccurrence{
					Line:    line.FlagLines[i],
					Command: line.Command,
					Config:  line.Config,
					Flag:    flag,
				})
			}
		}
	}

	return occurrences
}

// FlagOccurrence represents where a flag appears in a bazelrc file.
type FlagOccurrence struct {
	Line    int
	Command string
	Config  string
	Flag    string // Full flag string including value
}
