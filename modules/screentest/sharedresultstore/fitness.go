// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/testresultstore/routes"
	v3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

// ErrNotConfigured is returned when a fitness decision is asked for and no
// shared result store is configured to decide it.
var ErrNotConfigured = errors.New("no shared result store is configured; configure the screentest module's shared_result_store_publisher")

// FitnessSubject is the unit a fitness decision judges and the members a
// member requirement judges it by, each a subject in turn.
type FitnessSubject struct {
	Target  v3.Target        `json:"target"`
	Members []FitnessSubject `json:"members,omitempty"`
}

// FitnessDecision is what a workflow keeps of a decision the store kept: the
// record's id and its verdict. The record itself stays in the store.
type FitnessDecision struct {
	RecordID string
	Verdict  string
}

// Configured reports whether the recorded configuration enables the shared
// result store, so a caller can refuse work that needs it before any effect.
func (p *Publisher) Configured(ctx workflow.Context) (bool, error) {
	config, err := p.configuration(ctx)
	if err != nil {
		return false, err
	}
	return config.Enabled, nil
}

// FitnessConfigured reports whether the recorded destination supports the
// synchronous fitness API. Objectstore export alone cannot decide fitness.
func (p *Publisher) FitnessConfigured(ctx workflow.Context) (bool, error) {
	config, err := p.configuration(ctx)
	if err != nil {
		return false, err
	}
	return config.Enabled && config.Config.TransportType() == TransportHTTP, nil
}

// DecideFitness asks the store to decide the subject's fitness under the kept
// policy and keep the decision. The store reads the evidence from the runs it
// holds, so only the policy reference and the subject are sent. The request
// goes through the HTTP module's own activity, which retries a failed
// connection; any answer but a kept decision fails it. The store keeps a
// record per request, so a request retried after its answer was lost keeps a
// second decision. That is harmless, since each decision is a point-in-time
// document, and the caller keeps the last.
func (p *Publisher) DecideFitness(ctx workflow.Context, policyID, policyVersion string, subject FitnessSubject) (FitnessDecision, error) {
	config, err := p.configuration(ctx)
	if err != nil {
		return FitnessDecision{}, err
	}
	if !config.Enabled || config.Config.TransportType() != TransportHTTP {
		return FitnessDecision{}, ErrNotConfigured
	}
	if p.client == nil {
		return FitnessDecision{}, errors.New("shared result-store fitness decisions require the HTTP module")
	}
	endpoint, err := url.JoinPath(config.Config.BaseURL, routes.FitnessDecisionsPath)
	if err != nil {
		return FitnessDecision{}, fmt.Errorf("build shared result-store URL: %w", err)
	}
	var request struct {
		PolicyRef struct {
			PolicyID      string `json:"policy_id"`
			PolicyVersion string `json:"policy_version"`
		} `json:"policy_ref"`
		Subject FitnessSubject `json:"subject"`
	}
	request.PolicyRef.PolicyID, request.PolicyRef.PolicyVersion, request.Subject = policyID, policyVersion, subject
	body, err := json.Marshal(request)
	if err != nil {
		return FitnessDecision{}, fmt.Errorf("encode the fitness decision request: %w", err)
	}
	response, err := p.client.Post(ctx, endpoint, string(body), nil, config.Config.AuthProfile, "application/json", true)
	if err == nil && response == nil {
		err = errors.New("the HTTP module returned no response")
	}
	if err != nil {
		return FitnessDecision{}, fmt.Errorf("ask the shared result store for a fitness decision: %w", err)
	}
	if response.StatusCode != http.StatusCreated {
		var refusal struct {
			Error string `json:"error"`
		}
		message := fmt.Sprintf("shared result store refused the fitness decision with HTTP %d", response.StatusCode)
		if json.Unmarshal([]byte(response.Body), &refusal) == nil && refusal.Error != "" {
			message += ": " + refusal.Error
		}
		return FitnessDecision{}, errors.New(message)
	}
	var kept struct {
		RecordID string `json:"record_id"`
		Verdict  string `json:"fitness_verdict"`
	}
	// a 201 means the store kept the decision, so an answer missing these
	// fields means its response changed shape, not that nothing was kept
	if err = json.Unmarshal([]byte(response.Body), &kept); err != nil || kept.RecordID == "" || kept.Verdict == "" {
		return FitnessDecision{}, errors.New("shared result store kept a fitness decision, but its answer has no record_id or fitness_verdict to read")
	}
	return FitnessDecision{RecordID: kept.RecordID, Verdict: kept.Verdict}, nil
}
