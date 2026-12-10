// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/workflow"

	v3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

// The publication kind of a process subject event and the version of its payload.
const (
	ProcessSubjectEventKind          = "process_subject_event"
	ProcessSubjectEventSchemaVersion = "process-subject-event/1"
)

// ProcessStatusFinished says the process is done with the subject.
const ProcessStatusFinished = "FINISHED"

// subjectEventChangeID gates publishing an event, which schedules a different
// activity than asking the store.
const subjectEventChangeID = "screentest_process_subject_event_publication"

// EventProcess names the process an event reports on: who sent it, the
// registered pipeline it runs as, and the phase the subject is in.
type EventProcess struct {
	Sender         string `json:"sender"`
	ScriptName     string `json:"script_name"`
	EntrypointName string `json:"entrypoint_name"`
	Phase          string `json:"phase,omitempty"`
}

// FitnessPolicyRef names a kept fitness policy.
type FitnessPolicyRef struct {
	PolicyID      string `json:"fitness_policy_schema_policy_id"`
	PolicyVersion string `json:"fitness_policy_schema_policy_version"`
}

// ProcessSubjectEvent tells a reader of the publication destination where a
// subject stands in a process. The policies are optional: for each one named,
// the reader sends the subject to the store's fitness decisions endpoint, and
// an event naming none only reports the status. The store validates the
// subject, so the event has no schema of its own.
type ProcessSubjectEvent struct {
	SchemaVersion string             `json:"schema_version"`
	MessageID     string             `json:"message_id"`
	SentAt        string             `json:"sent_at"`
	Process       EventProcess       `json:"process"`
	Status        string             `json:"status"`
	Policies      []FitnessPolicyRef `json:"fitness_policies,omitempty"`
	Subject       FitnessSubject     `json:"subject"`
}

// publishSubjectEvent publishes a process_subject_event document to the
// envelope destination and returns its message_id. The id derives from the
// run, the send time, the policies and the subject, all fixed on replay, so a
// retry repeats it and every other event gets its own. The run is the
// original one, which a reset keeps: a reset run replaying a publication it
// inherited then returns the id that was published.
func (p *Publisher) publishSubjectEvent(ctx workflow.Context, config workflowConfig, process EventProcess, status string, policies []FitnessPolicyRef, subject FitnessSubject) (string, error) {
	if strings.TrimSpace(process.Sender) == "" {
		return "", errors.New("a process subject event names no sender")
	}
	runNamespace, err := uuid.Parse(workflow.GetInfo(ctx).OriginalRunID)
	if err != nil || runNamespace == uuid.Nil {
		return "", errors.New("a process subject event requires a nonzero workflow run UUID")
	}
	sentAt := workflow.Now(ctx).UTC().Format(time.RFC3339Nano)
	idKey := sentAt
	for _, policy := range policies {
		idKey += "/" + policy.PolicyID + "@" + policy.PolicyVersion
	}
	idKey += "/" + subjectKey(subject.Target)
	event := ProcessSubjectEvent{
		SchemaVersion: ProcessSubjectEventSchemaVersion,
		MessageID:     uuid.NewSHA1(runNamespace, []byte("maestro/process-subject-event/"+idKey)).String(),
		SentAt:        sentAt,
		Process:       process,
		Status:        status,
		Policies:      policies,
		Subject:       subject,
	}
	document, err := json.Marshal(event)
	if err != nil {
		return "", fmt.Errorf("encode the process subject event: %w", err)
	}
	args := publicationArgs(config.Config, ProcessSubjectEventKind, "message_id", nil, nil)
	args.Inline = string(document)
	if _, err = p.publishFn(ctx, args).Get(ctx); err != nil {
		return "", fmt.Errorf("publish the process subject event: %w", err)
	}
	return event.MessageID, nil
}

// subjectKey names a target by its type and identifiers, in order.
func subjectKey(target v3.Target) string {
	key := target.TargetType
	for _, identifier := range target.TargetIdentifiers {
		key += "/" + identifier.TargetIDType + ":" + identifier.TargetID
	}
	return key
}
