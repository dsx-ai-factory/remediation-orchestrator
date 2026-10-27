// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package routes defines the test result store HTTP collection paths shared by
// servers and clients.
package routes

const (
	// RecordsPath is the collection records are posted to and read from.
	RecordsPath = "/api/v1/test-dispatch-results/records"

	// DispatchesPath is the collection dispatch messages are posted to and read from.
	DispatchesPath = "/api/v1/test-dispatch-results/dispatches"

	// PoliciesPath is the collection policies are posted to and read from.
	PoliciesPath = "/api/v1/test-dispatch-results/policies"

	// FitnessDecisionsPath is where fitness decisions are asked for.
	FitnessDecisionsPath = "/api/v1/test-dispatch-results/fitness-decisions"
)
