// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package track

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// StrategyFile is the strategy that restores files from a snapshot.
const StrategyFile = "file"

// Permissions of the files and directories bazelbump creates for itself.
const (
	dirMode  = 0o755
	fileMode = 0o644
)

// fileTracker implements the Tracker interface using file-based snapshots.
type fileTracker struct {
	opts          TrackerOptions
	recipeName    string
	startTime     time.Time
	snapshotID    string
	snapshotDir   string
	modifiedFiles map[string]bool
	backedUp      map[string]bool // tracks which files have been backed up
	previousRun   []byte          // last-run.json before this run, nil if none
}

// newFileTracker creates a new file-based tracker.
func newFileTracker(opts TrackerOptions) (*fileTracker, error) {
	return &fileTracker{
		opts:          opts,
		modifiedFiles: make(map[string]bool),
		backedUp:      make(map[string]bool),
	}, nil
}

// Strategy returns "file".
func (t *fileTracker) Strategy() string {
	return "file"
}

// BeforeRun prepares the snapshot directory.
func (t *fileTracker) BeforeRun(ctx context.Context, recipeName string) error {
	t.recipeName = recipeName
	t.startTime = time.Now()
	t.modifiedFiles = make(map[string]bool)
	t.backedUp = make(map[string]bool)

	// Generate snapshot ID based on timestamp
	t.snapshotID = t.startTime.Format("20060102-150405")
	t.snapshotDir = filepath.Join(SnapshotsDir(t.opts.ProjectPath), t.snapshotID)

	if t.opts.DryRun {
		return nil
	}

	root := SnapshotsDir(t.opts.ProjectPath)
	if err := os.MkdirAll(root, dirMode); err != nil {
		return fmt.Errorf("failed to create snapshot directory: %w", err)
	}

	// Two runs in the same second must not share a snapshot.
	base := t.snapshotID
	for i := 2; ; i++ {
		err := os.Mkdir(t.snapshotDir, dirMode)
		if err == nil {
			break
		}
		if !os.IsExist(err) {
			return fmt.Errorf("failed to create snapshot directory: %w", err)
		}
		t.snapshotID = fmt.Sprintf("%s-%d", base, i)
		t.snapshotDir = filepath.Join(root, t.snapshotID)
	}

	// Keep the backups out of git without touching the project's .gitignore.
	if err := os.WriteFile(filepath.Join(t.snapshotDir, ".gitignore"), []byte("*\n"), fileMode); err != nil {
		return fmt.Errorf("failed to ignore snapshot directory: %w", err)
	}

	previous, err := os.ReadFile(LastRunPath(t.opts.ProjectPath))
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to read last-run.json: %w", err)
	}
	t.previousRun = previous

	return nil
}

// backupPath returns where a snapshot keeps the original of relPath. The suffix
// stops Bazel and recipes from treating a backed up BUILD file as one.
func backupPath(snapshotDir, relPath string) string {
	return filepath.Join(snapshotDir, "files", relPath+".orig")
}

// fileHash returns the hash of the file's content, or "" if there is no file.
func fileHash(path string) (string, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// writeRunInfo records the run in the snapshot and in last-run.json.
func (t *fileTracker) writeRunInfo(success bool, hashes map[string]string) error {
	files := make([]string, 0, len(t.modifiedFiles))
	for f := range t.modifiedFiles {
		files = append(files, f)
	}
	sort.Strings(files)

	info := &RunInfo{
		Recipe:        t.recipeName,
		Timestamp:     t.startTime,
		ModifiedFiles: files,
		Strategy:      StrategyFile,
		Success:       success,
		SnapshotID:    t.snapshotID,
		AfterHashes:   hashes,
	}

	metaData, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal snapshot metadata: %w", err)
	}
	if err := os.WriteFile(filepath.Join(t.snapshotDir, "metadata.json"), metaData, fileMode); err != nil {
		return fmt.Errorf("failed to write snapshot metadata: %w", err)
	}

	return WriteLastRun(t.opts.ProjectPath, info)
}

// TrackFile backs up a file before modification (copy-on-write).
func (t *fileTracker) TrackFile(path string) error {
	// Normalize path to be relative to project root
	absPath, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("failed to get absolute path for %s: %w", path, err)
	}

	relPath, err := filepath.Rel(t.opts.ProjectPath, absPath)
	if err != nil || !filepath.IsLocal(relPath) {
		t.opts.Logger("Warning: %s is outside the project, so undo will not restore it", path)
		return nil
	}

	// Only backup once per file (copy-on-write)
	if t.backedUp[relPath] {
		return nil
	}

	if t.opts.DryRun {
		t.backedUp[relPath] = true
		return nil
	}

	// Create backup if file exists
	if _, err := os.Stat(absPath); err == nil {
		if copyErr := copyFile(absPath, backupPath(t.snapshotDir, relPath)); copyErr != nil {
			return fmt.Errorf("failed to backup %s: %w", relPath, copyErr)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("failed to stat %s: %w", path, err)
	}
	// If file doesn't exist, we record it but don't backup
	// (it's a new file that will be created)

	t.backedUp[relPath] = true
	t.modifiedFiles[relPath] = true

	// Record the run before the file changes, so an interrupted run can be
	// undone too.
	return t.writeRunInfo(false, nil)
}

// AfterRun writes tracking info and cleans up old snapshots.
func (t *fileTracker) AfterRun(ctx context.Context, success bool) error {
	if t.opts.DryRun {
		return nil
	}

	hashes := make(map[string]string, len(t.modifiedFiles))
	changed := false
	for relPath := range t.modifiedFiles {
		before, err := fileHash(backupPath(t.snapshotDir, relPath))
		if err != nil {
			return fmt.Errorf("failed to read backup of %s: %w", relPath, err)
		}
		after, err := fileHash(filepath.Join(t.opts.ProjectPath, relPath))
		if err != nil {
			return fmt.Errorf("failed to read %s: %w", relPath, err)
		}
		hashes[relPath] = after
		changed = changed || before != after
	}

	// A run that changed nothing, or was rolled back, leaves the previous run
	// undoable.
	if len(t.modifiedFiles) == 0 || (!success && !changed) {
		return t.discard()
	}

	if err := t.writeRunInfo(success, hashes); err != nil {
		return err
	}

	// Clean up old snapshots
	if err := t.cleanupOldSnapshots(); err != nil {
		t.opts.Logger("Warning: failed to cleanup old snapshots: %v", err)
	}

	return nil
}

// discard removes this run's snapshot and restores the previous last-run.json.
func (t *fileTracker) discard() error {
	if err := os.RemoveAll(t.snapshotDir); err != nil {
		return fmt.Errorf("failed to remove empty snapshot: %w", err)
	}

	lastRun := LastRunPath(t.opts.ProjectPath)
	if t.previousRun != nil {
		return os.WriteFile(lastRun, t.previousRun, fileMode)
	}
	if err := os.Remove(lastRun); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove last-run.json: %w", err)
	}
	return nil
}

// ChangedSinceRun returns the files of info whose content is neither what the
// run left nor what it found, so undoing would lose a later edit.
func ChangedSinceRun(projectPath string, info *RunInfo) ([]string, error) {
	snapshotDir := filepath.Join(SnapshotsDir(projectPath), info.SnapshotID)

	var changed []string
	for _, relPath := range info.ModifiedFiles {
		after, ok := info.AfterHashes[relPath]
		if !ok {
			continue
		}
		current, err := fileHash(filepath.Join(projectPath, relPath))
		if err != nil {
			return nil, fmt.Errorf("failed to read %s: %w", relPath, err)
		}
		before, err := fileHash(backupPath(snapshotDir, relPath))
		if err != nil {
			return nil, fmt.Errorf("failed to read backup of %s: %w", relPath, err)
		}
		if current != after && current != before {
			changed = append(changed, relPath)
		}
	}
	return changed, nil
}

// ReadSnapshot returns the run recorded in a snapshot.
func ReadSnapshot(projectPath, snapshotID string) (*RunInfo, error) {
	if snapshotID != filepath.Base(snapshotID) || !filepath.IsLocal(snapshotID) {
		return nil, fmt.Errorf("invalid snapshot ID %q", snapshotID)
	}

	data, err := os.ReadFile(filepath.Join(SnapshotsDir(projectPath), snapshotID, "metadata.json"))
	if os.IsNotExist(err) {
		return nil, fmt.Errorf("snapshot %s not found", snapshotID)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read snapshot metadata: %w", err)
	}

	info := &RunInfo{}
	if err := json.Unmarshal(data, info); err != nil {
		return nil, fmt.Errorf("failed to parse snapshot metadata: %w", err)
	}
	return info, nil
}

// GetLastRun returns information about the last recipe run.
func (t *fileTracker) GetLastRun() (*RunInfo, error) {
	return ReadLastRun(t.opts.ProjectPath)
}

// Undo restores files from a snapshot.
func (t *fileTracker) Undo(snapshotID string) error {
	var info *RunInfo
	var snapshotDir string

	if snapshotID == "" {
		// Use last run
		var err error
		info, err = t.GetLastRun()
		if err != nil {
			return err
		}
		if info.Strategy != "file" {
			return fmt.Errorf("last run used %s strategy, not file", info.Strategy)
		}
		snapshotID = info.SnapshotID
	}

	snapshotDir = filepath.Join(SnapshotsDir(t.opts.ProjectPath), snapshotID)

	// Check snapshot exists
	if _, err := os.Stat(snapshotDir); os.IsNotExist(err) {
		return fmt.Errorf("snapshot %s not found", snapshotID)
	}

	if info == nil {
		var err error
		info, err = ReadSnapshot(t.opts.ProjectPath, snapshotID)
		if err != nil {
			return err
		}
	}

	// Restore each modified file
	for _, relPath := range info.ModifiedFiles {
		backup := backupPath(snapshotDir, relPath)
		targetPath := filepath.Join(t.opts.ProjectPath, relPath)

		if _, err := os.Stat(backup); os.IsNotExist(err) {
			// No backup means it was a new file - delete it
			if err := os.Remove(targetPath); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("failed to remove new file %s: %w", relPath, err)
			}
		} else if err != nil {
			return fmt.Errorf("failed to stat backup %s: %w", relPath, err)
		} else {
			// Restore from backup
			if err := restoreFile(backup, targetPath); err != nil {
				return fmt.Errorf("failed to restore %s: %w", relPath, err)
			}
		}
	}

	return nil
}

// ListSnapshots returns available snapshots.
func (t *fileTracker) ListSnapshots() ([]SnapshotInfo, error) {
	snapshotsDir := SnapshotsDir(t.opts.ProjectPath)

	entries, err := os.ReadDir(snapshotsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read snapshots directory: %w", err)
	}

	var snapshots []SnapshotInfo
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		snapshotDir := filepath.Join(snapshotsDir, entry.Name())
		metaPath := filepath.Join(snapshotDir, "metadata.json")

		data, err := os.ReadFile(metaPath)
		if err != nil {
			continue // Skip invalid snapshots
		}

		var info RunInfo
		if err := json.Unmarshal(data, &info); err != nil {
			continue
		}

		// Count files in snapshot (excluding metadata.json)
		fileCount := 0
		filepath.Walk(snapshotDir, func(path string, fi os.FileInfo, err error) error {
			if err != nil || fi.IsDir() {
				return nil
			}
			if strings.HasSuffix(path, ".orig") {
				fileCount++
			}
			return nil
		})

		snapshots = append(snapshots, SnapshotInfo{
			ID:        entry.Name(),
			Timestamp: info.Timestamp,
			Recipe:    info.Recipe,
			FileCount: fileCount,
			Path:      snapshotDir,
		})
	}

	// Sort by timestamp, newest first
	sort.Slice(snapshots, func(i, j int) bool {
		return snapshots[i].Timestamp.After(snapshots[j].Timestamp)
	})

	return snapshots, nil
}

// cleanupOldSnapshots removes snapshots beyond MaxSnapshots.
func (t *fileTracker) cleanupOldSnapshots() error {
	snapshots, err := t.ListSnapshots()
	if err != nil {
		return err
	}

	if len(snapshots) <= t.opts.MaxSnapshots {
		return nil
	}

	// Delete oldest snapshots
	for i := t.opts.MaxSnapshots; i < len(snapshots); i++ {
		if err := os.RemoveAll(snapshots[i].Path); err != nil {
			return fmt.Errorf("failed to remove old snapshot %s: %w", snapshots[i].ID, err)
		}
	}

	return nil
}

// restoreFile copies src over dst and gives dst the permissions of src.
func restoreFile(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if err := copyFile(src, dst); err != nil {
		return err
	}
	return os.Chmod(dst, info.Mode().Perm())
}

// copyFile copies a file from src to dst.
func copyFile(src, dst string) error {
	srcFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer srcFile.Close()

	srcInfo, err := srcFile.Stat()
	if err != nil {
		return err
	}

	// Ensure destination directory exists
	dstDir := filepath.Dir(dst)
	if err := os.MkdirAll(dstDir, 0755); err != nil {
		return err
	}

	dstFile, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, srcInfo.Mode())
	if err != nil {
		return err
	}
	defer dstFile.Close()

	_, err = io.Copy(dstFile, srcFile)
	return err
}

// FormatSnapshotID formats a timestamp as a snapshot ID.
func FormatSnapshotID(t time.Time) string {
	return t.Format("20060102-150405")
}

// ParseSnapshotID parses a snapshot ID back to a timestamp.
func ParseSnapshotID(id string) (time.Time, error) {
	return time.Parse("20060102-150405", id)
}

// DeleteSnapshot removes a specific snapshot.
func DeleteSnapshot(projectPath, snapshotID string) error {
	// Validate the snapshot ID to prevent path traversal
	if strings.Contains(snapshotID, "/") || strings.Contains(snapshotID, "..") {
		return fmt.Errorf("invalid snapshot ID")
	}

	snapshotDir := filepath.Join(SnapshotsDir(projectPath), snapshotID)

	if _, err := os.Stat(snapshotDir); os.IsNotExist(err) {
		return fmt.Errorf("snapshot %s not found", snapshotID)
	}

	return os.RemoveAll(snapshotDir)
}
