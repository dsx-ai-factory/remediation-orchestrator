// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	httpmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/http"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/objectstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

func TestResolvePublicationURI(t *testing.T) {
	s3Destination := &objectstore.Destination{Backend: "s3", Bucket: "reports"}
	gcsDestination := &objectstore.Destination{Backend: "gcs", Bucket: "archive"}
	for _, tc := range []struct {
		name  string
		input Config
		want  ResolvedConfig
	}{
		{"HTTPS", Config{PublishURI: "https://ingest.example.com/documents?tenant=test", HTTPAuthProfile: "uploader", Format: "envelope"}, ResolvedConfig{Type: TransportHTTP, BaseURL: "https://ingest.example.com/documents?tenant=test", AuthProfile: "uploader", Format: "envelope"}},
		{"anonymous HTTPS", Config{PublishURI: "https://ingest.example.com/documents"}, ResolvedConfig{Type: TransportHTTP, BaseURL: "https://ingest.example.com/documents"}},
		{
			"named S3 module",
			Config{PublishURI: "s3://reports/screen-test-results/", S3ObjectstoreModule: "objectstore_results"},
			ResolvedConfig{Type: TransportObjectstore, ObjectstoreModule: "objectstore_results", KeyPrefix: "screen-test-results/", ObjectstoreDestination: s3Destination},
		},
		{
			"named GCS module",
			Config{PublishURI: "gs://archive/screen-test-results/", GCSObjectstoreModule: "objectstore_archive"},
			ResolvedConfig{Type: TransportObjectstore, ObjectstoreModule: "objectstore_archive", KeyPrefix: "screen-test-results/", ObjectstoreDestination: gcsDestination},
		},
		{
			"default module",
			Config{PublishURI: "s3://reports/results/", S3ObjectstoreModule: "objectstore"},
			ResolvedConfig{Type: TransportObjectstore, ObjectstoreModule: "objectstore", KeyPrefix: "results/", ObjectstoreDestination: s3Destination},
		},
		{
			"empty prefix",
			Config{PublishURI: "s3://reports", S3ObjectstoreModule: "objectstore_results"},
			ResolvedConfig{Type: TransportObjectstore, ObjectstoreModule: "objectstore_results", ObjectstoreDestination: s3Destination},
		},
		{
			"root prefix",
			Config{PublishURI: "s3://reports/", S3ObjectstoreModule: "objectstore_results"},
			ResolvedConfig{Type: TransportObjectstore, ObjectstoreModule: "objectstore_results", ObjectstoreDestination: s3Destination},
		},
		{
			"escaped path",
			Config{PublishURI: "s3://reports/test%20results/", S3ObjectstoreModule: "objectstore_results"},
			ResolvedConfig{Type: TransportObjectstore, ObjectstoreModule: "objectstore_results", KeyPrefix: "test results/", ObjectstoreDestination: s3Destination},
		},
		{
			"decode once",
			Config{PublishURI: "s3://reports/test%252Fresults/", S3ObjectstoreModule: "objectstore_results"},
			ResolvedConfig{Type: TransportObjectstore, ObjectstoreModule: "objectstore_results", KeyPrefix: "test%2Fresults/", ObjectstoreDestination: s3Destination},
		},
		{"legacy HTTPS", Config{BaseURL: "https://ingest.example.com/documents", AuthProfile: "uploader"}, ResolvedConfig{BaseURL: "https://ingest.example.com/documents", AuthProfile: "uploader"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.input.Resolve()
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("resolved = %+v, want %+v", got, tc.want)
			}
			if err = tc.input.Validate(); err != nil {
				t.Fatal(err)
			}
			if err := got.Validate(); err != nil {
				t.Fatalf("resolved configuration is invalid: %v", err)
			}
		})
	}
}

func TestRejectInvalidPublicationURI(t *testing.T) {
	for _, uri := range []string{
		"http://ingest.example.com/documents", "https://user:password@ingest.example.com/", "https://ingest.example.com/#fragment", "https://ingest.example.com/?bad=%zz",
		"objectstore://objectstore_results/results/", "s3:reports/results/", "s3:///results/", "s3://reports:443/results/", "s3://user@reports/results/",
		"s3://reports/results?query=value", "s3://reports/results?", "s3://reports/results#fragment", "s3://reports/results#",
		"s3://reports/%20results/", "s3://reports/results%20",
		"s3://reports//results/", "s3://reports/results/../other/", "s3://reports/%2e%2e/", "s3://reports/results%2fother/", "s3://reports/results%5cother/", "s3://reports/%00/", "s3://reports/%zz/",
	} {
		t.Run(uri, func(t *testing.T) {
			config := Config{PublishURI: uri}
			if strings.HasPrefix(uri, "s3:") {
				config.S3ObjectstoreModule = "objectstore_results"
			}
			if err := config.Validate(); err == nil {
				t.Fatal("accepted invalid URI")
			}
		})
	}
	for _, config := range []Config{
		{PublishURI: "https://ingest.example.com/", BaseURL: "https://old.example.com/"},
		{PublishURI: "https://ingest.example.com/", AuthProfile: "uploader"},
		{PublishURI: "s3://reports/results/", S3ObjectstoreModule: "objectstore_results", HTTPAuthProfile: "uploader"},
		{PublishURI: "https://ingest.example.com/", HTTPAuthProfile: " uploader "},
		{BaseURL: "https://ingest.example.com/", HTTPAuthProfile: "uploader"},
		{BaseURL: "https://ingest.example.com/", S3ObjectstoreModule: "objectstore_results"},
		{PublishURI: "https://ingest.example.com/", S3ObjectstoreModule: "objectstore_results"},
		{PublishURI: "https://ingest.example.com/", GCSObjectstoreModule: "objectstore_results"},
		{PublishURI: "s3://reports/results/"},
		{PublishURI: "gs://reports/results/"},
		{PublishURI: "s3://reports/results/", S3ObjectstoreModule: "objectstore_"},
		{PublishURI: "s3://reports/results/", S3ObjectstoreModule: "objectstore_results", GCSObjectstoreModule: "objectstore_archive"},
		{PublishURI: "gs://reports/results/", S3ObjectstoreModule: "objectstore_results", GCSObjectstoreModule: "objectstore_archive"},
	} {
		if err := config.Validate(); err == nil {
			t.Fatalf("accepted conflicting configuration: %+v", config)
		}
	}
}

func TestURIPublisherRecordsResolvedConfiguration(t *testing.T) {
	for _, tc := range []struct {
		backend string
		config  Config
	}{
		{"s3", Config{PublishURI: "s3://reports/results/", S3ObjectstoreModule: "objectstore_results"}},
		{"gcs", Config{PublishURI: "gs://reports/results/", GCSObjectstoreModule: "objectstore_results"}},
	} {
		t.Run(tc.backend, func(t *testing.T) {
			config := tc.config
			store := &fakePublicationObjectStore{destination: objectstore.Destination{Backend: tc.backend, Bucket: "reports"}}
			publisher, err := New(&config, nil, workertest.NewRecordingWorker(), WithObjectStore("objectstore_results", store))
			if err != nil {
				t.Fatal(err)
			}
			if config != tc.config {
				t.Fatal("modified caller configuration")
			}
			if publisher.config.Type != TransportObjectstore || publisher.config.ObjectstoreModule != "objectstore_results" ||
				publisher.config.KeyPrefix != "results/" || publisher.config.ObjectstoreDestination == nil ||
				*publisher.config.ObjectstoreDestination != store.Destination() {
				t.Fatalf("unexpected execution snapshot: %+v", publisher.config)
			}
			encoded, err := json.Marshal(publisher.config)
			if err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"publish_uri", "http_auth_profile", "s3_objectstore_module", "gcs_objectstore_module"} {
				if strings.Contains(string(encoded), field) {
					t.Fatalf("snapshot contains configuration field %q: %s", field, encoded)
				}
			}
		})
	}
}

func TestHTTPSURIPublication(t *testing.T) {
	config := Config{
		PublishURI:      "https://ingest.example.com/documents%2Fraw?tenant=test&source=screen%2Ftest",
		HTTPAuthProfile: "uploader",
	}
	client := &fakeFilePoster{readFileBodies: true, responses: []httpmodule.Response{acceptedResponse()}}
	publisher, err := New(&config, client, workertest.NewRecordingWorker())
	if err != nil {
		t.Fatal(err)
	}
	const body = `{"message_id":"dispatch-1","correlation_id":"run-1","schema_version":"3.0.0"}`
	err = publisher.PublishVerifiedDispatchInActivity(context.Background(), *publisher.config, body, DocumentIdentity{ID: "dispatch-1", ContentHash: receiptContentHash})
	if err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 || client.calls[0].endpoint != config.PublishURI || client.calls[0].auth != config.HTTPAuthProfile || client.bodies[0] != body {
		t.Fatalf("URI publication changed endpoint, authentication or body: calls=%+v bodies=%v", client.calls, client.bodies)
	}
	if publisher.config.Type != TransportHTTP || publisher.config.BaseURL != config.PublishURI || publisher.config.AuthProfile != config.HTTPAuthProfile {
		t.Fatalf("unexpected HTTP execution snapshot: %+v", publisher.config)
	}
}
