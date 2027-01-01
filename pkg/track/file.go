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
	"slices"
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
	modifiedFiles []string // in the order they were first tracked
	beforeHashes  map[string]string
	previousRun   []byte // last-run.json before this run, nil if none
}

// newFileTracker creates a new file-based tracker.
func newFileTracker(opts TrackerOptions) (*fileTracker, error) {
	return &fileTracker{
		opts:         opts,
		beforeHashes: make(map[string]string),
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
	t.modifiedFiles = nil
	t.beforeHashes = make(map[string]string)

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
func (t *fileTracker) writeRunInfo(success bool, after map[string]string) error {
	info := &RunInfo{
		Recipe:        t.recipeName,
		Timestamp:     t.startTime,
		ModifiedFiles: t.modifiedFiles,
		Strategy:      StrategyFile,
		Success:       success,
		SnapshotID:    t.snapshotID,
		BeforeHashes:  t.beforeHashes,
		AfterHashes:   after,
	}

	metaData, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal snapshot metadata: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(t.snapshotDir, "metadata.json"), metaData); err != nil {
		return fmt.Errorf("failed to write snapshot metadata: %w", err)
	}

	return WriteLastRun(t.opts.ProjectPath, info)
}

// writeFileAtomic replaces path so that a reader never sees part of data.
func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, fileMode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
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
	if _, ok := t.beforeHashes[relPath]; ok {
		return nil
	}

	if t.opts.DryRun {
		t.beforeHashes[relPath] = ""
		t.modifiedFiles = append(t.modifiedFiles, relPath)
		return nil
	}

	before, err := fileHash(absPath)
	if err != nil {
		return fmt.Errorf("failed to read %s: %w", relPath, err)
	}
	// A file that does not exist yet has nothing to back up.
	if before != "" {
		if err := copyFile(absPath, backupPath(t.snapshotDir, relPath)); err != nil {
			return fmt.Errorf("failed to backup %s: %w", relPath, err)
		}
	}

	t.beforeHashes[relPath] = before
	t.modifiedFiles = append(t.modifiedFiles, relPath)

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
	for _, relPath := range t.modifiedFiles {
		after, err := fileHash(filepath.Join(t.opts.ProjectPath, relPath))
		if err != nil {
			return fmt.Errorf("failed to read %s: %w", relPath, err)
		}
		hashes[relPath] = after
		changed = changed || t.beforeHashes[relPath] != after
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
		return writeFileAtomic(lastRun, t.previousRun)
	}
	if err := os.Remove(lastRun); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove last-run.json: %w", err)
	}
	return nil
}

// ChangedSinceRun returns the files of info that hold neither what the run
// found nor what it left, so undoing could lose a later edit. A run that was
// interrupted did not record what it left.
func ChangedSinceRun(projectPath string, info *RunInfo) ([]string, error) {
	var changed []string
	for _, relPath := range info.ModifiedFiles {
		current, err := fileHash(filepath.Join(projectPath, relPath))
		if err != nil {
			return nil, fmt.Errorf("failed to read %s: %w", relPath, err)
		}
		after, ok := info.AfterHashes[relPath]
		if current != info.BeforeHashes[relPath] && (!ok || current != after) {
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
	if snapshotID == "" {
		// Use last run
		info, err := t.GetLastRun()
		if err != nil {
			return err
		}
		if info.Strategy != StrategyFile {
			return fmt.Errorf("last run used %s strategy, not file", info.Strategy)
		}
		snapshotID = info.SnapshotID
	}

	info, err := ReadSnapshot(t.opts.ProjectPath, snapshotID)
	if err != nil {
		return err
	}
	snapshotDir := filepath.Join(SnapshotsDir(t.opts.ProjectPath), snapshotID)

	// Check every file before touching any, so a damaged snapshot changes nothing.
	for _, relPath := range info.ModifiedFiles {
		if !filepath.IsLocal(relPath) {
			return fmt.Errorf("snapshot %s names %s, which is outside the project", snapshotID, relPath)
		}
		before, ok := info.BeforeHashes[relPath]
		if !ok {
			return fmt.Errorf("snapshot %s does not say what %s held", snapshotID, relPath)
		}
		if before == "" {
			continue
		}
		backup, err := fileHash(backupPath(snapshotDir, relPath))
		if err != nil {
			return fmt.Errorf("failed to read backup of %s: %w", relPath, err)
		}
		if backup != before {
			return fmt.Errorf("backup of %s is missing or damaged", relPath)
		}
	}

	// Newest first: when two paths name one file, the oldest content wins.
	for _, relPath := range slices.Backward(info.ModifiedFiles) {
		targetPath := filepath.Join(t.opts.ProjectPath, relPath)
		if info.BeforeHashes[relPath] == "" {
			// The run created this file.
			if err := os.Remove(targetPath); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("failed to remove new file %s: %w", relPath, err)
			}
			continue
		}
		if err := copyFile(backupPath(snapshotDir, relPath), targetPath); err != nil {
			return fmt.Errorf("failed to restore %s: %w", relPath, err)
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

// copyFile copies src to dst and gives dst the permissions of src.
func copyFile(src, dst string) (err error) {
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
	// A failed close can mean the content never reached the disk.
	defer func() {
		if closeErr := dstFile.Close(); err == nil {
			err = closeErr
		}
	}()

	if _, copyErr := io.Copy(dstFile, srcFile); copyErr != nil {
		return copyErr
	}

	// The umask may have narrowed the mode. Only change it if it differs, and
	// after copying: a user who does not own the file may not be allowed to.
	dstInfo, err := dstFile.Stat()
	if err != nil {
		return err
	}
	if dstInfo.Mode().Perm() == srcInfo.Mode().Perm() {
		return nil
	}
	return dstFile.Chmod(srcInfo.Mode().Perm())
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
