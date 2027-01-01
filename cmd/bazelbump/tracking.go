// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"os"

	"github.com/albertocavalcante/bazelbump/pkg/track"
)

// startTracking returns a tracker for a recipe run, or nil for a dry run. It
// snapshots files even in git projects, because git cannot bring back
// uncommitted or untracked content.
func startTracking(projectPath, recipeName string, dryRun bool) (track.Tracker, error) {
	if dryRun {
		return nil, nil
	}
	tracker, err := track.NewTracker(track.TrackerOptions{
		ProjectPath:       projectPath,
		ForceFileStrategy: true,
		Logger: func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, format+"\n", args...)
		},
	})
	if err != nil {
		return nil, fmt.Errorf("prepare undo: %w", err)
	}
	if err := tracker.BeforeRun(context.Background(), recipeName); err != nil {
		return nil, fmt.Errorf("prepare undo: %w", err)
	}
	return tracker, nil
}

// finishTracking records the run. The run has already happened, so a failure
// here is only reported.
func finishTracking(tracker track.Tracker, success bool) {
	if tracker == nil {
		return
	}
	if err := tracker.AfterRun(context.Background(), success); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to record the run for undo: %v\n", err)
	}
}
