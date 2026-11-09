// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalstorage

import (
	"bytes"
	"context"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	sdkpb "go.temporal.io/api/sdk/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalcodec"
)

const (
	encodePath       = "/encode"
	decodePath       = "/decode"
	testRegion       = "us-east-1"
	payloadCharacter = "x"
)

// Rejects missing/unknown modes or backends, missing buckets, invalid size limits, and
// credentials in the endpoint URL. Each case must return an error and no storage.
func TestNewRejectsInvalidConfigBeforeInitializingStorage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Config)
	}{
		{name: "missing mode", change: func(c *Config) { c.Mode = "" }},
		{name: "unknown backend", change: func(c *Config) { c.Backend = "unknown" }},
		{name: "missing GCS bucket", change: func(c *Config) { c.Backend = BackendGCS }},
		{name: "unknown mode", change: func(c *Config) { c.Mode = "enabled" }},
		{name: "missing bucket", change: func(c *Config) { c.S3.Bucket = "" }},
		{name: "zero threshold", change: func(c *Config) { c.PayloadSizeThresholdBytes = 0 }},
		{name: "maximum below threshold", change: func(c *Config) { c.MaxPayloadSizeBytes = 1 }},
		{name: "endpoint credentials", change: func(c *Config) { c.S3.Endpoint = "https://user:secret@example.com" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Backend = BackendS3
			cfg.Mode = ModeReadWrite
			cfg.S3 = S3Config{Bucket: "payloads", Region: testRegion}
			tc.change(&cfg)

			storage, err := New(t.Context(), cfg)
			if err == nil {
				t.Error("New accepted invalid configuration; want an error")
			}
			if storage != nil {
				t.Errorf("New returned storage for invalid configuration: %v", storage)
			}
		})
	}
}

// Disabled mode returns no storage and adds neither storage drivers nor dial
// options to the Temporal client.
func TestDisabledConfigDoesNotConfigureStorage(t *testing.T) {
	storage, err := New(t.Context(), DefaultConfig())
	if err != nil {
		t.Fatalf("create disabled storage: %v", err)
	}
	if storage != nil {
		t.Fatalf("disabled storage = %v, want nil", storage)
	}

	options := client.Options{}
	ConfigureClient(&options, storage)
	if got := len(options.ExternalStorage.Drivers); got != 0 {
		t.Errorf("configured storage drivers = %d, want 0", got)
	}
	if got := len(options.ConnectionOptions.DialOptions); got != 0 {
		t.Errorf("configured dial options = %d, want 0", got)
	}
}

// With fake S3, the native SDK keeps a small payload inline and offloads two
// large payloads. Read-only mode retrieves the batch but never offloads new data;
// history hydration works with storage and fails for missing/canceled storage.
func TestNativeStorageAndReadOnlyRollback(t *testing.T) {
	writer, reader := newTestStorage(t)
	small := testPayload(t, "small")
	large := testPayload(t, strings.Repeat(payloadCharacter, 3*1024*1024))
	otherLarge := testPayload(t, strings.Repeat("other", 512*1024))
	originals := []*commonpb.Payload{small, large, otherLarge}
	encoded := transformPayloads(t, writer, encodePath, originals...)
	if len(encoded) != len(originals) {
		t.Fatalf("encoded payload count = %d, want %d", len(encoded), len(originals))
	}

	t.Run("small payload stays inline", func(t *testing.T) {
		if !proto.Equal(encoded[0], small) {
			t.Error("small payload changed during storage encoding")
		}
	})
	t.Run("large payloads become compact references", func(t *testing.T) {
		for _, index := range []int{1, 2} {
			if encoded[index] == nil {
				t.Fatalf("encoded payload %d is nil, want a storage reference", index)
			}
			if got := string(encoded[index].Metadata[converter.MetadataMessageType]); got != ReferenceMessageType {
				t.Errorf("payload %d message type = %q, want %q", index, got, ReferenceMessageType)
			}
			if size := proto.Size(encoded[index]); size >= 2048 {
				t.Errorf("payload %d reference size = %d bytes, want less than 2048", index, size)
			}
		}
	})
	t.Run("read-only mode decodes the entire batch", func(t *testing.T) {
		decoded := transformPayloads(t, reader, decodePath, encoded...)
		if len(decoded) != len(originals) {
			t.Fatalf("decoded payload count = %d, want %d", len(decoded), len(originals))
		}
		for i, want := range originals {
			if !proto.Equal(decoded[i], want) {
				t.Errorf("decoded payload %d differs from its original", i)
			}
		}
	})
	t.Run("read-only mode leaves new payloads inline", func(t *testing.T) {
		got := transformPayload(t, reader, encodePath, large)
		if !proto.Equal(got, large) {
			t.Error("read-only mode changed or offloaded a new large payload")
		}
	})
	t.Run("read-only mode hydrates a history batch", func(t *testing.T) {
		h := payloadHistory(proto.Clone(encoded[1]).(*commonpb.Payload))
		h.Events = append(h.Events, payloadHistory(proto.Clone(encoded[2]).(*commonpb.Payload)).Events...)
		if err := ResolveHistory(t.Context(), h, reader); err != nil {
			t.Fatalf("hydrate stored activity results: %v", err)
		}
		for i, want := range []*commonpb.Payload{large, otherLarge} {
			if got := activityResult(t, h.Events[i]); !proto.Equal(got, want) {
				t.Errorf("hydrated activity result %d differs from its original", i)
			}
		}
	})
	t.Run("missing driver fails instead of returning the reference", func(t *testing.T) {
		h := payloadHistory(proto.Clone(encoded[1]).(*commonpb.Payload))
		if err := ResolveHistory(t.Context(), h, &converter.ExternalStorage{}); err == nil {
			t.Error("ResolveHistory succeeded without a registered storage driver")
		}
	})
	t.Run("canceled context fails the storage read", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		h := payloadHistory(proto.Clone(encoded[1]).(*commonpb.Payload))
		if err := ResolveHistory(ctx, h, reader); err == nil {
			t.Error("ResolveHistory succeeded with a canceled context")
		}
	})
}

// Checks the size decision after compression for compressible and incompressible
// inputs. Storage encoding/decoding must preserve the compressed payload exactly.
func TestCompressionBeforeStorage(t *testing.T) {
	writer, reader := newTestStorage(t)
	for _, tc := range []struct {
		name         string
		value        any
		wantExternal bool
	}{
		{name: "compressible stays inline", value: strings.Repeat(payloadCharacter, 3*1024*1024), wantExternal: false},
		{name: "incompressible is offloaded", value: randomTestBytes(t), wantExternal: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			compressed, err := temporalcodec.NewDataConverter(true).ToPayload(tc.value)
			if err != nil {
				t.Fatalf("compress fixture: %v", err)
			}
			if tc.wantExternal && proto.Size(compressed) <= 2*1024*1024 {
				t.Fatal("fixture does not exceed the server limit after compression")
			}
			encoded := transformPayload(t, writer, encodePath, compressed)

			t.Run("storage uses the compressed size", func(t *testing.T) {
				external := string(encoded.Metadata[converter.MetadataMessageType]) == ReferenceMessageType
				if external != tc.wantExternal {
					t.Errorf("external reference = %v, want %v; compressed size = %d bytes", external, tc.wantExternal, proto.Size(compressed))
				}
			})
			t.Run("storage preserves the compressed payload", func(t *testing.T) {
				decoded := transformPayload(t, reader, decodePath, encoded)
				if !proto.Equal(decoded, compressed) {
					t.Error("storage round trip changed the compressed payload")
				}
			})
		})
	}
}

// Hydrates an offloaded, compression-processed payload through history, then
// decodes it and compares every byte with the original incompressible input.
func TestHistoryRestoresOffloadedCompressedPayload(t *testing.T) {
	writer, reader := newTestStorage(t)
	want := randomTestBytes(t)
	compressed, err := temporalcodec.NewDataConverter(true).ToPayload(want)
	if err != nil {
		t.Fatalf("compress fixture: %v", err)
	}
	reference := transformPayload(t, writer, encodePath, compressed)
	if got := string(reference.Metadata[converter.MetadataMessageType]); got != ReferenceMessageType {
		t.Fatalf("fixture message type = %q, want %q", got, ReferenceMessageType)
	}

	h := payloadHistory(reference)
	if resolveErr := ResolveHistory(t.Context(), h, reader); resolveErr != nil {
		t.Fatalf("hydrate stored payload: %v", resolveErr)
	}
	var got []byte
	if decodeErr := temporalcodec.FromPayload(activityResult(t, h.Events[0]), &got); decodeErr != nil {
		t.Fatalf("decode hydrated payload: %v", decodeErr)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("hydrated and decoded bytes differ from original input")
	}
}

// Changes a valid reference's bucket or object key. Hydration must report the
// expected bucket-boundary or missing-object error for the changed claim.
func TestStorageRejectsOtherBucketsAndMissingObjects(t *testing.T) {
	writer, reader := newTestStorage(t)
	payload := testPayload(t, strings.Repeat(payloadCharacter, 3*1024*1024))
	ref := transformPayload(t, writer, encodePath, payload)
	for _, tc := range []struct {
		name, claimField, claimValue, wantError string
	}{
		{name: "other bucket", claimField: claimBucketKey, claimValue: "other-bucket", wantError: "outside this deployment"},
		{name: "missing object", claimField: "key", claimValue: "missing-object", wantError: "download failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reference := &sdkpb.ExternalStorageReference{}
			if err := protojson.Unmarshal(ref.Data, reference); err != nil {
				t.Fatalf("parse fixture reference: %v", err)
			}
			reference.ClaimData[tc.claimField] = tc.claimValue
			data, err := protojson.Marshal(reference)
			if err != nil {
				t.Fatalf("encode changed reference: %v", err)
			}
			changed := proto.Clone(ref).(*commonpb.Payload)
			changed.Data = data

			err = ResolveHistory(t.Context(), payloadHistory(changed), reader)
			if err == nil {
				t.Fatalf("hydration succeeded; want error containing %q", tc.wantError)
			}
			if !strings.Contains(err.Error(), tc.wantError) {
				t.Errorf("hydration error = %q, want it to contain %q", err, tc.wantError)
			}
		})
	}
}

// Creates read-write and read-only storage backed by the same fake S3 bucket.
func newTestStorage(t *testing.T) (*converter.ExternalStorage, *converter.ExternalStorage) {
	t.Helper()
	const bucketName = "temporal-payloads"
	t.Setenv("AWS_ACCESS_KEY_ID", "test-access-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test-secret-key")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	backend := s3mem.New()
	if err := backend.CreateBucket(bucketName); err != nil {
		t.Fatalf("create fixture bucket: %v", err)
	}
	server := httptest.NewServer(gofakes3.New(backend).Server())
	t.Cleanup(server.Close)
	load := func(mode string) *converter.ExternalStorage {
		cfg := DefaultConfig()
		cfg.Backend = BackendS3
		cfg.Mode = mode
		cfg.S3 = S3Config{Bucket: bucketName, Region: testRegion, Endpoint: server.URL, UsePathStyle: true}
		storage, err := New(t.Context(), cfg)
		if err != nil {
			t.Fatalf("configure %s storage: %v", mode, err)
		}
		return storage
	}
	return load(ModeReadWrite), load(ModeReadOnly)
}

// Uses the SDK's transform endpoint so references use its actual wire format.
func transformPayloads(t *testing.T, storage *converter.ExternalStorage, route string, payloads ...*commonpb.Payload) []*commonpb.Payload {
	t.Helper()
	handler, err := converter.NewPayloadHTTPHandler(converter.PayloadHTTPHandlerOptions{ExternalStorage: *storage})
	if err != nil {
		t.Fatalf("create SDK payload handler: %v", err)
	}
	body, err := protojson.Marshal(&commonpb.Payloads{Payloads: payloads})
	if err != nil {
		t.Fatalf("encode transform request: %v", err)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, route, bytes.NewReader(body)).WithContext(t.Context()))
	if recorder.Code != http.StatusOK {
		t.Fatalf("%s HTTP status = %d, want %d; body: %s", route, recorder.Code, http.StatusOK, recorder.Body)
	}
	result := &commonpb.Payloads{}
	if decodeErr := protojson.Unmarshal(recorder.Body.Bytes(), result); decodeErr != nil {
		t.Fatalf("decode transform response: %v", decodeErr)
	}
	return result.Payloads
}

// Transforms one payload and reports an unexpected output count before indexing.
func transformPayload(t *testing.T, storage *converter.ExternalStorage, route string, payload *commonpb.Payload) *commonpb.Payload {
	t.Helper()
	result := transformPayloads(t, storage, route, payload)
	if len(result) != 1 {
		t.Fatalf("%s returned %d payloads, want 1", route, len(result))
	}
	if result[0] == nil {
		t.Fatalf("%s returned a nil payload", route)
	}
	return result[0]
}

// Encodes fixture data without compression or offloading.
func testPayload(t *testing.T, value any) *commonpb.Payload {
	t.Helper()
	payload, err := converter.GetDefaultDataConverter().ToPayload(value)
	if err != nil {
		t.Fatalf("encode fixture payload: %v", err)
	}
	return payload
}

// Produces repeatable data that stays oversized after a compression attempt.
func randomTestBytes(t *testing.T) []byte {
	t.Helper()
	data := make([]byte, 3*1024*1024)
	if _, err := rand.New(rand.NewSource(1)).Read(data); err != nil {
		t.Fatalf("generate incompressible fixture: %v", err)
	}
	return data
}

// Wraps one payload as an activity result in history.
func payloadHistory(payload *commonpb.Payload) *historypb.History {
	return &historypb.History{Events: []*historypb.HistoryEvent{{
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_COMPLETED,
		Attributes: &historypb.HistoryEvent_ActivityTaskCompletedEventAttributes{
			ActivityTaskCompletedEventAttributes: &historypb.ActivityTaskCompletedEventAttributes{Result: &commonpb.Payloads{Payloads: []*commonpb.Payload{payload}}},
		},
	}}}
}

// Reads the fixture's single activity-result payload with a useful shape error.
func activityResult(t *testing.T, event *historypb.HistoryEvent) *commonpb.Payload {
	t.Helper()
	attrs := event.GetActivityTaskCompletedEventAttributes()
	if attrs == nil {
		t.Fatal("history event has no completed-activity attributes")
	}
	payloads := attrs.GetResult().GetPayloads()
	if len(payloads) != 1 {
		t.Fatalf("activity result has %d payloads, want 1", len(payloads))
	}
	if payloads[0] == nil {
		t.Fatal("activity result payload is nil")
	}
	return payloads[0]
}
