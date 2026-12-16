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

// The publication kind of a subject event and the version of its payload.
const (
	SubjectEventKind          = "subject_event"
	SubjectEventSchemaVersion = "subject-event/1"
)

// SubjectStatusCompleted says the sender's pipeline is done with the subject.
const SubjectStatusCompleted = "COMPLETED"

// subjectEventChangeID gates publishing an event, which schedules a different
// activity than asking the store.
const subjectEventChangeID = "screentest_subject_event_publication"

// EventSender names who sent an event by its t4 and t3, and a pipeline by the
// script and entrypoint it is registered as.
type EventSender struct {
	T4             string `json:"t4"`
	T3             string `json:"t3"`
	ScriptName     string `json:"script_name,omitempty"`
	EntrypointName string `json:"entrypoint_name,omitempty"`
}

// FitnessPolicyRef names a kept fitness policy.
type FitnessPolicyRef struct {
	PolicyID      string `json:"fitness_policy_schema_policy_id"`
	PolicyVersion string `json:"fitness_policy_schema_policy_version"`
}

// SubjectEvent tells a reader of the publication destination the status of a
// subject and who reports it. The message is free text for the reader. The
// policies are optional: for each one named, the reader sends the subject to
// the store's fitness decisions endpoint, and an event naming none only
// reports the status. The store validates the subject, so the event has no
// schema of its own.
type SubjectEvent struct {
	SchemaVersion string             `json:"schema_version"`
	MessageID     string             `json:"message_id"`
	SentAt        string             `json:"sent_at"`
	Sender        EventSender        `json:"sender"`
	Status        string             `json:"status"`
	Message       string             `json:"message"`
	Policies      []FitnessPolicyRef `json:"fitness_policies,omitempty"`
	Subject       FitnessSubject     `json:"subject"`
}

// publishSubjectEvent publishes a subject_event document to the
// envelope destination and returns its message_id. The id derives from the
// run, the send time, the message, the status, the policies and the subject,
// all fixed on replay, so a retry repeats it and every other event gets its
// own. The run is the original one, which a reset keeps: a reset run
// replaying a publication it inherited then returns the id that was published.
func (p *Publisher) publishSubjectEvent(ctx workflow.Context, config workflowConfig, sender EventSender, status, message string, policies []FitnessPolicyRef, subject FitnessSubject) (string, error) {
	if strings.TrimSpace(sender.T4) == "" || strings.TrimSpace(sender.T3) == "" {
		return "", errors.New("a subject event requires the t4 and the t3 of its sender")
	}
	workflowRunUUID, err := uuid.Parse(workflow.GetInfo(ctx).OriginalRunID)
	if err != nil || workflowRunUUID == uuid.Nil {
		return "", errors.New("a subject event requires a nonzero workflow run UUID")
	}
	sentAt := workflow.Now(ctx).UTC().Format(time.RFC3339Nano)
	idKey := sentAt + "/" + message + "/" + status
	for _, policy := range policies {
		idKey += "/" + policy.PolicyID + "@" + policy.PolicyVersion
	}
	idKey += "/" + subjectKey(subject.Target)
	event := SubjectEvent{
		SchemaVersion: SubjectEventSchemaVersion,
		MessageID:     uuid.NewSHA1(workflowRunUUID, []byte("maestro/subject-event/"+idKey)).String(),
		SentAt:        sentAt,
		Sender:        sender,
		Status:        status,
		Message:       message,
		Policies:      policies,
		Subject:       subject,
	}
	document, err := json.Marshal(event)
	if err != nil {
		return "", fmt.Errorf("encode the subject event: %w", err)
	}
	args := publicationArgs(config.Config, SubjectEventKind, "message_id", nil, nil)
	args.Inline = string(document)
	if _, err = p.publishFn(ctx, args).Get(ctx); err != nil {
		return "", fmt.Errorf("publish the subject event: %w", err)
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
