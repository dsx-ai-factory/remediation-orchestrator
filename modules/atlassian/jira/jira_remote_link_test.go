// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jira

import (
	"testing"

	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/messaging"
)

func TestLinkRevisionFieldID(t *testing.T) {
	if got := fieldIDForRevision(messaging.Link()); got != "RemoteWorkItemLink" {
		t.Fatalf("fieldIDForRevision(link) = %q, want RemoteWorkItemLink", got)
	}
}

func TestRemoteLink(t *testing.T) {
	tests := []struct {
		name         string
		url          string
		title        string
		globalID     string
		relationship string
		summary      string
		app          *RemoteLinkApplication

		wantGlobalID     string
		wantRelationship string
		wantSummary      string
		wantApplication  *models.RemoteLinkApplicationScheme
		wantHeader       bool
	}{
		{
			name:       "minimal",
			url:        "https://example.com/issue/1",
			title:      "EXAMPLE-1",
			wantHeader: false,
		},
		{
			name:             "with global_id and relationship",
			url:              "https://example.com/issue/1",
			title:            "EXAMPLE-1",
			globalID:         "ticket_sync:SRC:EXAMPLE-1",
			relationship:     "blocks",
			wantGlobalID:     "ticket_sync:SRC:EXAMPLE-1",
			wantRelationship: "blocks",
			wantHeader:       true,
		},
		{
			name:        "with summary only",
			url:         "https://example.com/doc",
			title:       "Runbook",
			summary:     "Escalation runbook for X",
			wantSummary: "Escalation runbook for X",
			wantHeader:  false,
		},
		{
			name:  "with Maestro application (default)",
			url:   "https://example.com/node/1",
			title: "Node Dashboard",
			app:   MaestroRemoteLinkApplication,
			wantApplication: &models.RemoteLinkApplicationScheme{
				Name: "Maestro",
				Type: "com.nvidia.maestro",
			},
		},
		{
			name:  "with custom application",
			url:   "https://example.com/example",
			title: "DEMO issue",
			app:   &RemoteLinkApplication{Name: "Example Tracker", Type: "com.example.tracker"},
			wantApplication: &models.RemoteLinkApplicationScheme{
				Name: "Example Tracker",
				Type: "com.example.tracker",
			},
		},
		{
			name:            "nil application is omitted",
			url:             "https://example.com/web",
			title:           "Plain web link",
			app:             nil,
			wantApplication: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rev := RemoteLink(tt.url, tt.title, tt.globalID, tt.relationship, tt.summary, tt.app)

			raw, ok := rev.Content(FormatJiraRemoteLink)
			if !ok {
				t.Fatalf("revision missing %q content", FormatJiraRemoteLink)
			}
			got, err := atlassian.CoerceViaJSONTo[*models.RemoteLinkScheme](raw)
			if err != nil {
				t.Fatalf("failed to coerce remote link: %v", err)
			}
			if got.Object == nil {
				t.Fatalf("remote link has nil object")
			}
			if got.Object.URL != tt.url {
				t.Errorf("url = %q, want %q", got.Object.URL, tt.url)
			}
			if got.Object.Title != tt.title {
				t.Errorf("title = %q, want %q", got.Object.Title, tt.title)
			}
			if got.Object.Summary != tt.wantSummary {
				t.Errorf("summary = %q, want %q", got.Object.Summary, tt.wantSummary)
			}
			if got.GlobalID != tt.wantGlobalID {
				t.Errorf("globalID = %q, want %q", got.GlobalID, tt.wantGlobalID)
			}
			if got.Relationship != tt.wantRelationship {
				t.Errorf("relationship = %q, want %q", got.Relationship, tt.wantRelationship)
			}
			if tt.wantApplication == nil {
				if got.Application != nil {
					t.Errorf("application = %+v, want nil", got.Application)
				}
			} else {
				if got.Application == nil {
					t.Fatalf("application = nil, want %+v", tt.wantApplication)
				}
				if got.Application.Name != tt.wantApplication.Name {
					t.Errorf("application.name = %q, want %q", got.Application.Name, tt.wantApplication.Name)
				}
				if got.Application.Type != tt.wantApplication.Type {
					t.Errorf("application.type = %q, want %q", got.Application.Type, tt.wantApplication.Type)
				}
			}

			var hdrGlobalID string
			hasHdr := rev.Header(MetadataKeyRemoteLinkGlobalID, &hdrGlobalID)
			if hasHdr != tt.wantHeader {
				t.Errorf("global_id header present = %v, want %v", hasHdr, tt.wantHeader)
			}
			if tt.wantHeader && hdrGlobalID != tt.wantGlobalID {
				t.Errorf("header globalID = %q, want %q", hdrGlobalID, tt.wantGlobalID)
			}
		})
	}
}

func TestNewRemoteLinkApplication(t *testing.T) {
	tests := []struct {
		name    string
		appName string
		appType string
		wantErr bool
	}{
		{name: "both set", appName: "Maestro", appType: "com.nvidia.maestro"},
		{name: "empty name", appName: "", appType: "com.nvidia.maestro", wantErr: true},
		{name: "empty type", appName: "Maestro", appType: "", wantErr: true},
		{name: "both empty", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NewRemoteLinkApplication(tt.appName, tt.appType)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if got.Name != tt.appName {
				t.Errorf("name = %q, want %q", got.Name, tt.appName)
			}
			if got.Type != tt.appType {
				t.Errorf("type = %q, want %q", got.Type, tt.appType)
			}
		})
	}
}
