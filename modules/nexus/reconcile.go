// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nexus

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexuslifecycle"
)

var reconcilers sync.Map

func startReconciliation(pool *pgxpool.Pool, tc client.Client, namespace string, logger *slog.Logger) {
	if namespace == "" {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	if _, loaded := reconcilers.LoadOrStore(pool, cancel); loaded {
		cancel()
		return
	}
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			attempt, stop := context.WithTimeout(ctx, 30*time.Second)
			_, err := nexuslifecycle.Reconcile(attempt, nexuslifecycle.Store{Pool: pool}, tc, namespace)
			stop()
			if err != nil {
				logger.WarnContext(ctx, "reconcile Nexus dependencies; retrying", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// StopReconciliation releases background retirement work in embedding test hosts.
// Discovery itself belongs to Temporal and needs no process cleanup.
func StopReconciliation(pool *pgxpool.Pool) {
	if cancel, ok := reconcilers.LoadAndDelete(pool); ok {
		cancel.(context.CancelFunc)()
	}
}
