// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalstorage

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	sdkpb "go.temporal.io/api/sdk/v1"
	workflowservice "go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"google.golang.org/grpc"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// Exercises the real SDK iterator over two pages in decoded, JSON-raw, and
// protobuf-raw forms. Next hydrates one event at a time after the page RPC ends,
// with an active storage context and a longer deadline; pagination stays intact.
func TestHistoryIteratorHydratesAfterRPCAndPreservesPagination(t *testing.T) {
	for _, tc := range []struct {
		name     string
		encoding enumspb.EncodingType
	}{
		{name: "decoded history", encoding: enumspb.ENCODING_TYPE_UNSPECIFIED},
		{name: "JSON raw history", encoding: enumspb.ENCODING_TYPE_JSON},
		{name: "protobuf raw history", encoding: enumspb.ENCODING_TYPE_PROTO3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newHistoryIteratorFixture(t, tc.encoding)
			var retrievalCalls atomic.Int32
			wantPayload := testPayload(t, "hydrated")
			driver := &historyTestDriver{retrieve: func(ctx converter.StorageDriverRetrieveContext, _ []converter.StorageDriverClaim) ([]*commonpb.Payload, error) {
				retrievalCalls.Add(1)
				// Storage must start after the SDK has released its RPC context.
				if fixture.rpcContext == nil {
					return nil, errors.New("storage retrieval started before any history RPC")
				}
				if fixture.rpcContext.Err() == nil {
					return nil, errors.New("SDK RPC context is still active during storage retrieval")
				}
				if err := ctx.Context.Err(); err != nil {
					return nil, fmt.Errorf("storage context is already canceled: %w", err)
				}
				deadline, hasDeadline := ctx.Context.Deadline()
				if !hasDeadline {
					return nil, errors.New("storage context has no hydration deadline")
				}
				if remaining := time.Until(deadline); remaining < time.Minute {
					return nil, fmt.Errorf("storage deadline has %s remaining, want at least one minute", remaining)
				}
				return []*commonpb.Payload{wantPayload}, nil
			}}
			ctx := WithHistoryStorage(t.Context(), &converter.ExternalStorage{Drivers: []converter.StorageDriver{driver}})
			iter := GetWorkflowHistory(ctx, fixture.client, "workflow", "run", false, enumspb.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)

			t.Run("HasNext does not hydrate events", func(t *testing.T) {
				if !iter.HasNext() {
					t.Fatal("HasNext = false before reading the first event")
				}
				if got := retrievalCalls.Load(); got != 0 {
					t.Errorf("storage calls after HasNext = %d, want 0", got)
				}
			})
			t.Run("Next hydrates each consumed event", func(t *testing.T) {
				for index := range 4 {
					if !iter.HasNext() {
						t.Fatalf("iterator ended before event %d of 4", index+1)
					}
					event, err := iter.Next()
					if err != nil {
						t.Fatalf("read event %d: %v", index+1, err)
					}
					if got := activityResult(t, event); !proto.Equal(got, wantPayload) {
						t.Errorf("event %d payload = %v, want %v", index+1, got, wantPayload)
					}
					if got := retrievalCalls.Load(); got != int32(index+1) {
						t.Errorf("storage calls after event %d = %d, want %d", index+1, got, index+1)
					}
				}
			})
			t.Run("pagination ends after two page requests", func(t *testing.T) {
				if iter.HasNext() {
					t.Error("iterator has more events after consuming all four")
				}
				if got := fixture.server.calls.Load(); got != 2 {
					t.Errorf("history RPC count = %d, want 2", got)
				}
			})
		})
	}
}

// Resolves 20 distinct references plus a duplicate memo reference. Checks batches
// of 8, 8, and 4, correct activity/memo replacements, and unchanged search attributes.
func TestResolveHistoryBatchesDistinctReferencesAndReplacesAllPayloadShapes(t *testing.T) {
	h := historyWithReferences(t, 20)
	reference := activityResult(t, h.Events[0])
	// Memo values exercise map traversal; search attributes must be skipped.
	started := &historypb.WorkflowExecutionStartedEventAttributes{
		Memo: &commonpb.Memo{Fields: map[string]*commonpb.Payload{
			"memo": proto.Clone(reference).(*commonpb.Payload),
		}},
		SearchAttributes: &commonpb.SearchAttributes{IndexedFields: map[string]*commonpb.Payload{
			"search": proto.Clone(reference).(*commonpb.Payload),
		}},
	}
	h.Events = append(h.Events, &historypb.HistoryEvent{
		Attributes: &historypb.HistoryEvent_WorkflowExecutionStartedEventAttributes{WorkflowExecutionStartedEventAttributes: started},
	})
	var batchSizes []int
	driver := &historyTestDriver{retrieve: func(_ converter.StorageDriverRetrieveContext, claims []converter.StorageDriverClaim) ([]*commonpb.Payload, error) {
		batchSizes = append(batchSizes, len(claims))
		payloads := make([]*commonpb.Payload, len(claims))
		for i, claim := range claims {
			payloads[i] = testPayload(t, claim.ClaimData["key"])
		}
		return payloads, nil
	}}

	if err := ResolveHistory(t.Context(), h, &converter.ExternalStorage{Drivers: []converter.StorageDriver{driver}}); err != nil {
		t.Fatalf("hydrate mixed-shape history: %v", err)
	}
	t.Run("distinct references are batched and duplicates fetched once", func(t *testing.T) {
		want := []int{8, 8, 4}
		if !slices.Equal(batchSizes, want) {
			t.Errorf("retrieval batch sizes = %v, want %v for 20 distinct references", batchSizes, want)
		}
	})
	t.Run("activity results match their storage claims", func(t *testing.T) {
		for i, event := range h.Events[:20] {
			want := testPayload(t, strconv.Itoa(i))
			if got := activityResult(t, event); !proto.Equal(got, want) {
				t.Errorf("activity result %d = %v, want %v", i, got, want)
			}
		}
	})
	t.Run("duplicate reference in memo is replaced", func(t *testing.T) {
		want := testPayload(t, "0")
		if got := started.Memo.Fields["memo"]; !proto.Equal(got, want) {
			t.Errorf("memo payload = %v, want %v", got, want)
		}
	})
	t.Run("search attributes remain unchanged", func(t *testing.T) {
		if got := started.SearchAttributes.IndexedFields["search"]; !proto.Equal(got, reference) {
			t.Errorf("search attribute = %v, want original reference %v", got, reference)
		}
	})
}

// Gives two drivers the same claim keys. Each must receive its own two-claim
// batch, and each history event must receive the matching driver's payload.
func TestResolveHistoryGroupsClaimsByDriver(t *testing.T) {
	h := &historypb.History{}
	storage := &converter.ExternalStorage{}
	batchSizes := map[string][]int{}
	driverNames := []string{"first", "second"}
	for _, name := range driverNames {
		value := testPayload(t, name)
		driver := &historyTestDriver{name: name, retrieve: func(_ converter.StorageDriverRetrieveContext, claims []converter.StorageDriverClaim) ([]*commonpb.Payload, error) {
			batchSizes[name] = append(batchSizes[name], len(claims))
			return []*commonpb.Payload{value, value}, nil
		}}
		storage.Drivers = append(storage.Drivers, driver)
		for _, key := range []string{"a", "b"} {
			h.Events = append(h.Events, payloadHistory(historyReferenceForDriver(t, name, key)).Events...)
		}
	}

	if err := ResolveHistory(t.Context(), h, storage); err != nil {
		t.Fatalf("hydrate history with two drivers: %v", err)
	}
	for driverIndex, name := range driverNames {
		t.Run(name, func(t *testing.T) {
			if got := batchSizes[name]; !slices.Equal(got, []int{2}) {
				t.Errorf("driver %q batch sizes = %v, want [2]", name, got)
			}
			for offset := range 2 {
				index := driverIndex*2 + offset
				want := testPayload(t, name)
				if got := activityResult(t, h.Events[index]); !proto.Equal(got, want) {
					t.Errorf("event %d payload = %v, want driver %q payload %v", index, got, name, want)
				}
			}
		})
	}
}

// Fails the second batch with a driver error, wrong result count, or nil payload.
// Each case must report an error, stop before batch three, and leave history intact.
func TestResolveHistoryBatchFailureStopsWithoutPartialMutation(t *testing.T) {
	missingObject := errors.New("missing object")
	for _, tc := range []struct {
		name          string
		batchPayloads []*commonpb.Payload
		batchError    error
	}{
		{name: "driver error", batchError: missingObject},
		{name: "too few payloads", batchPayloads: make([]*commonpb.Payload, 7)},
		{name: "too many payloads", batchPayloads: make([]*commonpb.Payload, 9)},
		{name: "nil payload", batchPayloads: make([]*commonpb.Payload, 8)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := historyWithReferences(t, 20)
			before := proto.Clone(h)
			batchCalls := 0
			driver := &historyTestDriver{retrieve: func(_ converter.StorageDriverRetrieveContext, claims []converter.StorageDriverClaim) ([]*commonpb.Payload, error) {
				batchCalls++
				if batchCalls == 2 {
					return tc.batchPayloads, tc.batchError
				}
				payloads := make([]*commonpb.Payload, len(claims))
				for i, claim := range claims {
					payloads[i] = testPayload(t, claim.ClaimData["key"])
				}
				return payloads, nil
			}}

			err := ResolveHistory(t.Context(), h, &converter.ExternalStorage{Drivers: []converter.StorageDriver{driver}})
			if err == nil {
				t.Error("ResolveHistory succeeded after an invalid second batch")
			}
			if tc.batchError != nil && !errors.Is(err, tc.batchError) {
				t.Errorf("hydration error = %v, want wrapped driver error %v", err, tc.batchError)
			}
			if batchCalls != 2 {
				t.Errorf("retrieval calls = %d, want 2; batch three must not run", batchCalls)
			}
			if !proto.Equal(h, before) {
				t.Error("history changed despite failed hydration; want the original references")
			}
		})
	}
}

// Missing storage and an already canceled caller both fail without returning an
// unresolved event. Iteration stops and later Next calls retain the same error.
func TestHistoryIteratorCancellationAndMissingStorageFailTheRead(t *testing.T) {
	for _, tc := range []struct {
		name             string
		cancelBeforeRead bool
		wantError        error
	}{
		{name: "missing storage driver"},
		{name: "canceled caller", cancelBeforeRead: true, wantError: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancelBeforeRead {
				cancel()
			}
			iter := &historyIterator{
				ctx: ctx,
				iterator: &oneHistoryEvent{
					event: payloadHistory(historyReference(t, "key")).Events[0],
				},
			}

			event, err := iter.Next()
			if event != nil {
				t.Error("Next returned an unresolved event, want nil")
			}
			if err == nil {
				t.Fatal("Next returned no error for a failed history read")
			}
			if tc.wantError != nil && !errors.Is(err, tc.wantError) {
				t.Errorf("Next error = %v, want %v", err, tc.wantError)
			}
			if iter.HasNext() {
				t.Error("HasNext = true after a failed read, want false")
			}
			againEvent, againError := iter.Next()
			if againEvent != nil {
				t.Error("subsequent Next returned an event after failure, want nil")
			}
			if againError != err {
				t.Errorf("subsequent Next error = %v, want original error %v", againError, err)
			}
		})
	}
}

// A blocked retrieval inherits the caller's shorter deadline. Canceling that
// caller must stop retrieval with context.Canceled and leave history unchanged.
func TestResolveHistoryHonorsCallerCancellationAndDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	wantDeadline, _ := ctx.Deadline()
	started := make(chan context.Context, 1)
	driver := &historyTestDriver{retrieve: func(fetch converter.StorageDriverRetrieveContext, _ []converter.StorageDriverClaim) ([]*commonpb.Payload, error) {
		started <- fetch.Context
		<-fetch.Context.Done()
		return nil, fetch.Context.Err()
	}}
	h := payloadHistory(historyReference(t, "blocked"))
	before := proto.Clone(h)
	done := make(chan error, 1)
	go func() {
		done <- ResolveHistory(ctx, h, &converter.ExternalStorage{Drivers: []converter.StorageDriver{driver}})
	}()

	// Inspect the context while retrieval is blocked, then cancel it from the caller.
	select {
	case storageContext := <-started:
		got, hasDeadline := storageContext.Deadline()
		if !hasDeadline {
			t.Error("storage context has no deadline, want the caller's deadline")
		} else if !got.Equal(wantDeadline) {
			t.Errorf("storage deadline = %v, want caller deadline %v", got, wantDeadline)
		}
		cancel()
	case err := <-done:
		t.Fatalf("hydration ended before the caller canceled: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("storage retrieval did not start within five seconds")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("hydration error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("hydration did not stop within five seconds of cancellation")
	}
	if !proto.Equal(h, before) {
		t.Error("history changed after cancellation; want the original reference")
	}
}

// Supplies a fake driver whose retrieval behavior is defined by each test.
type historyTestDriver struct {
	converter.StorageDriver
	name     string
	retrieve func(converter.StorageDriverRetrieveContext, []converter.StorageDriverClaim) ([]*commonpb.Payload, error)
}

func (d *historyTestDriver) Name() string {
	if d.name != "" {
		return d.name
	}
	return "history-test"
}

func (d *historyTestDriver) Retrieve(ctx converter.StorageDriverRetrieveContext, claims []converter.StorageDriverClaim) ([]*commonpb.Payload, error) {
	return d.retrieve(ctx, claims)
}

// Builds a reference for the default fake driver.
func historyReference(t *testing.T, key string) *commonpb.Payload {
	t.Helper()
	return historyReferenceForDriver(t, "history-test", key)
}

// Builds a reference containing the named driver and a single object-key claim.
func historyReferenceForDriver(t *testing.T, driverName, key string) *commonpb.Payload {
	t.Helper()
	data, err := protojson.Marshal(&sdkpb.ExternalStorageReference{DriverName: driverName, ClaimData: map[string]string{"key": key}})
	if err != nil {
		t.Fatalf("encode fixture storage reference: %v", err)
	}
	return &commonpb.Payload{
		Metadata: map[string][]byte{
			converter.MetadataEncoding:    []byte(converter.MetadataEncodingProtoJSON),
			converter.MetadataMessageType: []byte(ReferenceMessageType),
		},
		Data: data,
	}
}

// Creates one activity event per distinct reference, with numeric claim keys.
func historyWithReferences(t *testing.T, count int) *historypb.History {
	t.Helper()
	h := &historypb.History{}
	for i := range count {
		h.Events = append(h.Events, payloadHistory(historyReference(t, strconv.Itoa(i))).Events...)
	}
	return h
}

type historyIteratorFixture struct {
	client     client.Client
	server     *historyTestServer
	rpcContext context.Context
}

// Starts an in-memory gRPC server with two history pages and a real SDK client.
// The interceptor captures the SDK's page-RPC context for the test to inspect.
func newHistoryIteratorFixture(t *testing.T, encoding enumspb.EncodingType) *historyIteratorFixture {
	t.Helper()
	fixture := &historyIteratorFixture{server: &historyTestServer{}}
	for page := range 2 {
		first := payloadHistory(historyReference(t, fmt.Sprintf("%d-a", page)))
		second := payloadHistory(historyReference(t, fmt.Sprintf("%d-b", page)))
		h := &historypb.History{Events: append(first.Events, second.Events...)}
		response := &workflowservice.GetWorkflowExecutionHistoryResponse{History: h}
		if page == 0 {
			response.NextPageToken = []byte("1")
		}
		if encoding != enumspb.ENCODING_TYPE_UNSPECIFIED {
			var data []byte
			var err error
			if encoding == enumspb.ENCODING_TYPE_PROTO3 {
				data, err = proto.Marshal(h)
			} else {
				data, err = protojson.Marshal(h)
			}
			if err != nil {
				t.Fatalf("encode history page %d as %s: %v", page, encoding, err)
			}
			response.History = nil
			response.RawHistory = []*commonpb.DataBlob{{EncodingType: encoding, Data: data}}
		}
		fixture.server.pages = append(fixture.server.pages, response)
	}
	listener := bufconn.Listen(1024 * 1024)
	grpcServer := grpc.NewServer()
	workflowservice.RegisterWorkflowServiceServer(grpcServer, fixture.server)
	go func() { _ = grpcServer.Serve(listener) }()
	t.Cleanup(func() { grpcServer.Stop(); _ = listener.Close() })
	c, err := client.DialContext(t.Context(), client.Options{
		HostPort: "passthrough:///history-test", Namespace: "default",
		ConnectionOptions: client.ConnectionOptions{DialOptions: []grpc.DialOption{
			grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
			grpc.WithChainUnaryInterceptor(func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
				if method == "/temporal.api.workflowservice.v1.WorkflowService/GetWorkflowExecutionHistory" {
					fixture.rpcContext = ctx
				}
				return invoke(ctx, method, req, reply, cc, opts...)
			}),
		}},
	})
	if err != nil {
		t.Fatalf("connect SDK history client: %v", err)
	}
	t.Cleanup(c.Close)
	fixture.client = c
	return fixture
}

type historyTestServer struct {
	workflowservice.UnimplementedWorkflowServiceServer
	pages []*workflowservice.GetWorkflowExecutionHistoryResponse
	calls atomic.Int32
}

func (*historyTestServer) GetSystemInfo(context.Context, *workflowservice.GetSystemInfoRequest) (*workflowservice.GetSystemInfoResponse, error) {
	return &workflowservice.GetSystemInfoResponse{}, nil
}

func (s *historyTestServer) GetWorkflowExecutionHistory(_ context.Context, req *workflowservice.GetWorkflowExecutionHistoryRequest) (*workflowservice.GetWorkflowExecutionHistoryResponse, error) {
	index := 0
	if len(req.NextPageToken) > 0 {
		var err error
		index, err = strconv.Atoi(string(req.NextPageToken))
		if err != nil {
			return nil, err
		}
	}
	if index >= len(s.pages) {
		return nil, fmt.Errorf("invalid page %d", index)
	}
	s.calls.Add(1)
	return s.pages[index], nil
}

type oneHistoryEvent struct {
	event    *historypb.HistoryEvent
	consumed bool
}

func (i *oneHistoryEvent) HasNext() bool { return !i.consumed }
func (i *oneHistoryEvent) Next() (*historypb.HistoryEvent, error) {
	i.consumed = true
	return i.event, nil
}
