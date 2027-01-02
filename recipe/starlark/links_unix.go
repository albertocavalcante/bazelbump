//go:build unix

// Copyright 2027 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package starlark

import (
	"errors"
	"os"
	"syscall"
)

func singleFileLink(path string) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() {
		return false, errors.New("expected a regular file with a known link count")
	}
	return stat.Nlink == 1, nil
}
