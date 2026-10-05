// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package agent

const (
	MetricAgentChoiceMadeTotal             = "agent_choice_made_total"
	MetricAgentIterationsToChoiceHistogram = "agent_iterations_to_choice"
	MetricAgentIterationErrorsTotal        = "agent_iteration_errors_total"
	MetricAgentMaxIterationsReachedTotal   = "agent_max_iterations_reached_total"
	MetricAgentExternalFailuresTotal       = "agent_external_failures_total"
)

func defineMetrics(mod *Module) {
	if mod.metrics == nil {
		return
	}

	mod.metrics.DefineIntCounter(
		MetricAgentChoiceMadeTotal,
		"Total number of choices made by agents, labeled by the choice made",
	)

	mod.metrics.DefineFloatHistogram(
		MetricAgentIterationsToChoiceHistogram,
		"Distribution of the number of iterations required for agents to reach a choice",
		[]float64{1, 2, 3, 5, 10, 15, 20, 25, 30, 50},
	)

	mod.metrics.DefineIntCounter(
		MetricAgentIterationErrorsTotal,
		"Total number of errors encountered during agent iterations, labeled by error type",
	)

	mod.metrics.DefineIntCounter(
		MetricAgentMaxIterationsReachedTotal,
		"Total number of times agents reached the maximum iteration limit without making a choice",
	)

	mod.metrics.DefineIntCounter(
		MetricAgentExternalFailuresTotal,
		"Total number of external workflow failures (timeouts, cancellations) caught by parent workflow",
	)
}
