// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalstorage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	commonpb "go.temporal.io/api/common/v1"
	sdkpb "go.temporal.io/api/sdk/v1"
	"go.temporal.io/sdk/converter"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const testGCSBucket = "temporal-payloads"

// Exercises the native Google client against a local JSON API. Small payloads
// stay inline, large ones use GCS references, and read-only readers hydrate them.
// An invalid AWS profile proves that selecting GCS does not load AWS settings.
func TestGCSNativeStorageAndReadOnlyRollback(t *testing.T) {
	fake := newFakeGCS(t)
	t.Setenv("AWS_PROFILE", "nonexistent-temporal-storage-test-profile")
	writer, reader := newTestGCSStorage(t)
	small := testPayload(t, "small")
	large := testPayload(t, strings.Repeat(payloadCharacter, 1536*1024))
	encoded := transformPayloads(t, writer, encodePath, small, large)
	if len(encoded) != 2 || !proto.Equal(encoded[0], small) {
		t.Fatal("encoding changed the small inline payload or payload count")
	}
	ref := &sdkpb.ExternalStorageReference{}
	if err := protojson.Unmarshal(encoded[1].Data, ref); err != nil {
		t.Fatalf("decode storage reference: %v", err)
	}
	if ref.DriverName != gcsDriverName || writer.Drivers[0].Type() != gcsDriverName {
		t.Fatalf("expected a GCS driver/reference, got %q / %q", ref.DriverName, writer.Drivers[0].Type())
	}
	if !proto.Equal(transformPayload(t, reader, decodePath, encoded[1]), large) {
		t.Fatal("read-only decoding changed the stored payload")
	}
	if !proto.Equal(transformPayload(t, reader, encodePath, large), large) {
		t.Fatal("read-only mode offloaded a new payload")
	}
	history := payloadHistory(encoded[1])
	if err := ResolveHistory(t.Context(), history, reader); err != nil {
		t.Fatalf("hydrate GCS history: %v", err)
	}
	if !proto.Equal(activityResult(t, history.Events[0]), large) {
		t.Fatal("hydrated activity result differs from the original")
	}
	// Repeated encoding finds the content-addressed object rather than uploading again.
	transformPayload(t, writer, encodePath, large)
	if got := fake.uploadCount(); got != 1 {
		t.Errorf("uploads = %d, want one shared object", got)
	}
}

// Invalid bucket claims are rejected before I/O; missing, denied and corrupted
// objects fail hydration. Canceled reads must preserve caller cancellation.
func TestGCSRetrievalFailures(t *testing.T) {
	fake := newFakeGCS(t)
	writer, reader := newTestGCSStorage(t)
	payload := testPayload(t, strings.Repeat(payloadCharacter, 512))
	claims, storeErr := writer.Drivers[0].Store(converter.StorageDriverStoreContext{Context: t.Context()}, []*commonpb.Payload{payload})
	if storeErr != nil {
		t.Fatal(storeErr)
	}
	for _, tc := range []struct {
		name, field, value, wantError string
	}{
		{name: "other bucket", field: claimBucketKey, value: "other", wantError: "outside this deployment"},
		{name: "missing object", field: "key", value: "missing", wantError: "object doesn't exist"},
		{name: "permission denied", field: "key", value: "denied", wantError: "403"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claim := converter.StorageDriverClaim{ClaimData: map[string]string{}}
			for key, value := range claims[0].ClaimData {
				claim.ClaimData[key] = value
			}
			claim.ClaimData[tc.field] = tc.value
			_, err := reader.Drivers[0].Retrieve(converter.StorageDriverRetrieveContext{Context: t.Context()}, []converter.StorageDriverClaim{claim})
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("Retrieve error = %v, want %q", err, tc.wantError)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := reader.Drivers[0].Retrieve(converter.StorageDriverRetrieveContext{Context: ctx}, claims); err == nil {
		t.Error("canceled retrieval succeeded")
	}
	fake.mu.Lock()
	fake.objects[claims[0].ClaimData["key"]] = []byte("corrupted")
	fake.mu.Unlock()
	_, err := reader.Drivers[0].Retrieve(converter.StorageDriverRetrieveContext{Context: t.Context()}, claims)
	if err == nil || !strings.Contains(err.Error(), "integrity check failed") {
		t.Fatalf("corrupted object error = %v, want SHA-256 integrity failure", err)
	}
}

// A stored object exactly at the reader's size limit must hydrate unchanged.
// The same object with a limit one byte smaller must fail without returning payloads.
func TestGCSRetrievalSizeLimit(t *testing.T) {
	newFakeGCS(t)
	writer, _ := newTestGCSStorage(t)
	payload := testPayload(t, strings.Repeat(payloadCharacter, 512))
	claims, storeErr := writer.Drivers[0].Store(converter.StorageDriverStoreContext{Context: t.Context()}, []*commonpb.Payload{payload})
	if storeErr != nil {
		t.Fatal(storeErr)
	}
	objectSize := proto.Size(payload)
	retrieveWithLimit := func(t *testing.T, limit int) ([]*commonpb.Payload, error) {
		t.Helper()
		cfg := DefaultConfig()
		cfg.Mode = ModeReadOnly
		cfg.GCS.Bucket = testGCSBucket
		cfg.PayloadSizeThresholdBytes = 1
		cfg.MaxPayloadSizeBytes = limit
		reader, err := New(t.Context(), cfg)
		if err != nil {
			t.Fatalf("create reader with size limit %d: %v", limit, err)
		}
		return reader.Drivers[0].Retrieve(converter.StorageDriverRetrieveContext{Context: t.Context()}, claims)
	}

	t.Run("object exactly at limit is returned intact", func(t *testing.T) {
		got, err := retrieveWithLimit(t, objectSize)
		if err != nil {
			t.Fatalf("Retrieve at size limit failed: %v", err)
		}
		if len(got) != 1 || !proto.Equal(got[0], payload) {
			t.Fatal("retrieved payload differs from the original")
		}
	})

	t.Run("object one byte above limit is rejected", func(t *testing.T) {
		got, err := retrieveWithLimit(t, objectSize-1)
		if err == nil || !strings.Contains(err.Error(), "GCS object exceeds maximum payload size") {
			t.Fatalf("Retrieve error = %v, want download size-limit failure", err)
		}
		if len(got) != 0 {
			t.Fatal("oversized download returned payloads")
		}
	})
}

// Size validation rejects the entire batch before uploading any object. A
// forbidden existence check or upload must fail the write rather than returning a claim.
func TestGCSStoreFailures(t *testing.T) {
	fake := newFakeGCS(t)
	writer, _ := newTestGCSStorage(t)
	_, err := writer.Drivers[0].Store(converter.StorageDriverStoreContext{Context: t.Context()}, []*commonpb.Payload{
		testPayload(t, "valid"), testPayload(t, strings.Repeat(payloadCharacter, 3*1024*1024)),
	})
	if err == nil || !strings.Contains(err.Error(), "exceeds maximum") {
		t.Fatalf("oversized batch error = %v, want size-limit failure", err)
	}
	if got := fake.uploadCount(); got != 0 {
		t.Fatalf("invalid batch uploaded %d objects", got)
	}
	for _, uploadOnly := range []bool{false, true} {
		name := "existence check denied"
		if uploadOnly {
			name = "upload denied"
		}
		t.Run(name, func(t *testing.T) {
			fake.mu.Lock()
			fake.deny = !uploadOnly
			fake.denyUploads = uploadOnly
			fake.mu.Unlock()
			_, err := writer.Drivers[0].Store(converter.StorageDriverStoreContext{Context: t.Context()}, []*commonpb.Payload{testPayload(t, "valid")})
			if err == nil || !strings.Contains(err.Error(), "403") {
				t.Fatalf("denied store error = %v, want permission failure", err)
			}
		})
	}
}

// Store a payload, then make the existence check report it missing to simulate
// a second writer that checked before the first upload finished. Its upload gets
// a 412 because the object now exists. Verify that Store returns success, the
// original payload is unchanged, and only one upload actually created an object.
func TestGCSConcurrentCreatePrecondition(t *testing.T) {
	fake := newFakeGCS(t)
	writer, _ := newTestGCSStorage(t)
	claims, storeErr := writer.Drivers[0].Store(converter.StorageDriverStoreContext{Context: t.Context()}, []*commonpb.Payload{testPayload(t, "original")})
	if storeErr != nil {
		t.Fatal(storeErr)
	}
	// Hide the object from Attrs to simulate another writer winning after our check.
	fake.mu.Lock()
	fake.hideExisting = true
	fake.mu.Unlock()
	if _, err := writer.Drivers[0].Store(converter.StorageDriverStoreContext{Context: t.Context()}, []*commonpb.Payload{testPayload(t, "original")}); err != nil {
		t.Fatalf("concurrent create failed: %v", err)
	}
	got, err := writer.Drivers[0].Retrieve(converter.StorageDriverRetrieveContext{Context: t.Context()}, claims)
	if err != nil || len(got) != 1 || !proto.Equal(got[0], testPayload(t, "original")) {
		t.Fatalf("original object not preserved: %v", err)
	}
	if fake.uploadCount() != 1 {
		t.Fatal("concurrent create overwrote the existing object")
	}
}

func newTestGCSStorage(t *testing.T) (*converter.ExternalStorage, *converter.ExternalStorage) {
	t.Helper()
	load := func(mode string) *converter.ExternalStorage {
		cfg := DefaultConfig()
		cfg.Mode = mode
		// Exercise both DefaultConfig and an omitted backend in direct Go configs.
		if mode == ModeReadOnly {
			cfg.Backend = ""
		}
		cfg.GCS.Bucket = testGCSBucket
		cfg.PayloadSizeThresholdBytes, cfg.MaxPayloadSizeBytes = 128, 2*1024*1024
		storage, err := New(t.Context(), cfg)
		if err != nil {
			t.Fatalf("create GCS %s storage: %v", mode, err)
		}
		return storage
	}
	return load(ModeReadWrite), load(ModeReadOnly)
}

// The fixture implements only the JSON API operations used by the real Google
// client, including multipart and resumable uploads. It needs no cloud credentials.
type fakeGCS struct {
	mu                              sync.Mutex
	objects                         map[string][]byte
	uploads                         map[string][]byte
	writes                          int
	deny, denyUploads, hideExisting bool
}

func newFakeGCS(t *testing.T) *fakeGCS {
	t.Helper()
	fake := &fakeGCS{objects: map[string][]byte{}, uploads: map[string][]byte{}}
	server := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	t.Cleanup(server.Close)
	t.Setenv("STORAGE_EMULATOR_HOST", server.URL)
	return fake
}

func (f *fakeGCS) uploadCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.writes
}

func (f *fakeGCS) serveHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, key, _ := strings.Cut(r.URL.Path, "/o/")
	if f.deny || (f.denyUploads && r.Method != http.MethodGet) || key == "denied" {
		http.Error(w, `{"error":{"code":403,"message":"permission denied"}}`, http.StatusForbidden)
		return
	}
	if r.Method == http.MethodGet {
		data, exists := f.objects[key]
		if !exists || (f.hideExisting && r.URL.Query().Get("alt") != "media") {
			http.Error(w, `{"error":{"code":404,"message":"not found"}}`, http.StatusNotFound)
			return
		}
		if r.URL.Query().Get("alt") == "media" {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			_, _ = w.Write(data)
		} else {
			_, _ = fmt.Fprintf(w, `{"name":%q,"size":%q}`, key, fmt.Sprint(len(data)))
		}
		return
	}
	var data []byte
	switch {
	case r.Method == http.MethodPost && r.URL.Path != "/session":
		if r.URL.Query().Get("ifGenerationMatch") != "0" {
			http.Error(w, "expected create-only precondition", http.StatusBadRequest)
			return
		}
		var metadata struct {
			Name string `json:"name"`
		}
		if r.URL.Query().Get("uploadType") == "resumable" {
			_ = json.NewDecoder(r.Body).Decode(&metadata)
			f.uploads[metadata.Name] = nil
			w.Header().Set("Location", "http://"+r.Host+"/session?key="+url.QueryEscape(metadata.Name))
			return
		}
		_, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		parts := multipart.NewReader(r.Body, params["boundary"])
		part, err := parts.NextPart()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_ = json.NewDecoder(part).Decode(&metadata)
		part, err = parts.NextPart()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		data, _ = io.ReadAll(part)
		key = metadata.Name
	case r.Method == http.MethodPost && r.URL.Path == "/session":
		key = r.URL.Query().Get("key")
		chunk, _ := io.ReadAll(r.Body)
		f.uploads[key] = append(f.uploads[key], chunk...)
		if strings.HasSuffix(r.Header.Get("Content-Range"), "/*") {
			w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", len(f.uploads[key])-1))
			w.Header().Set("X-Http-Status-Code-Override", "308")
			w.WriteHeader(http.StatusOK)
			return
		}
		data = f.uploads[key]
	default:
		http.Error(w, "unexpected request", http.StatusBadRequest)
		return
	}
	if _, exists := f.objects[key]; exists {
		http.Error(w, `{"error":{"code":412,"message":"already exists"}}`, http.StatusPreconditionFailed)
		return
	}
	f.objects[key] = bytes.Clone(data)
	f.writes++
	_, _ = fmt.Fprintf(w, `{"name":%q,"size":%q}`, key, fmt.Sprint(len(data)))
}
