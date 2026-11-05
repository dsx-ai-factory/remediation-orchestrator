// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/bcmsim"
)

const defaultListenAddress = "127.0.0.1:8090"

type config struct {
	listenAddress   string
	seedFile        string
	controlTokenEnv string
}

func main() {
	cfg := config{}
	flag.StringVar(&cfg.listenAddress, "listen-address", defaultListenAddress, "Address on which the simulator listens")
	flag.StringVar(&cfg.seedFile, "seed-file", "", "JSON seed for an owned fixture")
	flag.StringVar(&cfg.controlTokenEnv, "control-token-env", "", "Environment variable holding the fixture control token")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	if err := run(ctx, logger, cfg); err != nil {
		logger.Error("BCM simulator stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger, cfg config) error {
	sim := bcmsim.New()
	var handler http.Handler = sim
	if cfg.seedFile != "" {
		data, err := os.ReadFile(cfg.seedFile)
		if err != nil {
			return fmt.Errorf("read seed: %w", err)
		}
		var seed bcmsim.Seed
		if err = json.Unmarshal(data, &seed); err != nil {
			return fmt.Errorf("decode seed: %w", err)
		}
		fixture, err := bcmsim.NewFixture(sim, seed, os.Getenv(cfg.controlTokenEnv))
		if err != nil {
			return fmt.Errorf("configure fixture: %w", err)
		}
		handler = fixture
	} else if cfg.controlTokenEnv != "" {
		return fmt.Errorf("control token requires a seed file")
	}

	listener, err := net.Listen("tcp", cfg.listenAddress)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.listenAddress, err)
	}

	server := &http.Server{
		Handler:           handler,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
	}
	serverErrors := make(chan error, 1)
	go func() {
		serverErrors <- server.Serve(listener)
	}()

	logger.Info("BCM simulator listening", "url", "http://"+listener.Addr().String())

	select {
	case err := <-serverErrors:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve BCM simulator: %w", err)
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			return errors.Join(fmt.Errorf("shut down BCM simulator: %w", err), server.Close())
		}
		if err := <-serverErrors; !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve BCM simulator: %w", err)
		}
		return nil
	}
}
