// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	temporalworker "go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/objectstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

type fakePublicationObjectStore struct {
	keys, bodies []string
	uploads      int
	err          error
	failOnce     bool
	destination  objectstore.Destination
}

func (s *fakePublicationObjectStore) Destination() objectstore.Destination {
	if s.destination.Backend != "" {
		return s.destination
	}
	return objectstore.Destination{Backend: "s3", Bucket: "reports"}
}

func (s *fakePublicationObjectStore) UploadFileInActivity(ctx context.Context, document *scriptrt.File, key string) error {
	s.uploads++
	reader, err := document.Open(ctx)
	if err != nil {
		return err
	}
	body, err := io.ReadAll(reader)
	reader.Close()
	if err != nil {
		return err
	}
	s.keys = append(s.keys, key)
	s.bodies = append(s.bodies, string(body))
	err = s.err
	if s.failOnce {
		s.err = nil
	}
	return err
}

const testObjectstoreModule = "objectstore_results"

func objectstoreConfig() Config {
	return Config{PublishURI: "s3://reports/screen-tests/", S3ObjectstoreModule: testObjectstoreModule}
}

func TestObjectstorePublicationConfig(t *testing.T) {
	for _, tc := range []struct {
		name    string
		change  func(*ResolvedConfig)
		invalid bool
	}{
		{"valid", func(*ResolvedConfig) {}, false},
		{"default module", func(c *ResolvedConfig) { c.ObjectstoreModule = "objectstore" }, false},
		{"empty prefix", func(c *ResolvedConfig) { c.KeyPrefix = "" }, false},
		{"envelope", func(c *ResolvedConfig) { c.Format = "envelope" }, false},
		{"missing module", func(c *ResolvedConfig) { c.ObjectstoreModule = "" }, true},
		{"wrong module family", func(c *ResolvedConfig) { c.ObjectstoreModule = "http" }, true},
		{"bare family", func(c *ResolvedConfig) { c.ObjectstoreModule = "objectstore_" }, true},
		{"invalid module", func(c *ResolvedConfig) { c.ObjectstoreModule = "objectstore_ bad" }, true},
		{"HTTP URL", func(c *ResolvedConfig) { c.BaseURL = "https://ingest.example.com" }, true},
		{"HTTP credentials", func(c *ResolvedConfig) { c.AuthProfile = "uploader" }, true},
		{"bucket override", func(c *ResolvedConfig) { c.KeyPrefix = "s3://other/results" }, true},
		{"absolute prefix", func(c *ResolvedConfig) { c.KeyPrefix = "/results" }, true},
		{"parent segment", func(c *ResolvedConfig) { c.KeyPrefix = "results/../other" }, true},
		{"empty segment", func(c *ResolvedConfig) { c.KeyPrefix = "results//other" }, true},
		{"backslash", func(c *ResolvedConfig) { c.KeyPrefix = "results\\other" }, true},
		{"unknown type", func(c *ResolvedConfig) { c.Type = "unknown" }, true},
		{"HTTP with object fields", func(c *ResolvedConfig) { c.Type = "http"; c.BaseURL = "https://ingest.example.com" }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := resolveTestConfig(t, objectstoreConfig())
			tc.change(&cfg)
			if err := cfg.Validate(); (err != nil) != tc.invalid {
				t.Fatalf("Validate() = %v, invalid=%t", err, tc.invalid)
			}
		})
	}
	var absent *objectstore.Module
	cfg := objectstoreConfig()
	if _, err := New(&cfg, nil, workertest.NewRecordingWorker(), WithObjectStore(testObjectstoreModule, absent)); err == nil {
		t.Fatal("accepted missing objectstore")
	}
}

func TestObjectstorePublicationSnapshotOmitsEndpoint(t *testing.T) {
	cfg := objectstoreConfig()
	w := workertest.NewRecordingWorker()
	store, err := objectstore.NewModule(testObjectstoreModule, &objectstore.ModuleConfig{
		BucketName:      "reports",
		AccessKeyID:     "test-key",
		SecretAccessKey: "test-secret",
		BaseEndpoint:    "https://objects.example.com/storage?token=example-value",
	}, w)
	if err != nil {
		t.Fatalf("construct objectstore: %v", err)
	}
	publisher, err := New(&cfg, nil, w, WithObjectStore(testObjectstoreModule, store))
	if err != nil {
		t.Fatalf("construct publisher: %v", err)
	}
	destination, err := json.Marshal(publisher.config.ObjectstoreDestination)
	if err != nil {
		t.Fatal(err)
	}
	if string(destination) != `{"backend":"s3","bucket":"reports"}` {
		t.Fatalf("destination snapshot = %s, want only backend and bucket", destination)
	}
}

func TestObjectstorePublicationUsesRecordedDestinationAndFileReferences(t *testing.T) {
	const body = `{"record_id":"record-1","message_id":"dispatch-1","correlation_id":"run-1","schema_version":"3.0.0"}`
	for _, tc := range []struct{ format, kind string }{
		{"raw", "dispatch"},
		{"raw", "result"},
		{"envelope", "dispatch"},
		{"envelope", "result"},
	} {
		format, kind := tc.format, tc.kind
		t.Run(format+"/"+kind, func(t *testing.T) {
			input := objectstoreConfig()
			input.Format = format
			cfg := resolveTestConfig(t, input)
			store := &fakePublicationObjectStore{err: errors.New("temporary upload failure"), failOnce: true}
			recorded := store.Destination()
			cfg.ObjectstoreDestination = &recorded
			otherDestination := recorded
			otherDestination.Bucket = "other-reports"
			other := &fakePublicationObjectStore{destination: otherDestination}
			const otherModule = "objectstore_other"
			current := Config{PublishURI: "s3://other-reports/new/", S3ObjectstoreModule: otherModule, Format: format}
			publisher, err := New(&current, nil, workertest.NewRecordingWorker(), WithObjectStore(testObjectstoreModule, store), WithObjectStore(otherModule, other))
			if err != nil {
				t.Fatal(err)
			}
			if got := publisher.config.ObjectstoreDestination; got == nil || *got != otherDestination {
				t.Fatalf("new publisher destination = %+v, want %+v", got, otherDestination)
			}
			registry := scriptrt.NewFileSourceRegistry()
			source := &observedFileSource{body: body}
			registry.Register("fixture", source)
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.SetWorkerOptions(temporalworker.Options{BackgroundActivityContext: scriptrt.WithFileSourceRegistry(context.Background(), registry)})
			env.RegisterActivityWithOptions(publisher.publishActivity, activity.RegisterOptions{Name: "screentest/publish_shared_result_store"})
			env.OnSideEffect().Return(workflowConfig{Enabled: true, Config: cfg}).Once()
			env.SetOnActivityStartedListener(func(_ *activity.Info, _ context.Context, args converter.EncodedValues) {
				var payload publishActivityArgs
				if err := args.Get(&payload); err != nil {
					t.Error(err)
					return
				}
				encoded, _ := json.Marshal(payload)
				if strings.Contains(string(encoded), "correlation_id") || payload.Document.FileSource != "fixture" {
					t.Error("activity payload contains document content or an activity-local buffer")
				}
				if payload.ObjectstoreModule != cfg.ObjectstoreModule || payload.KeyPrefix != cfg.KeyPrefix {
					t.Error("activity did not retain recorded destination")
				}
				if got := payload.ObjectstoreDestination; got == nil || *got != recorded {
					t.Errorf("activity destination = %+v, want %+v", got, recorded)
				}
			})
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				document := scriptrt.NewFile("document.json", "fixture", "document.json")
				if kind == "dispatch" {
					return publisher.PublishDispatch(ctx, document)
				}
				return publisher.PublishRecord(ctx, document)
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if source.opens.Load() != 2 || source.closes.Load() != 2 {
				t.Fatalf("source opens=%d closes=%d, want one read per publication attempt", source.opens.Load(), source.closes.Load())
			}
			wantKey := fmt.Sprintf("screen-tests/%s/%x.json", kind, sha256.Sum256([]byte(body)))
			if len(store.keys) != 2 || store.keys[0] != wantKey || store.keys[1] != wantKey || len(other.keys) != 0 {
				t.Fatalf("keys=%v other=%v", store.keys, other.keys)
			}
			for _, got := range store.bodies {
				if format == "raw" {
					if got != body {
						t.Fatalf("raw body=%s", got)
					}
				} else {
					var envelope publicationEnvelope
					if err := json.Unmarshal([]byte(got), &envelope); err != nil {
						t.Fatal(err)
					}
					wantID := "dispatch-1"
					if kind == "result" {
						wantID = "record-1"
					}
					if envelope.DocumentID != wantID || envelope.Kind != kind || envelope.Payload != body {
						t.Fatalf("envelope=%+v", envelope)
					}
				}
			}
		})
	}
}

func TestObjectstoreVerifiedDispatchAndPermanentFailures(t *testing.T) {
	const body = `{"message_id":"dispatch-1","correlation_id":"run-1","schema_version":"3.0.0"}`
	cfg := objectstoreConfig()
	store := &fakePublicationObjectStore{}
	p, err := New(&cfg, nil, workertest.NewRecordingWorker(), WithObjectStore(testObjectstoreModule, store))
	if err != nil {
		t.Fatal(err)
	}
	recorded := *p.config
	identity := DocumentIdentity{ID: "dispatch-1", ContentHash: receiptContentHash}
	if err = p.PublishVerifiedDispatchInActivity(context.Background(), recorded, body, identity); err != nil {
		t.Fatal(err)
	}
	if len(store.bodies) != 1 || store.bodies[0] != body {
		t.Fatalf("uploads=%v", store.bodies)
	}
	store.err = temporal.NewNonRetryableApplicationError("denied", "AccessDenied", nil)
	err = p.PublishVerifiedDispatchInActivity(context.Background(), recorded, body, identity)
	var app *temporal.ApplicationError
	if !errors.As(err, &app) || !app.NonRetryable() {
		t.Fatalf("permanent failure=%v", err)
	}
	delete(p.objectstores, recorded.ObjectstoreModule)
	err = p.PublishVerifiedDispatchInActivity(context.Background(), recorded, body, identity)
	if !errors.As(err, &app) || !app.NonRetryable() {
		t.Fatalf("missing recorded module=%v", err)
	}
}

type publicationSizeSource struct {
	*strings.Reader
	opened, closed bool
}

func (s *publicationSizeSource) OpenFile(context.Context, string, string) (io.ReadCloser, error) {
	s.opened = true
	return s, nil
}

func (s *publicationSizeSource) Close() error {
	s.closed = true
	return nil
}

func TestObjectstorePublicationInputLimit(t *testing.T) {
	const limit = maxPublicationDocumentBytes
	const record = `{"record_id":"record-1","correlation_id":"run-1","schema_version":"3.0.0"}`
	body := record + strings.Repeat(" ", limit+2-len(record))
	for _, tc := range []struct {
		name, format string
		size         int
		declaredSize int64
		wantRead     int
	}{
		{"at limit", "raw", limit, limit, limit},
		{"known oversize", "raw", limit + 1, limit + 1, 0},
		{"unknown size", "raw", limit + 1, 0, limit + 1},
		{"underreported size", "envelope", limit + 2, 1, limit + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := &publicationSizeSource{Reader: strings.NewReader(body[:tc.size])}
			registry := scriptrt.NewFileSourceRegistry()
			registry.Register("source", source)
			ctx := scriptrt.WithFileSourceRegistry(t.Context(), registry)
			document := scriptrt.NewFileWithSize("result.json", "source", "result.json", tc.declaredSize)
			store := &fakePublicationObjectStore{}
			cfg := objectstoreConfig()
			cfg.Format = tc.format
			p, err := New(&cfg, nil, workertest.NewRecordingWorker(), WithObjectStore(testObjectstoreModule, store))
			if err != nil {
				t.Fatal(err)
			}
			_, err = p.publishActivity(ctx, publicationArgs(*p.config, "result", "record_id", document, nil))
			if read := tc.size - source.Len(); read != tc.wantRead || source.opened != (tc.wantRead > 0) || source.closed != source.opened {
				t.Fatalf("read %d bytes, opened=%t, closed=%t, want %d bytes", read, source.opened, source.closed, tc.wantRead)
			}
			if tc.size > limit {
				var app *temporal.ApplicationError
				if !errors.As(err, &app) || !app.NonRetryable() || app.Type() != "InvalidExportDocument" || store.uploads != 0 {
					t.Fatalf("error=%v, uploads=%d, want non-retryable InvalidExportDocument before upload", err, store.uploads)
				}
			} else if err != nil || store.uploads != 1 || len(store.bodies) != 1 || store.bodies[0] != body[:tc.size] {
				t.Fatalf("error=%v, uploads=%d, want one unchanged document", err, store.uploads)
			}
		})
	}
}

func TestObjectstorePublicationRejectsInvalidKind(t *testing.T) {
	cfg := resolveTestConfig(t, objectstoreConfig())
	store := &fakePublicationObjectStore{}
	transport := objectstorePublicationTransport{store: store}
	source := &observedFileSource{body: `{"record_id":"record-1"}`}
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("source", source)
	ctx := scriptrt.WithFileSourceRegistry(t.Context(), registry)
	document := scriptrt.NewFile("result.json", "source", "result.json")

	for _, kind := range []string{"", "unknown", "../other"} {
		err := transport.Publish(ctx, cfg, document, rawPublicationAdapter{}, publicationMetadata{Kind: kind})
		var app *temporal.ApplicationError
		if !errors.As(err, &app) || !app.NonRetryable() || app.Type() != "InvalidInput" || !strings.Contains(app.Message(), "kind") {
			t.Fatalf("kind %q: expected a non-retryable InvalidInput for kind, got %v", kind, err)
		}
		if opens, writes := source.opens.Load(), len(store.keys); opens != 0 || writes != 0 {
			t.Fatalf("kind %q: opened %d files and wrote %d objects, want no file access", kind, opens, writes)
		}
	}
}

func TestObjectstorePublicationRejectsInvalidConfiguration(t *testing.T) {
	recorded := objectstore.Destination{Backend: "s3", Bucket: "reports"}
	changedBucket := recorded
	changedBucket.Bucket = "other-reports"
	changedBackend := recorded
	changedBackend.Backend = "gcs"
	for _, tc := range []struct {
		name        string
		loaded      objectstore.Destination
		recorded    *objectstore.Destination
		keyPrefix   string
		wantMessage string
	}{
		{"bucket changed", changedBucket, &recorded, "", "no longer matches the recorded"},
		{"backend changed", changedBackend, &recorded, "", "no longer matches the recorded"},
		{"missing recorded destination", recorded, nil, "", "requires a recorded destination"},
		{"invalid key prefix", recorded, &recorded, "../escape/", "key_prefix"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := objectstoreConfig()
			store := &fakePublicationObjectStore{destination: recorded}
			w := workertest.NewRecordingWorker()
			p, err := New(&input, nil, w, WithObjectStore(testObjectstoreModule, store))
			if err != nil {
				t.Fatal(err)
			}
			store.destination = tc.loaded
			cfg := *p.config
			cfg.ObjectstoreDestination = tc.recorded
			if tc.keyPrefix != "" {
				cfg.KeyPrefix = tc.keyPrefix
			}
			if preflightErr := p.validateDestinations(cfg); preflightErr == nil || !strings.Contains(preflightErr.Error(), tc.wantMessage) {
				t.Fatalf("preflight error = %v, want %q", preflightErr, tc.wantMessage)
			}
			registry := scriptrt.NewFileSourceRegistry()
			source := &observedFileSource{body: `{"record_id":"record-1"}`}
			registry.Register("source", source)
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.SetWorkerOptions(temporalworker.Options{BackgroundActivityContext: scriptrt.WithFileSourceRegistry(t.Context(), registry)})
			registerTestActivities(env, w)
			env.OnSideEffect().Return(workflowConfig{Enabled: true, Config: cfg}).Once()
			started := 0
			env.SetOnActivityStartedListener(func(*activity.Info, context.Context, converter.EncodedValues) {
				started++
			})
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				return p.PublishRecord(ctx, scriptrt.NewFile("result.json", "source", "result.json"))
			})
			err = env.GetWorkflowError()
			var activityErr *temporal.ActivityError
			if !errors.As(err, &activityErr) {
				t.Fatalf("publication error = %v, want an activity failure", err)
			}
			var app *temporal.ApplicationError
			if !errors.As(activityErr.Unwrap(), &app) || !app.NonRetryable() || app.Type() != "ResultStoreInvalidConfiguration" {
				t.Fatalf("publication error = %v, want non-retryable ResultStoreInvalidConfiguration", err)
			}
			if !strings.Contains(app.Message(), tc.wantMessage) {
				t.Fatalf("publication error = %q, want %q", app.Message(), tc.wantMessage)
			}
			if opens, writes := source.opens.Load(), len(store.keys); started != 1 || opens != 0 || writes != 0 {
				t.Fatalf("publication attempts = %d, opens = %d, writes = %d; want one rejected attempt without file access", started, opens, writes)
			}
			env.AssertExpectations(t)
		})
	}
}

func TestObjectstorePublisherRejectsMismatchedModule(t *testing.T) {
	for _, tc := range []struct {
		name        string
		destination objectstore.Destination
	}{
		{"different bucket", objectstore.Destination{Backend: "s3", Bucket: "other-reports"}},
		{"different backend", objectstore.Destination{Backend: "gcs", Bucket: "reports"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := objectstoreConfig()
			store := &fakePublicationObjectStore{destination: tc.destination}
			if _, err := New(&cfg, nil, workertest.NewRecordingWorker(), WithObjectStore(testObjectstoreModule, store)); err == nil {
				t.Fatal("accepted an objectstore module that does not match publish_uri")
			}
		})
	}
}

func TestObjectstoreDoesNotOfferSynchronousFitness(t *testing.T) {
	cfg := objectstoreConfig()
	store := &fakePublicationObjectStore{}
	p, err := New(&cfg, nil, workertest.NewRecordingWorker(), WithObjectStore(testObjectstoreModule, store))
	if err != nil {
		t.Fatal(err)
	}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		configured, err := p.FitnessConfigured(ctx)
		if err != nil {
			return err
		}
		if configured {
			return errors.New("objectstore advertised a synchronous fitness API")
		}
		_, err = p.DecideFitness(ctx, "policy", "v1", testDomainSubject)
		if !errors.Is(err, ErrNotConfigured) {
			return fmt.Errorf("fitness error=%v", err)
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if len(store.keys) != 0 {
		t.Fatal("fitness request wrote an object")
	}
}
