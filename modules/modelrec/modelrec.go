// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package modelRec downloads validation logs from objectstore and compiles the error messages to a singular string that gets sent to an LLM.
// modelRec takes in a prompt that users can set to get back results they want based on the parsed validation logs.
package modelrec

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/objectstore"

	"go.temporal.io/sdk/workflow"
)

// ModuleConfig for LLM Recommendation service
type ModuleConfig struct {
	Prompt string `toml:"prompt"`

	LLMCapability string `toml:"llm_capability"`
	LLMModel      string `toml:"llm_model"`

	LLMModuleName string `toml:"llm_module_name"`
}

// Validate implements the modules.ModuleConfig interface.
func (mc ModuleConfig) Validate() error {
	if mc.Prompt == "" {
		return fmt.Errorf("prompt is required")
	}
	return nil
}

// Module ties LLM recommendation + storage
type Module struct {
	cfg                  *ModuleConfig
	llm                  *llm.Module
	objectstoreModule    *objectstore.Module
	pgxpool              *pgxpool.Pool
	getRecommendationsFn temporalutil.ExecuteActivityFunc[getRecommendationsArgs, getRecommendationsResult]
}

// NewModule creates and returns a new LLM recommendation module.
func NewModule(mc *ModuleConfig, llmModule *llm.Module, objectstoreModule *objectstore.Module, pgxpool *pgxpool.Pool, w worker.Worker) (*Module, error) {
	m := &Module{
		cfg:               mc,
		llm:               llmModule,
		objectstoreModule: objectstoreModule,
		pgxpool:           pgxpool,
	}

	getRecommendationsActivityTimeout := temporalutil.Timeout{
		StartToClose:    5 * time.Minute,
		ScheduleToClose: 10 * time.Minute,
	}

	m.getRecommendationsFn = temporalutil.RegisterActivity(w, "modelrec", "get_recommendations", m.getRecommendationsActivity, getRecommendationsActivityTimeout)
	return m, nil
}

// Doc is required to implement the scriptrt.Module interface.
func (m *Module) Doc() string {
	return "This module provides modelRec-based analysis capabilities."
}

func (m *Module) ToStarDict(s *scriptrt.Session, l *slog.Logger) scriptrt.StarDict {
	return scriptrt.StarDict{
		"generate_llm_recommendation": scriptrt.MakeStarFn(
			"Generate an LLM-based recommendation using validation logs and prompt.",
			[]scriptrt.Param{
				{Name: "path", Doc: "The objectstore path to the tarball log file."},
			},
			[]scriptrt.Return{
				{Name: "result", Doc: "Generated output."},
			},
			func(wctx workflow.Context, objectstorePath string) (string, error) {
				future := m.getRecommendationsFn(wctx, getRecommendationsArgs{ObjectstorePath: objectstorePath})
				res, err := future.Get(wctx)
				if err != nil {
					return "", fmt.Errorf("Get Recommendation failed: %w", err)
				}
				return res.Result, nil
			},
		),
	}
}

type (
	getRecommendationsArgs struct {
		ObjectstorePath string
	}
	getRecommendationsResult struct {
		Result string
	}
)

// Orchestration for downloading the file, processing, and calling the LLM module to summarize logs
func (m *Module) getRecommendationsActivity(ctx context.Context, args getRecommendationsArgs) (*getRecommendationsResult, error) {
	localArchive, err := m.objectstoreModule.DownloadFile(ctx, args.ObjectstorePath)
	if err != nil {
		return nil, err
	}
	summary, err := processArchive(ctx, localArchive)
	if err != nil {
		return nil, err
	}
	res, model, err := m.callLLM(ctx, summary)
	if err != nil {
		return nil, err
	}
	if err := m.storeRecommendation(ctx, args.ObjectstorePath, m.cfg.Prompt, model, res); err != nil {
		return nil, fmt.Errorf("failed to store recommendation in database: %w", err)
	}
	return &getRecommendationsResult{Result: res}, nil
}

func (m *Module) callLLM(ctx context.Context, logs string) (string, string, error) {
	prompt := fmt.Sprintf(m.cfg.Prompt, logs)
	resp, err := m.llm.Chat(ctx, llm.ChatArgs{
		Messages: []llm.Message{
			{Role: "user", Content: prompt},
		},
		CallerName: "modelrec.getRecommendations",
		Capability: m.cfg.LLMCapability,
		Model:      m.cfg.LLMModel,
	})
	if err != nil {
		return "", "", fmt.Errorf("LLM chat failed: %w", err)
	}
	return resp.Response, resp.Model, nil
}

// storeRecommendation stores the LLM recommendation results in the database
func (m *Module) storeRecommendation(ctx context.Context, filepath, prompt, modelName, summary string) error {
	query := `
        INSERT INTO model_recommendations (filepath, prompt, model_name, llm_summary)
        VALUES ($1, $2, $3, $4)`

	_, err := m.pgxpool.Exec(ctx, query, filepath, prompt, modelName, summary)
	if err != nil {
		return fmt.Errorf("failed to store recommendation: %w", err)
	}

	return nil
}
