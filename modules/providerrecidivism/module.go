// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package providerrecidivism

import (
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

// ModuleConfig is an optional config for enabling the provider recidivism UI.
// It intentionally has no fields and always validates.
type ModuleConfig struct{}

func (mc ModuleConfig) Validate() error { return nil }

// Module provides the Provider Recidivism UI without touching the existing recidivism module.
type Module struct {
	logger *slog.Logger
	worker worker.Worker
	pool   *pgxpool.Pool
}

func NewModule(w worker.Worker, logger *slog.Logger, pool *pgxpool.Pool) *Module {
	return &Module{logger: logger, worker: w, pool: pool}
}

// Doc implements scriptrt.Module.
func (m *Module) Doc() string {
	return "Provider Recidivism UI module"
}

// ToStarDict implements scriptrt.Module. No starlark API exposed for now.
func (m *Module) ToStarDict(s *scriptrt.Session, l *slog.Logger) scriptrt.StarDict {
	return scriptrt.StarDict{}
}
