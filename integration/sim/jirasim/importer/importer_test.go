// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newFakeJira serves the endpoints Import reads, for one project with one
// issue type. The handler matches on the raw request path so that keys with
// dot segments reach it unchanged.
func newFakeJira(t *testing.T, projectKey, issueTypeName string) *httptest.Server {
	t.Helper()
	issueType := map[string]interface{}{"id": "1", "name": issueTypeName}
	responses := map[string]interface{}{
		"/rest/api/2/serverInfo": map[string]interface{}{"deploymentType": "Server", "version": "9.0.0"},
		"/rest/api/2/field":      []interface{}{},
		"/rest/api/2/project": []interface{}{
			map[string]interface{}{"key": projectKey, "name": "Example", "issueTypes": []interface{}{issueType}},
		},
		"/rest/api/2/project/" + projectKey + "/components": []interface{}{},
		"/rest/api/2/project/" + projectKey + "/statuses": []interface{}{
			map[string]interface{}{
				"id":       "1",
				"name":     issueTypeName,
				"statuses": []interface{}{map[string]interface{}{"id": "10", "name": "Open"}},
			},
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := responses[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(body); err != nil {
			t.Errorf("encode %s: %v", r.URL.Path, err)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestImportRejectsNamesOutsideTheirDirectory(t *testing.T) {
	tests := []struct {
		name          string
		projectKey    string
		issueTypeName string
		dryRun        bool
		wantInError   string
	}{
		{name: "project key with parent segments", projectKey: "../../escaped", issueTypeName: "Task", wantInError: "../../escaped"},
		{name: "project key with separator", projectKey: "nested/escaped", issueTypeName: "Task", wantInError: "nested/escaped"},
		{name: "issue type name with parent segments", projectKey: "SAFE", issueTypeName: "../../Escaped", wantInError: "../../Escaped"},
		{name: "dry run reports the same rejection", projectKey: "../../escaped", issueTypeName: "Task", dryRun: true, wantInError: "../../escaped"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newFakeJira(t, tt.projectKey, tt.issueTypeName)
			outputDir := t.TempDir()

			err := New(Config{
				JiraURL:        server.URL,
				ConnectionName: "example",
				OutputDir:      outputDir,
				DryRun:         tt.dryRun,
			}).Import()

			if err == nil || !strings.Contains(err.Error(), tt.wantInError) {
				t.Fatalf("Import() error = %v, want an error naming %q", err, tt.wantInError)
			}
			// A rejected import writes nothing, so a rerun does not need --force.
			for _, unwanted := range []string{
				filepath.Join(outputDir, "escaped.json"),
				filepath.Join(outputDir, "example"),
			} {
				if _, statErr := os.Stat(unwanted); !os.IsNotExist(statErr) {
					t.Errorf("%s exists or cannot be checked: %v", unwanted, statErr)
				}
			}
		})
	}
}

func TestImportWritesLocalNames(t *testing.T) {
	server := newFakeJira(t, "SAFE", "Sub-task")
	outputDir := t.TempDir()

	if err := New(Config{
		JiraURL:        server.URL,
		ConnectionName: "example",
		OutputDir:      outputDir,
	}).Import(); err != nil {
		t.Fatalf("Import() error = %v", err)
	}

	for _, want := range []string{
		filepath.Join(outputDir, "example", "projects", "SAFE.json"),
		filepath.Join(outputDir, "example", "issuetypes", "sub_task.json"),
	} {
		if _, err := os.Stat(want); err != nil {
			t.Errorf("expected %s: %v", want, err)
		}
	}
}
