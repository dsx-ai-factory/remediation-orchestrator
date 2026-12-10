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
	"testing/fstest"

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
	err          error
	failOnce     bool
}

func (s *fakePublicationObjectStore) UploadFileInActivity(ctx context.Context, document *scriptrt.File, key string) error {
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

func objectstoreConfig() Config {
	return Config{Type: "objectstore", ObjectstoreModule: "objectstore_results", KeyPrefix: "screen-tests/"}
}

func TestObjectstorePublicationConfig(t *testing.T) {
	for _, tc := range []struct {
		name    string
		change  func(*Config)
		invalid bool
	}{
		{"valid", func(*Config) {}, false},
		{"default module", func(c *Config) { c.ObjectstoreModule = "objectstore" }, false},
		{"empty prefix", func(c *Config) { c.KeyPrefix = "" }, false},
		{"envelope", func(c *Config) { c.Format = "envelope" }, false},
		{"missing module", func(c *Config) { c.ObjectstoreModule = "" }, true},
		{"wrong module family", func(c *Config) { c.ObjectstoreModule = "http" }, true},
		{"bare family", func(c *Config) { c.ObjectstoreModule = "objectstore_" }, true},
		{"invalid module", func(c *Config) { c.ObjectstoreModule = "objectstore_ bad" }, true},
		{"HTTP URL", func(c *Config) { c.BaseURL = "https://ingest.example.com" }, true},
		{"HTTP credentials", func(c *Config) { c.AuthProfile = "uploader" }, true},
		{"bucket override", func(c *Config) { c.KeyPrefix = "s3://other/results" }, true},
		{"absolute prefix", func(c *Config) { c.KeyPrefix = "/results" }, true},
		{"parent segment", func(c *Config) { c.KeyPrefix = "results/../other" }, true},
		{"empty segment", func(c *Config) { c.KeyPrefix = "results//other" }, true},
		{"backslash", func(c *Config) { c.KeyPrefix = "results\\other" }, true},
		{"unknown type", func(c *Config) { c.Type = "unknown" }, true},
		{"HTTP with object fields", func(c *Config) { c.Type = "http"; c.BaseURL = "https://ingest.example.com" }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := objectstoreConfig()
			tc.change(&cfg)
			if err := cfg.Validate(); (err != nil) != tc.invalid {
				t.Fatalf("Validate() = %v, invalid=%t", err, tc.invalid)
			}
		})
	}
	var absent *objectstore.Module
	cfg := objectstoreConfig()
	if _, err := New(&cfg, nil, workertest.NewRecordingWorker(), WithObjectStore(cfg.ObjectstoreModule, absent)); err == nil {
		t.Fatal("accepted missing objectstore")
	}
}

func TestObjectstorePublicationUsesRecordedDestinationAndFileReferences(t *testing.T) {
	const body = `{"record_id":"record-1","message_id":"dispatch-1","correlation_id":"run-1","schema_version":"3.0.0"}`
	for _, format := range []string{"raw", "envelope"} {
		t.Run(format, func(t *testing.T) {
			cfg := objectstoreConfig()
			cfg.Format = format
			store := &fakePublicationObjectStore{err: errors.New("temporary upload failure"), failOnce: true}
			other := &fakePublicationObjectStore{}
			current := cfg
			current.ObjectstoreModule = "objectstore_other"
			current.KeyPrefix = "new/"
			publisher, err := New(&current, nil, workertest.NewRecordingWorker(), WithObjectStore(cfg.ObjectstoreModule, store), WithObjectStore(current.ObjectstoreModule, other))
			if err != nil {
				t.Fatal(err)
			}
			registry := scriptrt.NewFileSourceRegistry()
			registry.Register("fixture", scriptrt.FileSourceFromFS(fstest.MapFS{"document.json": {Data: []byte(body)}}))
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
				if strings.Contains(string(encoded), "record_id") || payload.Document.FileSource != "fixture" {
					t.Error("activity payload contains document content or a staged local file")
				}
				if payload.ObjectstoreModule != cfg.ObjectstoreModule || payload.KeyPrefix != cfg.KeyPrefix {
					t.Error("activity did not retain recorded destination")
				}
			})
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				return publisher.PublishDispatch(ctx, scriptrt.NewFile("document.json", "fixture", "document.json"))
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			wantKey := fmt.Sprintf("screen-tests/dispatch/%x.json", sha256.Sum256([]byte(body)))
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
					if envelope.DocumentID != "dispatch-1" || envelope.Kind != "dispatch" || envelope.Payload != body {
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
	p, err := New(&cfg, nil, workertest.NewRecordingWorker(), WithObjectStore(cfg.ObjectstoreModule, store))
	if err != nil {
		t.Fatal(err)
	}
	identity := DocumentIdentity{ID: "dispatch-1", ContentHash: receiptContentHash}
	if err = p.PublishVerifiedDispatchInActivity(context.Background(), cfg, body, identity); err != nil {
		t.Fatal(err)
	}
	if len(store.bodies) != 1 || store.bodies[0] != body {
		t.Fatalf("uploads=%v", store.bodies)
	}
	store.err = temporal.NewNonRetryableApplicationError("denied", "AccessDenied", nil)
	err = p.PublishVerifiedDispatchInActivity(context.Background(), cfg, body, identity)
	var app *temporal.ApplicationError
	if !errors.As(err, &app) || !app.NonRetryable() {
		t.Fatalf("permanent failure=%v", err)
	}
	delete(p.objectstores, cfg.ObjectstoreModule)
	err = p.PublishVerifiedDispatchInActivity(context.Background(), cfg, body, identity)
	if !errors.As(err, &app) || !app.NonRetryable() {
		t.Fatalf("missing recorded module=%v", err)
	}
}

func TestObjectstoreDoesNotOfferSynchronousFitness(t *testing.T) {
	cfg := objectstoreConfig()
	store := &fakePublicationObjectStore{}
	p, err := New(&cfg, nil, workertest.NewRecordingWorker(), WithObjectStore(cfg.ObjectstoreModule, store))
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
