// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/gcpsim"
)

type config struct {
	listenAddress   string
	seedFile        string
	controlTokenEnv string
}

func main() {
	var cfg config
	flag.StringVar(&cfg.listenAddress, "listen-address", "127.0.0.1:8090", "Address on which the simulator listens")
	flag.StringVar(&cfg.seedFile, "seed-file", "", "JSON seed enabling fixture controls")
	flag.StringVar(&cfg.controlTokenEnv, "control-token-env", "", "Environment variable containing the fixture control token")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	if err := run(ctx, logger, cfg); err != nil {
		logger.Error("GCP simulator stopped", "error", err)
		os.Exit(1)
	}
}

func newHandler(logger *slog.Logger, cfg config) (http.Handler, error) {
	sim := gcpsim.NewGCPSimulator(logger, nil)
	if cfg.seedFile == "" {
		if cfg.controlTokenEnv != "" {
			return nil, fmt.Errorf("control-token-env requires seed-file")
		}
		return sim, nil
	}
	file, err := os.Open(cfg.seedFile)
	if err != nil {
		return nil, fmt.Errorf("open seed: %w", err)
	}
	defer file.Close()
	decoder := json.NewDecoder(io.LimitReader(file, 8<<20))
	decoder.DisallowUnknownFields()
	var seed gcpsim.Seed
	if err = decoder.Decode(&seed); err != nil {
		return nil, fmt.Errorf("decode seed: %w", err)
	}
	if err = decoder.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("seed contains trailing data")
	}
	return gcpsim.NewFixture(sim, seed, os.Getenv(cfg.controlTokenEnv))
}

func run(ctx context.Context, logger *slog.Logger, cfg config) error {
	handler, err := newHandler(logger, cfg)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", cfg.listenAddress)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second}
	serverErrors := make(chan error, 1)
	go func() { serverErrors <- server.Serve(listener) }()
	logger.Info("GCP simulator listening", "address", listener.Addr().String())
	select {
	case err = <-serverErrors:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err = server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
			return fmt.Errorf("shutdown: %w", err)
		}
		if err = <-serverErrors; !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve: %w", err)
		}
		return nil
	}
}
