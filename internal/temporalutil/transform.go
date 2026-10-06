// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalutil

import (
	"context"
	"fmt"
	"strings"
	"text/template"

	"github.com/Masterminds/sprig/v3"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

type TemplateDataProvider interface {
	TemplateData(ctx context.Context) (any, error)
}

type ExecuteTransformActivityFunc[T any] ExecuteActivityFunc[TransformArgs[T], TransformResult]

type (
	TransformArgs[T any] struct {
		Data     T
		Template string
	}

	TransformResult struct {
		Text string
	}
)

// RegisterTransformActivity registers an activity that will perform a Go template transform over the data object provided.
// If the data object implements TemplateDataProvider, then that will be called and the resulting object will be transformed.
func RegisterTransformActivity[T any](w worker.Worker, moduleName, activityName string, timeout Timeout) ExecuteTransformActivityFunc[T] {
	funcs := sprig.TxtFuncMap()
	// Workflow templates must not read secrets from the worker's environment.
	delete(funcs, "env")
	delete(funcs, "expandenv")
	return ExecuteTransformActivityFunc[T](RegisterActivity(w, moduleName, activityName, func(ctx context.Context, args TransformArgs[T]) (*TransformResult, error) {
		tmpl, err := template.New("transform").Funcs(funcs).Parse(args.Template)
		if err != nil {
			return nil, err
		}

		var data any = args.Data
		if td, ok := any(data).(TemplateDataProvider); ok {
			data, err = td.TemplateData(ctx)
			if err != nil {
				return nil, fmt.Errorf("could not get custom template data: %w", err)
			}
		}

		var sb strings.Builder
		if err = tmpl.Execute(&sb, data); err != nil {
			return nil, err
		}

		return &TransformResult{
			Text: sb.String(),
		}, nil
	}, timeout))
}
