// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalcodec_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"
	"github.com/neilotoole/slogt"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalcodec"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalstorage"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
)

func compressedWorkflow(ctx workflow.Context, input string) (string, error) {
	if checkErr := workflow.SetQueryHandler(ctx, "data", func() (string, error) { return input, nil }); checkErr != nil {
		return "", checkErr
	}
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
	var output string
	err := workflow.ExecuteActivity(ctx, compressedActivity, input, 7).Get(ctx, &output)
	return output, err
}

func compressedActivity(_ context.Context, input string, _ int) (string, error) { return input, nil }

// Compression must let oversized activity payloads complete against a real server.
// Disabling new compression must not break access to existing results or queries.
func TestLargePayloadHistoryAndQuery(t *testing.T) {
	instance := temporaltest.GetSharedTemporal(t, func(o *client.Options) { o.DataConverter = temporalcodec.NewDataConverter(true) })
	c := instance.GetClient()
	w := worker.New(c, t.Name(), worker.Options{})
	w.RegisterWorkflow(compressedWorkflow)
	w.RegisterActivity(compressedActivity)
	if checkErr := w.Start(); checkErr != nil {
		t.Fatal(checkErr)
	}
	t.Cleanup(w.Stop)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	want := strings.Repeat("x", 3*1024*1024)
	run, err := c.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: t.Name(), TaskQueue: t.Name()}, compressedWorkflow, want)
	if err != nil {
		t.Fatal(err)
	}
	var got string
	if checkErr := run.Get(ctx, &got); checkErr != nil {
		t.Fatal(checkErr)
	}
	if got != want {
		t.Fatal("activity/workflow result differs")
	}

	reader, err := client.Dial(client.Options{HostPort: instance.GetAddress(), Namespace: instance.GetNamespace(), DataConverter: temporalcodec.NewDataConverter(false)})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	query, err := reader.QueryWorkflow(ctx, run.GetID(), run.GetRunID(), "data")
	if err != nil {
		t.Fatal(err)
	}
	var queryResult string
	if checkErr := query.Get(&queryResult); checkErr != nil {
		t.Fatal(checkErr)
	}
	if queryResult != want {
		t.Fatal("query result differs")
	}
	var disabledResult string
	if checkErr := reader.GetWorkflow(ctx, run.GetID(), run.GetRunID()).Get(ctx, &disabledResult); checkErr != nil {
		t.Fatal(checkErr)
	}
	if disabledResult != want {
		t.Fatal("disabled-writes client cannot read result")
	}

	iter := reader.GetWorkflowHistory(ctx, run.GetID(), run.GetRunID(), false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	sawInput, sawResult := false, false
	for iter.HasNext() {
		event, nextErr := iter.Next()
		if nextErr != nil {
			t.Fatal(nextErr)
		}
		if attrs := event.GetActivityTaskScheduledEventAttributes(); attrs != nil {
			p := attrs.Input.Payloads
			if string(p[0].Metadata[converter.MetadataEncoding]) != "binary/zlib" || string(p[1].Metadata[converter.MetadataEncoding]) != "json/plain" {
				t.Fatal("expected mixed compressed/plain activity inputs")
			}
			if proto.Size(attrs.Input) >= 2*1024*1024 {
				t.Fatal("activity input exceeds limit")
			}
			sawInput = true
		}
		if attrs := event.GetActivityTaskCompletedEventAttributes(); attrs != nil {
			if string(attrs.Result.Payloads[0].Metadata[converter.MetadataEncoding]) != "binary/zlib" {
				t.Fatal("activity result was not compressed")
			}
			sawResult = true
		}
	}
	if !sawInput || !sawResult {
		t.Fatal("missing activity history")
	}
}

// Checks the offloading decision with real Temporal and fake S3: compressible
// input stays inline without S3 writes; input still oversized after compression
// becomes a reference. Both stored representations must fit Temporal's limit.
func TestExternalStorageAfterCompression(t *testing.T) {
	const serverPayloadLimit = 2 * 1024 * 1024
	fixture := newExternalStorageTestFixture(t)
	for _, tc := range []struct {
		name, value  string
		wantExternal bool
	}{
		{name: "compressible", value: strings.Repeat("x", 3*1024*1024), wantExternal: false},
		{name: "incompressible", value: incompressibleTestPayload(t), wantExternal: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			putsBefore := fixture.s3PUTs.Load()
			// Ensure the offloading case cannot fit in Temporal even after compression.
			compressed, err := temporalcodec.NewDataConverter(true).ToPayload(tc.value)
			if err != nil {
				t.Fatalf("compress fixture: %v", err)
			}
			if tc.wantExternal && proto.Size(compressed) <= serverPayloadLimit {
				t.Fatal("fixture is not oversized after compression")
			}
			run := fixture.completeWorkflow(t, ctx, tc.value)
			_, rawResult := fixture.rawActivityHistory(t, ctx, run)
			t.Run("history stores the expected payload representation", func(t *testing.T) {
				external := string(rawResult.Metadata[converter.MetadataMessageType]) == temporalstorage.ReferenceMessageType
				if external != tc.wantExternal {
					t.Errorf("activity result external = %v, want %v", external, tc.wantExternal)
				}
				if size := proto.Size(rawResult); size >= serverPayloadLimit {
					t.Errorf("stored activity result size = %d bytes, want less than %d", size, serverPayloadLimit)
				}
			})
			t.Run("S3 writes occur only when offloading is needed", func(t *testing.T) {
				writes := fixture.s3PUTs.Load() - putsBefore
				if wrote := writes > 0; wrote != tc.wantExternal {
					t.Fatalf("S3 PUT count = %d, want writes = %v", writes, tc.wantExternal)
				}
			})
		})
	}
}

// Checks that offloaded payloads can be read through workflow results, read-only
// results and queries, hydrated history, native replay, and the UI codec endpoint.
func TestExternalPayloadRetrieval(t *testing.T) {
	fixture := newExternalStorageTestFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	want := incompressibleTestPayload(t)
	run := fixture.completeWorkflow(t, ctx, want)
	rawHistory, rawResult := fixture.rawActivityHistory(t, ctx, run)
	if got := string(rawResult.Metadata[converter.MetadataMessageType]); got != temporalstorage.ReferenceMessageType {
		t.Fatalf("fixture activity result message type = %q, want %q", got, temporalstorage.ReferenceMessageType)
	}
	checkPayloadRetrieval(t, ctx, fixture, run, rawHistory, rawResult, want)
}

// Preserves the same retrieval coverage for compressed inline payloads, including
// read-only clients, history, replay, and UI decoding, without any S3 writes.
func TestInlinePayloadRetrieval(t *testing.T) {
	fixture := newExternalStorageTestFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	want := strings.Repeat("x", 3*1024*1024)
	run := fixture.completeWorkflow(t, ctx, want)
	rawHistory, rawResult := fixture.rawActivityHistory(t, ctx, run)
	if string(rawResult.Metadata[converter.MetadataMessageType]) == temporalstorage.ReferenceMessageType {
		t.Fatal("fixture activity result is an external reference, want inline payload")
	}
	checkPayloadRetrieval(t, ctx, fixture, run, rawHistory, rawResult, want)
	if writes := fixture.s3PUTs.Load(); writes != 0 {
		t.Fatalf("inline payload retrieval produced %d S3 PUTs, want 0", writes)
	}
}

// Runs the same named round-trip checks for an already completed workflow.
// Storage representation is checked by the caller; these checks have no mode flag.
func checkPayloadRetrieval(t *testing.T, ctx context.Context, fixture *externalStorageTestFixture, run client.WorkflowRun, rawHistory *historypb.History, rawResult *commonpb.Payload, want string) {
	t.Helper()
	// Check the writing client as well as the read-only clients below.
	if !t.Run("workflow returns original payload", func(t *testing.T) {
		var got string
		if err := run.Get(ctx, &got); err != nil {
			t.Fatalf("get workflow result: %v", err)
		}
		if got != want {
			t.Fatal("workflow result differs from original input")
		}
	}) {
		return
	}

	t.Run("read-only client reads existing result", func(t *testing.T) {
		var got string
		if err := fixture.readOnlyClient.GetWorkflow(ctx, run.GetID(), run.GetRunID()).Get(ctx, &got); err != nil {
			t.Fatalf("get result with read-only client: %v", err)
		}
		if got != want {
			t.Fatal("read-only result differs from original input")
		}
	})
	t.Run("read-only client reads query result", func(t *testing.T) {
		query, err := fixture.readOnlyClient.QueryWorkflow(ctx, run.GetID(), run.GetRunID(), "data")
		if err != nil {
			t.Fatalf("query workflow with read-only client: %v", err)
		}
		var got string
		if err := query.Get(&got); err != nil {
			t.Fatalf("decode query result: %v", err)
		}
		if got != want {
			t.Fatal("query result differs from original input")
		}
	})

	t.Run("history hydration restores original payload", func(t *testing.T) {
		historyCtx := temporalstorage.WithHistoryStorage(ctx, fixture.readOnlyStorage)
		iter := temporalstorage.GetWorkflowHistory(historyCtx, fixture.readOnlyClient, run.GetID(), run.GetRunID(), false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
		sawResult := false
		for iter.HasNext() {
			event, err := iter.Next()
			if err != nil {
				t.Fatalf("read hydrated history: %v", err)
			}
			if attrs := event.GetActivityTaskCompletedEventAttributes(); attrs != nil {
				sawResult = true
				var got string
				if err := temporalcodec.FromPayload(attrs.Result.Payloads[0], &got); err != nil {
					t.Fatalf("decode hydrated activity result: %v", err)
				}
				if got != want {
					t.Fatal("hydrated activity result differs from original input")
				}
			}
		}
		if !sawResult {
			t.Fatal("hydrated history missing activity result")
		}
	})
	t.Run("raw history replays successfully", func(t *testing.T) {
		replayer, err := worker.NewWorkflowReplayerWithOptions(worker.WorkflowReplayerOptions{
			DataConverter: temporalcodec.NewHistoryDataConverter(), ExternalStorage: *fixture.readOnlyStorage,
		})
		if err != nil {
			t.Fatalf("create workflow replayer: %v", err)
		}
		replayer.RegisterWorkflow(compressedWorkflow)
		if err := replayer.ReplayWorkflowHistory(log.NewStructuredLogger(slogt.New(t)), rawHistory); err != nil {
			t.Fatalf("replay raw history: %v", err)
		}
	})
	t.Run("UI codec restores original payload", func(t *testing.T) {
		const siteAdminGroup = "site-admins"
		mux := http.NewServeMux()
		if err := temporalcodec.RegisterRoutes(authz.NewAuthorizedMux(mux, authz.NewRBACAuthorizer(siteAdminGroup)), true, fixture.readOnlyStorage); err != nil {
			t.Fatalf("register codec routes: %v", err)
		}
		body, err := protojson.Marshal(&commonpb.Payloads{Payloads: []*commonpb.Payload{rawResult}})
		if err != nil {
			t.Fatalf("encode codec request: %v", err)
		}
		rec := httptest.NewRecorder()
		httpCtx := token.ContextWithClaims(ctx, &token.Claims{Groups: []string{siteAdminGroup}})
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, temporalcodec.EndpointPath+"/decode", bytes.NewReader(body)).WithContext(httpCtx))
		if rec.Code != http.StatusOK {
			t.Fatalf("codec HTTP status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
		}
		decoded := &commonpb.Payloads{}
		if err := protojson.Unmarshal(rec.Body.Bytes(), decoded); err != nil {
			t.Fatalf("decode codec response: %v", err)
		}
		var got string
		if err := converter.GetDefaultDataConverter().FromPayloads(decoded, &got); err != nil {
			t.Fatalf("decode payload from codec response: %v", err)
		}
		if got != want {
			t.Fatal("codec result differs from original input")
		}
	})
}

// Makes a repeatable large input that remains oversized after compression.
func incompressibleTestPayload(t *testing.T) string {
	t.Helper()
	random := make([]byte, 3*1024*1024)
	if _, err := rand.New(rand.NewSource(1)).Read(random); err != nil {
		t.Fatalf("generate incompressible fixture: %v", err)
	}
	return base64.StdEncoding.EncodeToString(random)
}

type externalStorageTestFixture struct {
	client           client.Client
	readOnlyClient   client.Client
	rawHistoryClient client.Client
	readOnlyStorage  *converter.ExternalStorage
	taskQueue        string
	s3PUTs           *atomic.Int64
}

// Starts fake S3 and a compression/offloading worker, plus clients for read-only
// decoding and raw history. Cleanup keeps storage available until all clients stop.
func newExternalStorageTestFixture(t *testing.T) *externalStorageTestFixture {
	t.Helper()
	const bucketName = "payloads"
	t.Setenv("AWS_ACCESS_KEY_ID", "test-access-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test-secret-key")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	backend := s3mem.New()
	if err := backend.CreateBucket(bucketName); err != nil {
		t.Fatalf("create fixture bucket: %v", err)
	}
	puts := &atomic.Int64{}
	s3handler := gofakes3.New(backend).Server()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			puts.Add(1)
		}
		s3handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	cfg := temporalstorage.DefaultConfig()
	cfg.Backend = temporalstorage.BackendS3
	cfg.Mode = temporalstorage.ModeReadWrite
	cfg.S3 = temporalstorage.S3Config{Bucket: bucketName, Region: "us-east-1", Endpoint: server.URL, UsePathStyle: true}
	storage, err := temporalstorage.New(t.Context(), cfg)
	if err != nil {
		t.Fatalf("configure read-write storage: %v", err)
	}
	instance := temporaltest.GetSharedTemporal(t, func(o *client.Options) {
		o.DataConverter = temporalcodec.NewDataConverter(true)
		temporalstorage.ConfigureClient(o, storage)
	})
	c := instance.GetClient()
	taskQueue := t.Name()
	w := worker.New(c, taskQueue, worker.Options{})
	w.RegisterWorkflow(compressedWorkflow)
	w.RegisterActivity(compressedActivity)
	if startErr := w.Start(); startErr != nil {
		t.Fatalf("start fixture worker: %v", startErr)
	}
	t.Cleanup(w.Stop)
	cfg.Mode = temporalstorage.ModeReadOnly
	readonly, err := temporalstorage.New(t.Context(), cfg)
	if err != nil {
		t.Fatalf("configure read-only storage: %v", err)
	}
	options := client.Options{HostPort: instance.GetAddress(), Namespace: instance.GetNamespace(), DataConverter: temporalcodec.NewDataConverter(false)}
	temporalstorage.ConfigureClient(&options, readonly)
	reader, err := client.Dial(options)
	if err != nil {
		t.Fatalf("create read-only client: %v", err)
	}
	t.Cleanup(reader.Close)
	rawReader, err := client.Dial(client.Options{HostPort: instance.GetAddress(), Namespace: instance.GetNamespace()})
	if err != nil {
		t.Fatalf("create raw history client: %v", err)
	}
	t.Cleanup(rawReader.Close)
	return &externalStorageTestFixture{
		client:           c,
		readOnlyClient:   reader,
		rawHistoryClient: rawReader,
		readOnlyStorage:  readonly,
		taskQueue:        taskQueue,
		s3PUTs:           puts,
	}
}

// Completes the fixture workflow before retrieving its history or querying it.
func (f *externalStorageTestFixture) completeWorkflow(t *testing.T, ctx context.Context, value string) client.WorkflowRun {
	t.Helper()
	run, err := f.client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: t.Name(), TaskQueue: f.taskQueue}, compressedWorkflow, value)
	if err != nil {
		t.Fatalf("start fixture workflow: %v", err)
	}
	if completeErr := run.Get(ctx, nil); completeErr != nil {
		t.Fatalf("complete fixture workflow: %v", completeErr)
	}
	return run
}

// Reads unresolved history and its activity result for inspection, replay, and UI decoding.
func (f *externalStorageTestFixture) rawActivityHistory(t *testing.T, ctx context.Context, run client.WorkflowRun) (*historypb.History, *commonpb.Payload) {
	t.Helper()
	rawHistory := &historypb.History{}
	var rawResult *commonpb.Payload
	iter := f.rawHistoryClient.GetWorkflowHistory(ctx, run.GetID(), run.GetRunID(), false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	for iter.HasNext() {
		event, err := iter.Next()
		if err != nil {
			t.Fatalf("read raw history: %v", err)
		}
		rawHistory.Events = append(rawHistory.Events, event)
		if attrs := event.GetActivityTaskCompletedEventAttributes(); attrs != nil {
			rawResult = attrs.Result.Payloads[0]
		}
	}
	if rawResult == nil {
		t.Fatal("raw history missing activity result")
	}
	return rawHistory, rawResult
}
