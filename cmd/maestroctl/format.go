// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/bazelbuild/buildtools/build"
	"github.com/bmatcuk/doublestar/v4"
	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/syntax"
)

func newFormatCommand(stdout, stderr io.Writer) *ffcli.Command {
	flags := newFlagSet("maestroctl scripts format", stderr)
	check := flags.Bool("check", false, "list the files that need formatting without changing them")
	jobs := flags.Int("jobs", runtime.GOMAXPROCS(0), "maximum files formatted at once")
	return &ffcli.Command{
		Name: "format", ShortUsage: "maestroctl scripts format [-check] [-jobs N] [pattern ...]",
		ShortHelp: "Format Starlark files as buildifier does, f-strings included.", FlagSet: flags,
		LongHelp: `Each pattern is a glob relative to the current directory, where ** matches
any number of directories. Only .star files are formatted, and other matches
are ignored. Symlinks are not followed, and wildcards skip hidden directories,
which a pattern can still name. Without patterns, every .star file below the
current directory is formatted. Quote patterns so that the shell does not
expand them.

EXAMPLES
  # Format every .star file and list the files that changed
  maestroctl scripts format

  # List the files below _shared that need formatting, and fail if any do
  maestroctl scripts format -check '_shared/**/*.star'`,
		Exec: func(ctx context.Context, args []string) error {
			if *jobs <= 0 {
				return errors.New("jobs must be positive")
			}
			if len(args) == 0 {
				args = []string{"**/*.star"}
			}
			files, err := findStarlarkFiles(args)
			if err != nil {
				return err
			}
			return formatFiles(ctx, stdout, stderr, files, *check, *jobs)
		},
	}
}

// findStarlarkFiles returns the regular .star files that patterns match, each
// once, in the order they are first matched. Wildcards skip hidden directories,
// which hold tooling such as .git rather than scripts, and symlinks are not
// followed: a symlinked directory such as Bazel's bazel-bin would reach
// generated files.
func findStarlarkFiles(patterns []string) ([]string, error) {
	var files []string
	seen := map[string]bool{}
	for _, pattern := range patterns {
		matches, err := doublestar.FilepathGlob(pattern, doublestar.WithNoHidden(), doublestar.WithNoFollow(), doublestar.WithFilesOnly())
		if err != nil {
			return nil, fmt.Errorf("invalid pattern %q: %w", pattern, err)
		}
		for _, match := range matches {
			if filepath.Ext(match) != ".star" || seen[match] {
				continue
			}
			// WithFilesOnly still returns symlinks.
			info, err := os.Lstat(match)
			if err != nil {
				return nil, err
			}
			if info.Mode().IsRegular() {
				seen[match] = true
				files = append(files, match)
			}
		}
	}
	return files, nil
}

type formatResult struct {
	changed bool
	err     error
}

func formatFiles(ctx context.Context, stdout, stderr io.Writer, files []string, check bool, jobs int) error {
	results := make([]formatResult, len(files))
	queue := make(chan int)
	var workers sync.WaitGroup
	for range min(jobs, len(files)) {
		workers.Go(func() {
			for index := range queue {
				results[index].changed, results[index].err = formatFile(files[index], check)
			}
		})
	}
	// A canceled run stops queueing files; each file already started is still written whole.
	for index := range files {
		if ctx.Err() != nil {
			break
		}
		queue <- index
	}
	close(queue)
	workers.Wait()
	var changed, failed int
	for index, result := range results {
		if result.err != nil {
			failed++
			fmt.Fprintln(stderr, result.err)
		} else if result.changed {
			changed++
			fmt.Fprintln(stdout, files[index])
		}
	}
	var err error
	if failed > 0 {
		err = fmt.Errorf("%d of %d files failed to format", failed, len(files))
	}
	if check && changed > 0 {
		err = errors.Join(err, fmt.Errorf("%d of %d files need formatting", changed, len(files)))
	}
	return errors.Join(err, ctx.Err())
}

// formatFile reports whether the file's formatting changes it, and unless
// check is set writes the formatted file.
func formatFile(file string, check bool) (bool, error) {
	source, err := os.ReadFile(file)
	if err != nil {
		return false, err
	}
	formatted, err := formatStarlark(file, source)
	if err != nil {
		return false, err
	}
	if bytes.Equal(formatted, source) {
		return false, nil
	}
	if !check {
		if err := os.WriteFile(file, formatted, 0o644); err != nil {
			return false, err
		}
	}
	return true, nil
}

// formatStarlark formats source as buildifier does. Buildtools cannot parse
// f-strings, so Remediation Orchestrator's parser finds them, a plain string stands in for each
// while buildtools formats the file, and the original f-strings go back after.
func formatStarlark(file string, source []byte) ([]byte, error) {
	tree, err := (&syntax.FileOptions{FString: true}).Parse(file, source, 0)
	if err != nil {
		return nil, err
	}
	// Lines start where the scanner starts them: after "\n", "\r\n" or a lone "\r".
	lineOffsets := []int{0}
	for offset := 0; offset < len(source); offset++ {
		if source[offset] == '\r' && offset+1 < len(source) && source[offset+1] == '\n' {
			offset++
		}
		if source[offset] == '\n' || source[offset] == '\r' {
			lineOffsets = append(lineOffsets, offset+1)
		}
	}
	offsetOf := func(position syntax.Position) int {
		offset := lineOffsets[position.Line-1]
		for range position.Col - 1 {
			_, size := utf8.DecodeRune(source[offset:])
			offset += size
		}
		return offset
	}
	type fstring struct {
		offset, end int
		// raw is the token as the scanner read it, with line breaks as "\n".
		raw string
	}
	var fstrings []fstring
	syntax.Walk(tree, func(node syntax.Node) bool {
		expr, ok := node.(*syntax.FStringExpr)
		if !ok {
			return true
		}
		start, end := expr.Span()
		fstrings = append(fstrings, fstring{offsetOf(start), offsetOf(end), expr.Raw})
		return false
	})
	// Walk does not visit every expression in source order, as in "a if b else c".
	slices.SortFunc(fstrings, func(a, b fstring) int { return a.offset - b.offset })

	var masked []byte
	var restore []string
	end := 0
	for index, literal := range fstrings {
		placeholder := `"maestro_fstring_` + strconv.Itoa(index) + `"`
		masked = append(append(masked, source[end:literal.offset]...), placeholder...)
		restore = append(restore, placeholder, literal.raw)
		end = literal.end
	}
	masked = append(masked, source[end:]...)

	parsed, err := build.ParseDefault(file, masked)
	if err != nil {
		return nil, err
	}
	return []byte(strings.NewReplacer(restore...).Replace(string(build.Format(parsed)))), nil
}
