// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package patterns

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// Wait blocks until the event source fires, with an optional timeout.
// Returns the resolved value on success, nil on timeout.
func Wait(ctx workflow.Context, scenario string, eventSource EventSourceProvider, timeout ...time.Duration) Expression {
	conditionals := []*Conditional{
		{When: NewConstant(eventSource), Then: ExpressionFunc(func(_ workflow.Context, p *Precursor) (any, error) {
			return p.Value, nil
		})},
	}

	if len(timeout) > 0 && timeout[0] > 0 {
		conditionals = append(conditionals, &Conditional{
			When: NewConstant(Timeout(timeout[0])),
			Then: NewConstant(nil),
		})
	}

	return Select(ctx, conditionals, &Options{Scenario: scenario})
}

func (m *Module) waitAttrs(s *scriptrt.Session, _ *slog.Logger) scriptrt.StarDict {
	return scriptrt.StarDict{
		"wait": scriptrt.MakeStarFn(
			"Wait for a single event source to fire, with an optional timeout. Returns the resolved value on success, None on timeout. Sugar over patterns.select().",
			[]scriptrt.Param{
				{Name: "scenario", Doc: "A title for the wait scenario, used for identification in logs and traces."},
				{Name: "event_source", Doc: "An event source to wait on (e.g. from patterns.spawn(), interact.form(), wi.case_jql())."},
				{Name: "timeout", Doc: "Optional timeout duration (e.g. \"30s\", \"5m\"). Returns None if the timeout fires before the event source.", Optional: true, Default: ""},
			},
			[]scriptrt.Return{
				{Name: "value", Doc: "The resolved value from the event source, or None on timeout."},
			},
			func(t *starlark.Thread, scenario string, eventSource any, timeout string) (any, error) {
				ctx, ok := scriptrt.TemporalWorkflowContextFromThread(t)
				if !ok {
					return nil, errors.New("cannot call wait from outside temporal workflow")
				}

				source, ok := eventSource.(EventSourceProvider)
				if !ok {
					expr, err := StarExpression(t, s.Runtime(), eventSource)
					if err != nil {
						return nil, fmt.Errorf("wait requires an event source: %w", err)
					}
					resolved, err := expr.Value(ctx, PrecursorFromThread(t))
					if err != nil {
						return nil, err
					}
					source, ok = resolved.(EventSourceProvider)
					if !ok {
						return nil, fmt.Errorf("wait requires an event source, got %T", resolved)
					}
				}

				var d []time.Duration
				if timeout != "" {
					parsed, err := time.ParseDuration(timeout)
					if err != nil {
						return nil, fmt.Errorf("invalid timeout duration %q: %w", timeout, err)
					}
					d = append(d, parsed)
				}

				return Wait(ctx, scenario, source, d...).Value(ctx, PrecursorFromThread(t))
			}),
	}
}
