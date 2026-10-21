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
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dpulivetest"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	config := flag.String("config", "", "owner-approved acceptance TOML manifest")
	output := flag.String("output", "", "private evidence output directory")
	selected := flag.String("case", "", "exact action/scenario; empty runs the full matrix sequentially")
	allowed := flag.Bool("allow-disruption", false, "acknowledge approval to publish events and execute the manifest's site adapter")
	server := flag.Bool("fixture-server", false, "serve scoped NICo proxies, MQTT relay and fixture controls")
	adapter := flag.Bool("site-adapter", false, "execute one JSON fixture operation from stdin")
	cleanup := flag.Bool("fixture-cleanup", false, "restore one held fixture case without releasing its host claim")
	flag.Parse()
	modes := 0
	for _, mode := range []bool{*server, *adapter, *cleanup} {
		if mode {
			modes++
		}
	}
	if *config == "" || (!*server && !*adapter && !*cleanup && *output == "") || !*allowed || modes > 1 {
		return fmt.Errorf("-config and -allow-disruption are required; -output is also required for a runner invocation; fixture modes are mutually exclusive")
	}
	raw, err := os.ReadFile(*config)
	if err != nil {
		return err
	}
	var cfg dpulivetest.Config
	metadata, err := toml.Decode(string(raw), &cfg)
	if err != nil {
		return fmt.Errorf("decode acceptance manifest: %w", err)
	}
	if len(metadata.Undecoded()) > 0 {
		return fmt.Errorf("acceptance manifest contains unknown fields: %v", metadata.Undecoded())
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *cleanup {
		for _, tc := range cfg.Cases {
			if tc.ID() == *selected {
				return dpulivetest.CleanupFixture(ctx, cfg, tc, os.Stdout)
			}
		}
		return fmt.Errorf("fixture cleanup requires an exact approved -case")
	}
	if *adapter {
		return dpulivetest.SiteAdapter(ctx, cfg, os.Stdin, os.Stdout)
	}
	if *server {
		return dpulivetest.ServeFixture(ctx, cfg)
	}
	if err = cfg.Validate(time.Now()); err != nil {
		return err
	}
	var cases []dpulivetest.Case
	for _, tc := range cfg.Cases {
		if *selected == "" || tc.ID() == *selected {
			cases = append(cases, tc)
		}
	}
	if len(cases) == 0 {
		return fmt.Errorf("no case matches %q", *selected)
	}
	if err = os.MkdirAll(*output, 0o700); err != nil {
		return err
	}
	connectCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	live, err := dpulivetest.Connect(connectCtx, cfg)
	cancel()
	if err != nil {
		return err
	}
	defer live.Close()
	timeout, _ := time.ParseDuration(cfg.Timeout)
	for _, tc := range cases {
		caseCtx, cancel := context.WithTimeout(ctx, timeout)
		report, caseErr := dpulivetest.RunCase(caseCtx, cfg, tc, live)
		cancel()
		raw, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return err
		}
		name := strings.ReplaceAll(tc.ID(), "/", "-") + "-" + report.StartedAt.Format("20060102T150405.000000000") + ".json"
		if err := os.WriteFile(filepath.Join(*output, name), raw, 0o600); err != nil {
			return err
		}
		if caseErr != nil {
			return fmt.Errorf("%s failed; evidence: %s", tc.ID(), name)
		}
		fmt.Println(tc.ID() + ": passed")
	}
	return nil
}
