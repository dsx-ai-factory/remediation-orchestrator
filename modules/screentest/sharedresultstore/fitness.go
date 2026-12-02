// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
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

// FitnessDecision is what a workflow keeps of a decision it asked for: the
// kept record's id and verdict, or only the MessageID of a request published
// for a reader to decide.
type FitnessDecision struct {
	RecordID  string
	Verdict   string
	MessageID string
}

// The publication kind of a fitness request and the version of its payload.
const (
	FitnessRequestKind          = "fitness_request"
	FitnessRequestSchemaVersion = "fitness-request/1"
)

// fitnessRequestChangeID gates publishing a request, which schedules a
// different activity than asking the store.
const fitnessRequestChangeID = "screentest_fitness_request_publication"

// FitnessPolicyRef names a kept fitness policy.
type FitnessPolicyRef struct {
	PolicyID      string `json:"fitness_policy_schema_policy_id"`
	PolicyVersion string `json:"fitness_policy_schema_policy_version"`
}

// FitnessRequest asks a reader of the publication destination to send the
// subject to the store's fitness decisions endpoint once for each policy.
// The policies are optional: a request naming none asks for no decision.
// The store validates the subject, so the request has no schema of its own.
type FitnessRequest struct {
	SchemaVersion string             `json:"schema_version"`
	MessageID     string             `json:"message_id"`
	SentAt        string             `json:"sent_at"`
	Policies      []FitnessPolicyRef `json:"fitness_policies,omitempty"`
	Subject       FitnessSubject     `json:"subject"`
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

// DecideFitness asks for a decision on the subject's fitness under the kept
// policy. With the envelope format it publishes a request for a reader to
// decide. Otherwise it asks the store directly.
func (p *Publisher) DecideFitness(ctx workflow.Context, policyID, policyVersion string, subject FitnessSubject) (FitnessDecision, error) {
	config, err := p.configuration(ctx)
	if err != nil {
		return FitnessDecision{}, err
	}
	if !config.Enabled {
		return FitnessDecision{}, ErrNotConfigured
	}
	if p.client == nil {
		return FitnessDecision{}, errors.New("shared result-store fitness decisions require the HTTP module")
	}
	// An execution that recorded the direct request keeps it on replay.
	if config.Config.publicationFormat() == "envelope" &&
		workflow.GetVersion(ctx, fitnessRequestChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion {
		return p.requestFitnessDecisionViaEnvelope(ctx, config, policyID, policyVersion, subject)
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
	// A retry after a lost answer keeps a second decision; the caller keeps the last.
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

// requestFitnessDecisionViaEnvelope publishes a fitness_request document for a
// reader of the envelope destination to decide. Its message_id derives
// from the run, the send time, the policy and the subject, all fixed on
// replay, so a retry repeats it and every other request gets its own.
func (p *Publisher) requestFitnessDecisionViaEnvelope(ctx workflow.Context, config workflowConfig, policyID, policyVersion string, subject FitnessSubject) (FitnessDecision, error) {
	runNamespace, err := uuid.Parse(workflow.GetInfo(ctx).WorkflowExecution.RunID)
	if err != nil || runNamespace == uuid.Nil {
		return FitnessDecision{}, errors.New("a fitness request requires a nonzero workflow run UUID")
	}
	sentAt := workflow.Now(ctx).UTC()
	// The id keeps the full send time; sent_at is in whole seconds.
	idKey := sentAt.Format(time.RFC3339Nano) + "/" + policyID + "@" + policyVersion + "/" + subjectKey(subject.Target)
	request := FitnessRequest{
		SchemaVersion: FitnessRequestSchemaVersion,
		MessageID:     uuid.NewSHA1(runNamespace, []byte("maestro/fitness-request/"+idKey)).String(),
		SentAt:        sentAt.Format(time.RFC3339),
		Policies:      []FitnessPolicyRef{{PolicyID: policyID, PolicyVersion: policyVersion}},
		Subject:       subject,
	}
	document, err := json.Marshal(request)
	if err != nil {
		return FitnessDecision{}, fmt.Errorf("encode the fitness request: %w", err)
	}
	args := publicationArgs(config.Config, FitnessRequestKind, "message_id", nil, nil)
	args.Inline = string(document)
	if _, err = p.publishFn(ctx, args).Get(ctx); err != nil {
		return FitnessDecision{}, fmt.Errorf("publish the fitness request: %w", err)
	}
	return FitnessDecision{MessageID: request.MessageID}, nil
}

// subjectKey names a target by its type and identifiers, in order.
func subjectKey(target v3.Target) string {
	key := target.TargetType
	for _, identifier := range target.TargetIdentifiers {
		key += "/" + identifier.TargetIDType + ":" + identifier.TargetID
	}
	return key
}
