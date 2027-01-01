// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

// Package transform provides automated transformations for .bazelrc files
// to fix issues detected during Bazel upgrade analysis.
//
// The package supports three types of transforms:
//   - RemoveFlagTransform: Removes flags that no longer exist
//   - CommentFlagTransform: Comments out deprecated flags with explanations
//   - ReplaceFlagTransform: Replaces renamed flags with their new names
//
// Example usage:
//
//	patches, err := transform.GeneratePatches(issues)
//	if err != nil {
//	    log.Fatal(err)
//	}
//
//	// Preview changes
//	if err := transform.ApplyPatches(patches, true); err != nil {
//	    log.Fatal(err)
//	}
//
//	// Apply changes
//	if err := transform.ApplyPatches(patches, false); err != nil {
//	    log.Fatal(err)
//	}
package transform

import (
	"bufio"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/albertocavalcante/bazelbump/analysis"
	"github.com/albertocavalcante/bazelbump/bazelrc"
)

// Transform defines the interface for flag transformations.
type Transform interface {
	// Name returns a short identifier for the transform.
	Name() string
	// Description returns a human-readable description.
	Description() string
	// Apply applies the transform to file content and returns the modified content.
	Apply(content []byte) ([]byte, error)
	// CanApply returns true if this transform can handle the given issue.
	CanApply(issue *analysis.FlagIssue) bool
}

// Patch represents a single change to be applied to a file.
type Patch struct {
	File      string // Path to the file to modify
	OldLine   int    // Line number (1-indexed)
	OldText   string // Original line content
	NewText   string // New line content (empty means delete)
	Transform string // Name of the transform that generated this patch
}

// RemoveFlagTransform removes a flag from a .bazelrc file.
type RemoveFlagTransform struct {
	FlagName string // Flag to remove (without -- prefix)
}

// Name returns the transform identifier.
func (t *RemoveFlagTransform) Name() string {
	return "remove"
}

// Description returns a human-readable description.
func (t *RemoveFlagTransform) Description() string {
	return fmt.Sprintf("Remove flag --%s", t.FlagName)
}

// CanApply returns true for FlagRemoved issues matching the flag name.
func (t *RemoveFlagTransform) CanApply(issue *analysis.FlagIssue) bool {
	return issue.IssueType == analysis.FlagRemoved && issue.FlagName == t.FlagName
}

// Apply removes the flag and its value. A line left with no flag is dropped.
func (t *RemoveFlagTransform) Apply(content []byte) ([]byte, error) {
	return removeFlag(content, t.FlagName), nil
}

// CommentFlagTransform comments out a flag with an explanation.
type CommentFlagTransform struct {
	FlagName string // Flag to comment out (without -- prefix)
	Reason   string // Reason for commenting (e.g., "deprecated")
}

// Name returns the transform identifier.
func (t *CommentFlagTransform) Name() string {
	return "comment"
}

// Description returns a human-readable description.
func (t *CommentFlagTransform) Description() string {
	return fmt.Sprintf("Comment out flag --%s", t.FlagName)
}

// CanApply returns true for FlagDeprecated issues matching the flag name.
func (t *CommentFlagTransform) CanApply(issue *analysis.FlagIssue) bool {
	return issue.IssueType == analysis.FlagDeprecated && issue.FlagName == t.FlagName
}

// Apply comments out the flag, leaving the other flags of its line active.
func (t *CommentFlagTransform) Apply(content []byte) ([]byte, error) {
	return commentFlags(content, []*CommentFlagTransform{t}), nil
}

// ReplaceFlagTransform replaces one flag with another.
type ReplaceFlagTransform struct {
	OldFlag string // Flag to replace (without -- prefix)
	NewFlag string // Replacement flag (without -- prefix)
}

// Name returns the transform identifier.
func (t *ReplaceFlagTransform) Name() string {
	return "replace"
}

// Description returns a human-readable description.
func (t *ReplaceFlagTransform) Description() string {
	return fmt.Sprintf("Replace --%s with --%s", t.OldFlag, t.NewFlag)
}

// CanApply returns true if the issue suggests replacing this flag.
func (t *ReplaceFlagTransform) CanApply(issue *analysis.FlagIssue) bool {
	// Check if the issue is for our old flag and the suggestion mentions the new flag
	if issue.FlagName != t.OldFlag {
		return false
	}
	// Can apply to removed or deprecated flags that have a replacement
	return issue.IssueType == analysis.FlagRemoved || issue.IssueType == analysis.FlagDeprecated
}

// Apply replaces the old flag with the new flag.
func (t *ReplaceFlagTransform) Apply(content []byte) ([]byte, error) {
	return replaceFlag(content, t.OldFlag, t.NewFlag), nil
}

// GeneratePatches generates patches for the given issues.
// It selects appropriate transforms based on issue type and generates
// line-level patches that can be reviewed or applied.
func GeneratePatches(issues []*analysis.FlagIssue) ([]*Patch, error) {
	if len(issues) == 0 {
		return nil, nil
	}

	// Group issues by file
	byFile := make(map[string][]*analysis.FlagIssue)
	for _, issue := range issues {
		// An imported file outside the project may be shared with others.
		if issue.Outside {
			continue
		}
		byFile[issue.File] = append(byFile[issue.File], issue)
	}

	var patches []*Patch

	for filePath, fileIssues := range byFile {
		// Read the file
		content, err := os.ReadFile(filePath)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", filePath, err)
		}

		lines := strings.Split(string(content), "\n")
		statements := bazelrc.Scan(content)

		// Group issues by statement, which may span several lines.
		byStatement := make(map[int][]*analysis.FlagIssue)
		for _, issue := range fileIssues {
			for i, st := range statements {
				if st.FirstLine <= issue.Line && issue.Line <= st.LastLine {
					byStatement[i] = append(byStatement[i], issue)
					break
				}
			}
		}

		// Generate patches for each statement with issues
		for i, lineIssues := range byStatement {
			lineNum := statements[i].FirstLine
			last := min(statements[i].LastLine, len(lines))
			oldText := strings.Join(lines[lineNum-1:last], "\n")
			var newText string
			var transformNames []string
			var comments []*CommentFlagTransform
			newText = oldText

			for _, issue := range lineIssues {
				transform := selectTransform(issue)
				if transform == nil {
					continue
				}
				transformNames = append(transformNames, transform.Name())

				if comment, ok := transform.(*CommentFlagTransform); ok {
					comments = append(comments, comment)
					continue
				}

				result, err := transform.Apply([]byte(newText))
				if err != nil {
					return nil, fmt.Errorf("apply %s to %s:%d: %w", transform.Name(), filePath, issue.Line, err)
				}
				newText = string(result)
			}

			// Comments go last: they add lines that other transforms must not see.
			if len(comments) > 0 {
				newText = string(commentFlags([]byte(newText), comments))
			}

			// Only create patch if there's a change
			if newText != oldText {
				patches = append(patches, &Patch{
					File:      filePath,
					OldLine:   lineNum,
					OldText:   oldText,
					NewText:   newText,
					Transform: strings.Join(transformNames, ","),
				})
			}
		}
	}

	return patches, nil
}

// selectTransform selects the appropriate transform for an issue.
func selectTransform(issue *analysis.FlagIssue) Transform {
	switch issue.IssueType {
	case analysis.FlagRemoved:
		// Check if suggestion mentions a replacement
		if replacement := extractReplacement(issue.Suggestion); replacement != "" {
			return &ReplaceFlagTransform{
				OldFlag: issue.FlagName,
				NewFlag: replacement,
			}
		}
		return &RemoveFlagTransform{FlagName: issue.FlagName}

	case analysis.FlagDeprecated:
		// Check if suggestion mentions a replacement
		if replacement := extractReplacement(issue.Suggestion); replacement != "" {
			return &ReplaceFlagTransform{
				OldFlag: issue.FlagName,
				NewFlag: replacement,
			}
		}
		return &CommentFlagTransform{
			FlagName: issue.FlagName,
			Reason:   issue.Suggestion,
		}

	case analysis.FlagDefaultChanged:
		// Default changed flags typically don't need automatic transformation
		// User should review and decide
		return nil
	}

	return nil
}

// extractReplacement attempts to extract a replacement flag from a suggestion.
// Returns empty string if no replacement is suggested.
func extractReplacement(suggestion string) string {
	// Look for patterns like "use --new_flag instead" or "replaced by --new_flag"
	patterns := []string{
		`use --([a-z_][a-z0-9_]*) instead`,
		`replaced by --([a-z_][a-z0-9_]*)`,
		`migrate to --([a-z_][a-z0-9_]*)`,
		`->.*--([a-z_][a-z0-9_]*)`,
	}

	for _, p := range patterns {
		re := regexp.MustCompile(`(?i)` + p)
		if matches := re.FindStringSubmatch(suggestion); len(matches) > 1 {
			return matches[1]
		}
	}

	return ""
}

// ApplyPatches applies the given patches to files.
// If dryRun is true, prints what would be changed without modifying files.
func ApplyPatches(patches []*Patch, dryRun bool) error {
	if len(patches) == 0 {
		return nil
	}

	// Group patches by file
	byFile := make(map[string][]*Patch)
	for _, patch := range patches {
		byFile[patch.File] = append(byFile[patch.File], patch)
	}

	for filePath, filePatches := range byFile {
		if dryRun {
			fmt.Printf("--- %s\n", filePath)
			fmt.Printf("+++ %s\n", filePath)
			for _, patch := range filePatches {
				fmt.Printf("@@ -%d +%d @@\n", patch.OldLine, patch.OldLine)
				for _, line := range strings.Split(patch.OldText, "\n") {
					fmt.Printf("-%s\n", line)
				}
				if patch.NewText != "" {
					// Handle multi-line new text (from comment transform)
					for _, line := range strings.Split(patch.NewText, "\n") {
						fmt.Printf("+%s\n", line)
					}
				}
			}
			continue
		}

		// Read the file
		content, err := os.ReadFile(filePath)
		if err != nil {
			return fmt.Errorf("read %s: %w", filePath, err)
		}

		// Apply patches
		lines := strings.Split(string(content), "\n")
		newLines, err := applyPatchesToLines(lines, filePatches)
		if err != nil {
			return fmt.Errorf("apply patches to %s: %w", filePath, err)
		}

		// Write back
		newContent := strings.Join(newLines, "\n")
		if err := os.WriteFile(filePath, []byte(newContent), 0644); err != nil {
			return fmt.Errorf("write %s: %w", filePath, err)
		}
	}

	return nil
}

// applyPatchesToLines applies patches to lines, handling line additions/deletions.
func applyPatchesToLines(lines []string, patches []*Patch) ([]string, error) {
	// Sort patches by line number in reverse order
	// This way we can apply patches without invalidating line numbers
	sortedPatches := make([]*Patch, len(patches))
	copy(sortedPatches, patches)

	// Simple reverse sort by line number
	for i := 0; i < len(sortedPatches)-1; i++ {
		for j := i + 1; j < len(sortedPatches); j++ {
			if sortedPatches[i].OldLine < sortedPatches[j].OldLine {
				sortedPatches[i], sortedPatches[j] = sortedPatches[j], sortedPatches[i]
			}
		}
	}

	result := make([]string, len(lines))
	copy(result, lines)

	for _, patch := range sortedPatches {
		if patch.OldLine < 1 || patch.OldLine > len(result) {
			return nil, fmt.Errorf("invalid line number %d", patch.OldLine)
		}

		// OldText may span several lines.
		idx := patch.OldLine - 1
		end := min(idx+strings.Count(patch.OldText, "\n")+1, len(result))
		var newLines []string
		if patch.NewText != "" {
			newLines = strings.Split(patch.NewText, "\n")
		}
		result = slices.Concat(result[:idx], newLines, result[end:])
	}

	return result, nil
}

// isCommand checks if a string is a bazelrc command.
func isCommand(s string) bool {
	// Remove config suffix if present
	cmd := s
	if idx := strings.Index(s, ":"); idx != -1 {
		cmd = s[:idx]
	}

	commands := []string{
		"build", "test", "run", "clean", "mobile-install",
		"info", "print_action", "config", "cquery", "aquery",
		"coverage", "fetch", "vendor", "common", "always",
		"startup", "import", "try-import", "try-import-if-bazel-version",
		"analyze-profile", "canonicalize-flags", "dump", "help", "license",
		"mod", "query", "shutdown", "sync", "version",
	}

	for _, c := range commands {
		if strings.EqualFold(cmd, c) {
			return true
		}
	}

	return false
}

// PrintPatches prints patches in a human-readable format.
func PrintPatches(patches []*Patch) {
	for _, p := range patches {
		fmt.Printf("%s:%d [%s]\n", p.File, p.OldLine, p.Transform)
		fmt.Printf("  - %s\n", p.OldText)
		if p.NewText == "" {
			fmt.Printf("  (delete line)\n")
		} else {
			for _, line := range strings.Split(p.NewText, "\n") {
				fmt.Printf("  + %s\n", line)
			}
		}
		fmt.Println()
	}
}

// ReadFileLines reads a file and returns its lines.
func ReadFileLines(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var lines []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	return lines, nil
}
