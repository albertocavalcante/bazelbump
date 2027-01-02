//go:build !unix && !windows

// Copyright 2027 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package starlark

import "errors"

func singleFileLink(string) (bool, error) {
	return false, errors.New("hard link counts are unavailable on this platform")
}
