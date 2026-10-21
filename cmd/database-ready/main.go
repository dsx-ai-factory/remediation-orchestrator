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
	"math"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/postgresready"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	options, err := parseOptions(args)
	if errors.Is(err, flag.ErrHelp) {
		const usage = `Usage: database-ready [--timeout-seconds N] [--wait-seconds N [--interval-seconds N]]

--timeout-seconds N must be a positive integer (default 10); bounds each probe.
--wait-seconds N enables retries until the total time budget expires.
--interval-seconds N is the pause between failed attempts (default 3); requires --wait-seconds.
All durations are positive integers in seconds.
Reads the connection string from MAESTRO_DB_CONNECTION_STRING.
Optional READINESS_SECRET_NAMESPACE, READINESS_SECRET_NAME and READINESS_SECRET_KEY
identify the Secret in deadline messages. Supply names only; no credentials.
`
		fmt.Fprint(stderr, usage)
		return 0
	}
	if err == nil {
		options.SecretNamespace = os.Getenv("READINESS_SECRET_NAMESPACE")
		options.SecretName = os.Getenv("READINESS_SECRET_NAME")
		options.SecretKey = os.Getenv("READINESS_SECRET_KEY")
		err = postgresready.Run(ctx, os.Getenv("MAESTRO_DB_CONNECTION_STRING"), options, stdout)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func parseOptions(args []string) (postgresready.Options, error) {
	var options postgresready.Options
	flags := flag.NewFlagSet("database-ready", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	timeout := flags.Int64("timeout-seconds", 10, "maximum duration of each probe")
	wait := flags.Int64("wait-seconds", 0, "total duration of retry mode")
	interval := flags.Int64("interval-seconds", 3, "pause between failed attempts in retry mode")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return options, flag.ErrHelp
	} else if err != nil || flags.NArg() != 0 {
		return options, errors.New("database-ready accepts only --timeout-seconds, --wait-seconds and --interval-seconds with positive integers")
	}
	var waitSet, intervalSet bool
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "wait-seconds":
			waitSet = true
		case "interval-seconds":
			intervalSet = true
		}
	})
	if intervalSet && !waitSet {
		return options, errors.New("database-ready interval-seconds requires --wait-seconds")
	}
	var err error
	options.Timeout, err = positiveSeconds("timeout-seconds", *timeout)
	if err != nil || !waitSet {
		return options, err
	}
	options.Wait, err = positiveSeconds("wait-seconds", *wait)
	if err != nil {
		return options, err
	}
	options.Interval, err = positiveSeconds("interval-seconds", *interval)
	return options, err
}

func positiveSeconds(name string, seconds int64) (time.Duration, error) {
	if seconds <= 0 || seconds > math.MaxInt64/int64(time.Second) {
		return 0, fmt.Errorf("database-ready %s is outside the supported positive range", name)
	}
	return time.Duration(seconds) * time.Second, nil
}
