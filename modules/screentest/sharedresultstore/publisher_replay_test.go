// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	taskqueuepb "go.temporal.io/api/taskqueue/v1"
	"go.temporal.io/sdk/converter"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/types/known/durationpb"

	httpmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/http"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/testresultstore/routes"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

func TestPublisherReplaysRecordedConfigurationWithoutLiveHTTP(t *testing.T) {
	const workflowName = "shared-result-store-publication-replay"
	document := scriptrt.NewFile("dispatch.json", "results", "dispatch.json")
	for _, test := range []struct {
		name            string
		recordedEnabled bool
		currentEnabled  bool
		missingClient   bool
		missingProfile  bool
		verifiedRecord  bool
	}{
		{name: "enabled with changed auth allowlist", recordedEnabled: true, currentEnabled: true, verifiedRecord: true},
		{name: "enabled with removed auth profile", recordedEnabled: true, missingProfile: true, verifiedRecord: true},
		{name: "enabled without HTTP module", recordedEnabled: true, missingClient: true, verifiedRecord: true},
		{name: "disabled before enabling publishing", currentEnabled: true, verifiedRecord: true},
		{name: "existing dispatch upload with changed auth policy", recordedEnabled: true, currentEnabled: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &fakeFilePoster{validateAuthProfileURL: func(string, string) error {
				return fmt.Errorf("recorded destination is no longer permitted")
			}}
			var liveClient filePoster = client
			if test.missingClient {
				liveClient = nil
			}
			var current *Config
			if test.currentEnabled {
				config := validConfig()
				config.Format = "raw"
				current = &config
			}
			publisher, err := New(current, liveClient, workertest.NewRecordingWorker())
			if err != nil {
				t.Fatal(err)
			}
			if len(client.urlChecks) != 0 {
				t.Fatalf("publisher construction made %d URL policy checks, want none", len(client.urlChecks))
			}
			client.profileChecks = nil
			client.hasAuthProfile = func(string) bool { return !test.missingProfile }
			client.err = fmt.Errorf("recorded destination is no longer permitted")
			recorded := workflowConfig{}
			if test.recordedEnabled {
				recorded = workflowConfig{Enabled: true, Config: Config{
					BaseURL: "https://recorded.example.com?tenant=recorded", AuthProfile: "recorded-uploader",
				}}
			}
			publication := publishActivityArgs{Kind: "dispatch", Document: document}
			if test.verifiedRecord {
				publication.Kind = "result"
				publication.Identity = &DocumentIdentity{ID: "arbitrary-record-id", ContentHash: receiptContentHash}
			}
			reachedCompletion := false
			replayer := worker.NewWorkflowReplayer()
			replayer.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
				if test.verifiedRecord {
					config, err := publisher.ConfigForExecution(ctx)
					if err != nil {
						return err
					}
					if test.recordedEnabled {
						if config == nil {
							return fmt.Errorf("recorded enabled publication was disabled")
						}
						if config.Format != "" {
							return fmt.Errorf("old history inherited the current publication format %q", config.Format)
						}
						if err := publisher.PublishVerifiedRecordTo(ctx, *config, document, *publication.Identity); err != nil {
							return err
						}
					} else if config != nil {
						return fmt.Errorf("recorded disabled publication was enabled")
					}
				} else if err := publisher.PublishDispatch(ctx, document); err != nil {
					return err
				}
				reachedCompletion = true
				return nil
			}, workflow.RegisterOptions{Name: workflowName})
			if err := replayer.ReplayWorkflowHistory(temporallog.NewStructuredLogger(slogt.New(t)),
				publisherReplayHistory(t, workflowName, recorded, publication)); err != nil {
				t.Fatalf("replay publication: %v", err)
			}
			if !reachedCompletion {
				t.Fatal("replay did not reach completion after the recorded publication")
			}
			if len(client.profileChecks) != 0 || len(client.urlChecks) != 0 || len(client.calls) != 0 {
				t.Fatalf("replay made %d live profile checks, %d URL policy checks and %d HTTP requests", len(client.profileChecks), len(client.urlChecks), len(client.calls))
			}
		})
	}
}

// activityPoster sends Post through an activity, as the HTTP module does, so
// a replay checks the command against the history
type activityPoster struct {
	*fakeFilePoster
}

func (activityPoster) Post(ctx workflow.Context, _, _ string, _ map[string]string, _, _ string, _ bool) (*httpmodule.Response, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: 30 * time.Second})
	var response httpmodule.Response
	if err := workflow.ExecuteActivity(ctx, "http/post").Get(ctx, &response); err != nil {
		return nil, err
	}
	return &response, nil
}

// A history that recorded the direct request under an envelope configuration
// replays it; one that recorded the change replays the publication
func TestDecideFitnessReplaysTheRecordedRequest(t *testing.T) {
	const workflowName = "shared-result-store-fitness-replay"
	recorded := workflowConfig{Enabled: true, Config: Config{
		BaseURL: "https://recorded.example.com/documents", AuthProfile: "recorded-uploader", Format: "envelope",
	}}
	for _, test := range []struct {
		name      string
		published bool
		want      func(FitnessDecision) bool
	}{
		{name: "direct request recorded before the change", want: func(d FitnessDecision) bool {
			return d == FitnessDecision{RecordID: "fdr-1", Verdict: "FIT"}
		}},
		{name: "publication recorded after the change", published: true, want: func(d FitnessDecision) bool {
			return d.MessageID != "" && d.RecordID == "" && d.Verdict == ""
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := validConfig()
			publisher, err := New(&config, activityPoster{&fakeFilePoster{}}, workertest.NewRecordingWorker())
			if err != nil {
				t.Fatal(err)
			}
			var decision FitnessDecision
			reachedCompletion := false
			replayer := worker.NewWorkflowReplayer()
			replayer.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
				var err error
				if decision, err = publisher.DecideFitness(ctx, testSender, testMessage, "domain.screen", "v1", testDomainSubject); err != nil {
					return err
				}
				reachedCompletion = true
				return nil
			}, workflow.RegisterOptions{Name: workflowName})
			if err := replayer.ReplayWorkflowHistory(temporallog.NewStructuredLogger(slogt.New(t)),
				fitnessReplayHistory(t, workflowName, recorded, test.published)); err != nil {
				t.Fatalf("replay fitness decision: %v", err)
			}
			if !reachedCompletion || !test.want(decision) {
				t.Fatalf("replay completed = %t with decision %+v", reachedCompletion, decision)
			}
		})
	}
}

// fitnessReplayHistory is one DecideFitness call: the recorded configuration,
// then the HTTP activity or, after the change marker, the publication activity
func fitnessReplayHistory(t *testing.T, workflowName string, recorded workflowConfig, published bool) *historypb.History {
	t.Helper()
	const taskQueue = "shared-result-store-replay"
	h := &publisherHistory{t: t}
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_STARTED,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionStartedEventAttributes{WorkflowExecutionStartedEventAttributes: &historypb.WorkflowExecutionStartedEventAttributes{
			WorkflowType: &commonpb.WorkflowType{Name: workflowName}, TaskQueue: &taskqueuepb.TaskQueue{Name: taskQueue},
			OriginalExecutionRunId: eventTestRunID, FirstExecutionRunId: eventTestRunID,
		}},
	})
	completed := h.task()
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_MARKER_RECORDED,
		Attributes: &historypb.HistoryEvent_MarkerRecordedEventAttributes{MarkerRecordedEventAttributes: &historypb.MarkerRecordedEventAttributes{
			MarkerName: "SideEffect", WorkflowTaskCompletedEventId: completed,
			Details: map[string]*commonpb.Payloads{"side-effect-id": h.payloads(int64(1)), "data": h.payloads(recorded)},
		}},
	})
	activityType, result := "http/post", any(httpmodule.Response{StatusCode: http.StatusCreated, Body: `{"record_id":"fdr-1","fitness_verdict":"FIT"}`})
	if published {
		h.add(&historypb.HistoryEvent{
			EventType: enumspb.EVENT_TYPE_MARKER_RECORDED,
			Attributes: &historypb.HistoryEvent_MarkerRecordedEventAttributes{MarkerRecordedEventAttributes: &historypb.MarkerRecordedEventAttributes{
				MarkerName: "Version", WorkflowTaskCompletedEventId: completed,
				Details: map[string]*commonpb.Payloads{"change-id": h.payloads(subjectEventChangeID), "version": h.payloads(workflow.Version(1))},
			}},
		})
		// GetVersion records the change in a search attribute after its marker
		h.add(&historypb.HistoryEvent{
			EventType: enumspb.EVENT_TYPE_UPSERT_WORKFLOW_SEARCH_ATTRIBUTES,
			Attributes: &historypb.HistoryEvent_UpsertWorkflowSearchAttributesEventAttributes{UpsertWorkflowSearchAttributesEventAttributes: &historypb.UpsertWorkflowSearchAttributesEventAttributes{
				WorkflowTaskCompletedEventId: completed,
				SearchAttributes: &commonpb.SearchAttributes{IndexedFields: map[string]*commonpb.Payload{
					"TemporalChangeVersion": h.payloads([]string{subjectEventChangeID + "-1"}).Payloads[0],
				}},
			}},
		})
		activityType, result = "screentest/publish_shared_result_store", struct{}{}
	}
	scheduled := h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED,
		Attributes: &historypb.HistoryEvent_ActivityTaskScheduledEventAttributes{ActivityTaskScheduledEventAttributes: &historypb.ActivityTaskScheduledEventAttributes{
			ActivityId: strconv.Itoa(len(h.events) + 1), ActivityType: &commonpb.ActivityType{Name: activityType},
			TaskQueue: &taskqueuepb.TaskQueue{Name: taskQueue}, WorkflowTaskCompletedEventId: completed,
			StartToCloseTimeout: durationpb.New(30 * time.Second), ScheduleToCloseTimeout: durationpb.New(30 * time.Second),
		}},
	})
	started := h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_STARTED,
		Attributes: &historypb.HistoryEvent_ActivityTaskStartedEventAttributes{ActivityTaskStartedEventAttributes: &historypb.ActivityTaskStartedEventAttributes{
			ScheduledEventId: scheduled,
		}},
	})
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_COMPLETED,
		Attributes: &historypb.HistoryEvent_ActivityTaskCompletedEventAttributes{ActivityTaskCompletedEventAttributes: &historypb.ActivityTaskCompletedEventAttributes{
			ScheduledEventId: scheduled, StartedEventId: started, Result: h.payloads(result),
		}},
	})
	completed = h.task()
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionCompletedEventAttributes{WorkflowExecutionCompletedEventAttributes: &historypb.WorkflowExecutionCompletedEventAttributes{
			WorkflowTaskCompletedEventId: completed,
		}},
	})
	return &historypb.History{Events: h.events}
}

func publisherReplayHistory(t *testing.T, workflowName string, recorded workflowConfig, publication publishActivityArgs) *historypb.History {
	t.Helper()
	const taskQueue = "shared-result-store-replay"
	h := &publisherHistory{t: t}
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_STARTED,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionStartedEventAttributes{WorkflowExecutionStartedEventAttributes: &historypb.WorkflowExecutionStartedEventAttributes{
			WorkflowType: &commonpb.WorkflowType{Name: workflowName}, TaskQueue: &taskqueuepb.TaskQueue{Name: taskQueue},
		}},
	})
	completed := h.task()
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_MARKER_RECORDED,
		Attributes: &historypb.HistoryEvent_MarkerRecordedEventAttributes{MarkerRecordedEventAttributes: &historypb.MarkerRecordedEventAttributes{
			MarkerName: "SideEffect", WorkflowTaskCompletedEventId: completed,
			Details: map[string]*commonpb.Payloads{"side-effect-id": h.payloads(int64(1)), "data": h.payloads(recorded)},
		}},
	})
	if recorded.Enabled {
		// Preserve the original activity payload, including its old path field.
		path := routes.DispatchesPath
		if publication.Kind == "result" {
			path = routes.RecordsPath
		}
		endpoint, err := url.JoinPath(recorded.Config.BaseURL, path)
		if err != nil {
			t.Fatal(err)
		}
		oldPublication := map[string]any{
			"url": endpoint, "path": path, "auth_profile": recorded.Config.AuthProfile,
			"document": publication.Document,
		}
		if publication.Identity != nil {
			oldPublication["identity"] = publication.Identity
		}

		scheduled := h.add(&historypb.HistoryEvent{
			EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED,
			Attributes: &historypb.HistoryEvent_ActivityTaskScheduledEventAttributes{ActivityTaskScheduledEventAttributes: &historypb.ActivityTaskScheduledEventAttributes{
				ActivityId: strconv.Itoa(len(h.events) + 1), ActivityType: &commonpb.ActivityType{Name: "screentest/publish_shared_result_store"},
				TaskQueue: &taskqueuepb.TaskQueue{Name: taskQueue}, WorkflowTaskCompletedEventId: completed,
				StartToCloseTimeout: durationpb.New(30 * time.Second), ScheduleToCloseTimeout: durationpb.New(30 * time.Second),
				Input: h.payloads(oldPublication),
			}},
		})
		started := h.add(&historypb.HistoryEvent{
			EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_STARTED,
			Attributes: &historypb.HistoryEvent_ActivityTaskStartedEventAttributes{ActivityTaskStartedEventAttributes: &historypb.ActivityTaskStartedEventAttributes{
				ScheduledEventId: scheduled,
			}},
		})
		h.add(&historypb.HistoryEvent{
			EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_COMPLETED,
			Attributes: &historypb.HistoryEvent_ActivityTaskCompletedEventAttributes{ActivityTaskCompletedEventAttributes: &historypb.ActivityTaskCompletedEventAttributes{
				ScheduledEventId: scheduled, StartedEventId: started, Result: h.payloads(struct{}{}),
			}},
		})
		completed = h.task()
	}
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionCompletedEventAttributes{WorkflowExecutionCompletedEventAttributes: &historypb.WorkflowExecutionCompletedEventAttributes{
			WorkflowTaskCompletedEventId: completed,
		}},
	})
	return &historypb.History{Events: h.events}
}

type publisherHistory struct {
	t      *testing.T
	events []*historypb.HistoryEvent
}

func (h *publisherHistory) payloads(values ...any) *commonpb.Payloads {
	h.t.Helper()
	payloads, err := converter.GetDefaultDataConverter().ToPayloads(values...)
	if err != nil {
		h.t.Fatal(err)
	}
	return payloads
}

func (h *publisherHistory) add(event *historypb.HistoryEvent) int64 {
	event.EventId = int64(len(h.events) + 1)
	h.events = append(h.events, event)
	return event.EventId
}

func (h *publisherHistory) task() int64 {
	scheduled := h.add(&historypb.HistoryEvent{
		EventType:  enumspb.EVENT_TYPE_WORKFLOW_TASK_SCHEDULED,
		Attributes: &historypb.HistoryEvent_WorkflowTaskScheduledEventAttributes{WorkflowTaskScheduledEventAttributes: &historypb.WorkflowTaskScheduledEventAttributes{}},
	})
	started := h.add(&historypb.HistoryEvent{EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_STARTED})
	return h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED,
		Attributes: &historypb.HistoryEvent_WorkflowTaskCompletedEventAttributes{WorkflowTaskCompletedEventAttributes: &historypb.WorkflowTaskCompletedEventAttributes{
			ScheduledEventId: scheduled, StartedEventId: started,
		}},
	})
}
