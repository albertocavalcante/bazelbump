// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"strings"
)

// parseArgs parses args with fs and returns the positional arguments. Unlike
// fs.Parse, flags may also follow a positional argument, so none is silently
// dropped. More than maxPositional positional arguments is an error; a negative
// maxPositional means any number.
func parseArgs(fs *flag.FlagSet, args []string, maxPositional int) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			break
		}
		// Everything after "--" is positional.
		if consumed := len(args) - len(rest); consumed > 0 && args[consumed-1] == "--" {
			positional = append(positional, rest...)
			break
		}
		positional = append(positional, rest[0])
		args = rest[1:]
	}
	if maxPositional >= 0 && len(positional) > maxPositional {
		return nil, fmt.Errorf("unexpected argument(s): %s", strings.Join(positional[maxPositional:], " "))
	}
	return positional, nil
}
