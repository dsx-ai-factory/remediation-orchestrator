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
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scripttest"
)

func newTestCommand(stdout, stderr io.Writer) *ffcli.Command {
	flags := newFlagSet("maestroctl scripts test", stderr)
	root := flags.String("repository", ".", "repository root for tests and load paths")
	jobs := flags.Int("jobs", runtime.GOMAXPROCS(0), "maximum concurrent test processes")
	filter := flags.String("filter", "", "regular expression selecting file::function IDs")
	timeout := flags.Duration("timeout", 0, "case timeout (default TEST_TIMEOUT or 2m)")
	junit := flags.String("junit", "", "write a JUnit XML report")
	return &ffcli.Command{
		Name: "test", ShortUsage: "maestroctl scripts test [flags] [test-file-or-directory ...]",
		ShortHelp: "Run Starlark script tests in isolated processes.", FlagSet: flags,
		LongHelp: `The first run downloads PostgreSQL into the user cache directory from the
Maven repository in MAESTROCTL_POSTGRESQL_REPOSITORY (default Maven Central).

EXAMPLES
  # Every test in the repository
  maestroctl scripts test

  # Tests whose file::function ID matches, four at a time, with a JUnit report
  maestroctl scripts test -filter 'drain' -jobs 4 -junit report.xml tests/`,
		Exec: func(ctx context.Context, args []string) error {
			if *jobs <= 0 {
				return errors.New("jobs must be positive")
			}
			providedTimeout := false
			flags.Visit(func(f *flag.Flag) {
				if f.Name == "timeout" {
					providedTimeout = true
				}
			})
			if providedTimeout && *timeout <= 0 {
				return errors.New("timeout must be positive")
			}
			executable, err := os.Executable()
			if err != nil {
				return err
			}
			pin, ok := postgreSQLPins[runtime.GOOS+"/"+runtime.GOARCH]
			if !ok {
				return fmt.Errorf("scripts test does not support %s/%s", runtime.GOOS, runtime.GOARCH)
			}
			repository := os.Getenv("MAESTROCTL_POSTGRESQL_REPOSITORY")
			if repository == "" {
				repository = defaultPostgreSQLRepository
			}
			cacheRoot, err := os.UserCacheDir()
			if err != nil {
				return err
			}
			assets, err := installPostgreSQL(ctx, stderr, repository, cacheRoot, pin)
			if err != nil {
				return err
			}
			return scripttest.Run(ctx, scripttest.Options{
				Root: *root, Paths: args, Filter: *filter, Timeout: *timeout,
				Jobs: *jobs, JUnit: *junit, Executable: executable, PostgreSQLBinaries: assets,
			}, stdout)
		},
	}
}
