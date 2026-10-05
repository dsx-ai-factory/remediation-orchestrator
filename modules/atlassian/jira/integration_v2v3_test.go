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
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	v3models "github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/jirasim"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
)

// TestV2V3_CreateIssueWithADF tests that issues with ADF content can be created
func TestV2V3_CreateIssueWithADF(t *testing.T) {
	sim, err := jirasim.NewJiraSimulator(jirasim.ConnectionTest)
	if err != nil {
		t.Fatalf("Failed to create simulator: %v", err)
	}

	address, err := sim.Start(t)
	if err != nil {
		t.Fatalf("Failed to start simulator: %v", err)
	}

	ctx := context.Background()

	cfg := &ConnectionConfig{
		URL: address,
		Authentication: atlassian.Authentication{
			Basic: &atlassian.BasicAuthentication{
				Username: "test@example.com",
				Password: "test-token",
			},
		},
	}

	client, err := cfg.CreateClient(ctx)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	apiVersion, err := cfg.GetAPIVersion(ctx)
	if err != nil {
		t.Fatalf("GetAPIVersion() failed: %v", err)
	}
	t.Logf("Detected API version: %d", apiVersion)

	// Create issue payload with ADF description
	payload := map[string]interface{}{
		"fields": map[string]interface{}{
			"project": map[string]interface{}{
				"key": "TEST",
			},
			"issuetype": map[string]interface{}{
				"id": "1", // Bug
			},
			"summary": "Test issue with ADF content",
			"description": map[string]interface{}{
				"type":    "doc",
				"version": 1,
				"content": []interface{}{
					map[string]interface{}{
						"type": "heading",
						"attrs": map[string]interface{}{
							"level": 1,
						},
						"content": []interface{}{
							map[string]interface{}{
								"type": "text",
								"text": "Test Heading",
							},
						},
					},
					map[string]interface{}{
						"type": "paragraph",
						"content": []interface{}{
							map[string]interface{}{
								"type": "text",
								"text": "This is a paragraph with ",
							},
							map[string]interface{}{
								"type": "text",
								"text": "bold",
								"marks": []interface{}{
									map[string]interface{}{
										"type": "strong",
									},
								},
							},
							map[string]interface{}{
								"type": "text",
								"text": " text.",
							},
						},
					},
				},
			},
		},
	}

	issue, _, err := client.IssueCreate(ctx, payload)
	if err != nil {
		t.Fatalf("IssueCreate() error = %v", err)
	}

	if issue == nil {
		t.Fatal("Expected non-nil issue")
	}

	if issue.Key == "" {
		t.Error("Expected issue key to be set")
	}

	t.Logf("Created issue: %s with ADF content", issue.Key)
}

// TestV2V3_UpdateIssueWithADF tests that issues can be updated with ADF content
func TestV2V3_UpdateIssueWithADF(t *testing.T) {
	sim, err := jirasim.NewJiraSimulator(jirasim.ConnectionTest)
	if err != nil {
		t.Fatalf("Failed to create simulator: %v", err)
	}

	address, err := sim.Start(t)
	if err != nil {
		t.Fatalf("Failed to start simulator: %v", err)
	}

	ctx := context.Background()

	cfg := &ConnectionConfig{
		URL: address,
		Authentication: atlassian.Authentication{
			Basic: &atlassian.BasicAuthentication{
				Username: "test@example.com",
				Password: "test-token",
			},
		},
	}

	client, err := cfg.CreateClient(ctx)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	// First create an issue
	createPayload := map[string]interface{}{
		"fields": map[string]interface{}{
			"project":     map[string]interface{}{"key": "TEST"},
			"issuetype":   map[string]interface{}{"id": "1"},
			"summary":     "Test issue for update",
			"description": "Initial description",
		},
	}

	issue, _, err := client.IssueCreate(ctx, createPayload)
	if err != nil {
		t.Fatalf("Failed to create issue: %v", err)
	}

	// Update with ADF content
	updatePayload := map[string]interface{}{
		"fields": map[string]interface{}{
			"description": map[string]interface{}{
				"type":    "doc",
				"version": 1,
				"content": []interface{}{
					map[string]interface{}{
						"type": "paragraph",
						"content": []interface{}{
							map[string]interface{}{
								"type": "text",
								"text": "Updated description with ",
							},
							map[string]interface{}{
								"type": "text",
								"text": "italic",
								"marks": []interface{}{
									map[string]interface{}{
										"type": "em",
									},
								},
							},
							map[string]interface{}{
								"type": "text",
								"text": " text.",
							},
						},
					},
				},
			},
		},
	}

	updated, _, err := client.IssueUpdate(ctx, issue.Key, updatePayload)
	if err != nil {
		t.Fatalf("IssueUpdate() failed: %v", err)
	}

	if updated == nil {
		t.Fatal("Expected non-nil updated issue")
	}

	t.Logf("Updated issue: %s with ADF content", issue.Key)
}

// TestV2V3_CommentOperations tests comment add/update operations with ADF
func TestV2V3_CommentOperations(t *testing.T) {
	sim, err := jirasim.NewJiraSimulator(jirasim.ConnectionTest)
	if err != nil {
		t.Fatalf("Failed to create simulator: %v", err)
	}

	address, err := sim.Start(t)
	if err != nil {
		t.Fatalf("Failed to start simulator: %v", err)
	}

	ctx := context.Background()

	cfg := &ConnectionConfig{
		URL: address,
		Authentication: atlassian.Authentication{
			Basic: &atlassian.BasicAuthentication{
				Username: "test@example.com",
				Password: "test-token",
			},
		},
	}

	client, err := cfg.CreateClient(ctx)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	// Create an issue first
	createPayload := map[string]interface{}{
		"fields": map[string]interface{}{
			"project":   map[string]interface{}{"key": "TEST"},
			"issuetype": map[string]interface{}{"id": "1"},
			"summary":   "Test issue for comments",
		},
	}

	issue, _, err := client.IssueCreate(ctx, createPayload)
	if err != nil {
		t.Fatalf("Failed to create issue: %v", err)
	}

	// Add comment with ADF using update operation
	commentPayload := map[string]interface{}{
		"update": map[string]interface{}{
			"comment": []interface{}{
				map[string]interface{}{
					"add": map[string]interface{}{
						"body": map[string]interface{}{
							"type":    "doc",
							"version": 1,
							"content": []interface{}{
								map[string]interface{}{
									"type": "paragraph",
									"content": []interface{}{
										map[string]interface{}{
											"type": "text",
											"text": "This is a ",
										},
										map[string]interface{}{
											"type": "text",
											"text": "comment",
											"marks": []interface{}{
												map[string]interface{}{
													"type": "strong",
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	_, _, err = client.IssueUpdate(ctx, issue.Key, commentPayload)
	if err != nil {
		t.Fatalf("Failed to add comment: %v", err)
	}

	// Retrieve comments
	comments, _, err := client.IssueCommentGets(ctx, issue.Key, "", []string{}, 0, 10)
	if err != nil {
		t.Fatalf("Failed to get comments: %v", err)
	}

	if comments == nil || len(comments.Comments) == 0 {
		t.Fatal("Expected at least one comment")
	}

	t.Logf("Retrieved %d comments for %s", len(comments.Comments), issue.Key)

	// Verify comment body exists
	firstComment := comments.Comments[0]
	if firstComment.Body == nil {
		t.Error("Expected comment body to be non-nil")
	}
}

// TestV2V3_SearchOperations tests JQL search
func TestV2V3_SearchOperations(t *testing.T) {
	sim, err := jirasim.NewJiraSimulator(jirasim.ConnectionTest)
	if err != nil {
		t.Fatalf("Failed to create simulator: %v", err)
	}

	address, err := sim.Start(t)
	if err != nil {
		t.Fatalf("Failed to start simulator: %v", err)
	}

	ctx := context.Background()

	cfg := &ConnectionConfig{
		URL: address,
		Authentication: atlassian.Authentication{
			Basic: &atlassian.BasicAuthentication{
				Username: "test@example.com",
				Password: "test-token",
			},
		},
	}

	client, err := cfg.CreateClient(ctx)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	// Create a test issue first
	createPayload := map[string]interface{}{
		"fields": map[string]interface{}{
			"project":   map[string]interface{}{"key": "TEST"},
			"issuetype": map[string]interface{}{"id": "1"},
			"summary":   "Searchable issue",
			"description": map[string]interface{}{
				"type":    "doc",
				"version": 1,
				"content": []interface{}{
					map[string]interface{}{
						"type": "paragraph",
						"content": []interface{}{
							map[string]interface{}{
								"type": "text",
								"text": "Test description",
							},
						},
					},
				},
			},
		},
	}

	issue, _, err := client.IssueCreate(ctx, createPayload)
	if err != nil {
		t.Fatalf("Failed to create issue: %v", err)
	}

	// Search for the issue
	jql := "project = TEST"
	results, _, err := client.IssueSearchJQL(ctx, jql, []string{"summary", "description"}, []string{}, 10, "0")
	if err != nil {
		t.Fatalf("IssueSearchJQL() failed: %v", err)
	}

	if results == nil {
		t.Fatal("Expected non-nil search results")
	}

	// Verify the issue is in results
	found := false
	var foundIssue *v3models.IssueScheme
	for i := range results.Issues {
		if results.Issues[i].Key == issue.Key {
			found = true
			foundIssue = results.Issues[i]
			break
		}
	}

	if !found {
		t.Fatalf("Created issue %s not found in search results", issue.Key)
	}

	// Verify that the search result contains ADF format (not Wiki Markup)
	// The description is of type *CommentNodeScheme which represents the ADF document
	if foundIssue.Fields != nil {
		descField := foundIssue.Fields.Description
		if descField != nil {
			// Check if description is an ADF document
			if descField.Type != "doc" {
				t.Errorf("Expected ADF document with Type='doc', got Type=%v", descField.Type)
			} else {
				t.Logf("Search result has properly formatted ADF description")
			}
		}
	}

	t.Logf("Search returned %d issues", len(results.Issues))
}

// TestV2V3_SearchResultsContentConversion tests that search results have properly converted content
func TestV2V3_SearchResultsContentConversion(t *testing.T) {
	sim, err := jirasim.NewJiraSimulator(jirasim.ConnectionTest)
	if err != nil {
		t.Fatalf("Failed to create simulator: %v", err)
	}

	address, err := sim.Start(t)
	if err != nil {
		t.Fatalf("Failed to start simulator: %v", err)
	}

	ctx := context.Background()

	cfg := &ConnectionConfig{
		URL: address,
		Authentication: atlassian.Authentication{
			Basic: &atlassian.BasicAuthentication{
				Username: "test@example.com",
				Password: "test-token",
			},
		},
	}

	client, err := cfg.CreateClient(ctx)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	// Create an issue with rich text content
	createPayload := map[string]interface{}{
		"fields": map[string]interface{}{
			"project":   map[string]interface{}{"key": "TEST"},
			"issuetype": map[string]interface{}{"id": "1"},
			"summary":   "Rich text search test",
			"description": map[string]interface{}{
				"type":    "doc",
				"version": 1,
				"content": []interface{}{
					map[string]interface{}{
						"type": "heading",
						"attrs": map[string]interface{}{
							"level": 1,
						},
						"content": []interface{}{
							map[string]interface{}{
								"type": "text",
								"text": "Test Heading",
							},
						},
					},
					map[string]interface{}{
						"type": "paragraph",
						"content": []interface{}{
							map[string]interface{}{
								"type": "text",
								"text": "This is ",
							},
							map[string]interface{}{
								"type": "text",
								"text": "bold",
								"marks": []interface{}{
									map[string]interface{}{
										"type": "strong",
									},
								},
							},
							map[string]interface{}{
								"type": "text",
								"text": " and ",
							},
							map[string]interface{}{
								"type": "text",
								"text": "italic",
								"marks": []interface{}{
									map[string]interface{}{
										"type": "em",
									},
								},
							},
							map[string]interface{}{
								"type": "text",
								"text": " text.",
							},
						},
					},
				},
			},
		},
	}

	issue, _, err := client.IssueCreate(ctx, createPayload)
	if err != nil {
		t.Fatalf("Failed to create issue: %v", err)
	}

	// Search for the issue with description field
	jql := "key = " + issue.Key
	results, _, err := client.IssueSearchJQL(ctx, jql, []string{"summary", "description"}, []string{}, 1, "0")
	if err != nil {
		t.Fatalf("IssueSearchJQL() failed: %v", err)
	}

	if results == nil || len(results.Issues) == 0 {
		t.Fatal("Expected to find the created issue in search results")
	}

	foundIssue := results.Issues[0]

	// Verify the description is in ADF format
	if foundIssue.Fields == nil {
		t.Fatal("Expected issue to have fields")
	}

	descField := foundIssue.Fields.Description
	if descField == nil {
		t.Fatal("Expected issue to have description field")
	}

	// Description is of type *CommentNodeScheme which represents the ADF document
	// The conversion from Wiki Markup to ADF happens in ConvertIssueSearchJQLSchemeV2ToV3
	// Just verify that we got a non-nil ADF document structure
	if descField.Type != "doc" {
		t.Errorf("Expected ADF document with Type='doc', got Type=%v", descField.Type)
	}

	// Verify content exists
	if len(descField.Content) == 0 {
		t.Error("Expected ADF document to have content")
	}

	// Verify we have at least 2 content blocks (heading + paragraph)
	if len(descField.Content) < 2 {
		t.Errorf("Expected ADF document to have at least 2 content blocks (heading + paragraph), got %d", len(descField.Content))
	}

	// Check that heading is present
	if len(descField.Content) > 0 {
		if descField.Content[0].Type != "heading" {
			t.Errorf("Expected first block to be heading, got type=%v", descField.Content[0].Type)
		}
	}

	// Check that paragraph is present
	if len(descField.Content) > 1 {
		if descField.Content[1].Type != "paragraph" {
			t.Errorf("Expected second block to be paragraph, got type=%v", descField.Content[1].Type)
		}
		// Verify it has formatted content
		if len(descField.Content[1].Content) < 3 {
			t.Errorf("Expected paragraph to have multiple text nodes with formatting, got %d", len(descField.Content[1].Content))
		}
	}

	t.Logf("Search results properly contain ADF formatted content")
}

// TestV2V3_ContentFormatConversion tests bidirectional ADF <-> Wiki Markup conversion
func TestV2V3_ContentFormatConversion(t *testing.T) {
	testCases := []struct {
		name        string
		adf         map[string]interface{}
		wikiMarkup  string
		description string
	}{
		{
			name: "bold text",
			adf: map[string]interface{}{
				"type":    "doc",
				"version": 1,
				"content": []interface{}{
					map[string]interface{}{
						"type": "paragraph",
						"content": []interface{}{
							map[string]interface{}{
								"type": "text",
								"text": "bold",
								"marks": []interface{}{
									map[string]interface{}{"type": "strong"},
								},
							},
						},
					},
				},
			},
			wikiMarkup:  "*bold*",
			description: "Bold text formatting",
		},
		{
			name: "italic text",
			adf: map[string]interface{}{
				"type":    "doc",
				"version": 1,
				"content": []interface{}{
					map[string]interface{}{
						"type": "paragraph",
						"content": []interface{}{
							map[string]interface{}{
								"type": "text",
								"text": "italic",
								"marks": []interface{}{
									map[string]interface{}{"type": "em"},
								},
							},
						},
					},
				},
			},
			wikiMarkup:  "_italic_",
			description: "Italic text formatting",
		},
		{
			name: "heading",
			adf: map[string]interface{}{
				"type":    "doc",
				"version": 1,
				"content": []interface{}{
					map[string]interface{}{
						"type": "heading",
						"attrs": map[string]interface{}{
							"level": 1,
						},
						"content": []interface{}{
							map[string]interface{}{
								"type": "text",
								"text": "Heading",
							},
						},
					},
				},
			},
			wikiMarkup:  "h1. Heading",
			description: "Heading level 1",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Test ADF -> Wiki Markup
			t.Run("ADF to Wiki Markup", func(t *testing.T) {
				wiki, err := atlassian.ADFToWikiMarkup(tc.adf)
				if err != nil {
					t.Fatalf("ADFToWikiMarkup() failed: %v", err)
				}

				if wiki != tc.wikiMarkup {
					t.Errorf("ADFToWikiMarkup() = %q, want %q", wiki, tc.wikiMarkup)
				}
			})

			// Test Wiki Markup -> ADF
			t.Run("Wiki Markup to ADF", func(t *testing.T) {
				adf, err := atlassian.WikiMarkupToADF(tc.wikiMarkup)
				if err != nil {
					t.Fatalf("WikiMarkupToADF() failed: %v", err)
				}

				if adf == nil {
					t.Fatal("Expected non-nil ADF")
				}

				// Verify it's a valid ADF document
				if docType, ok := adf["type"].(string); !ok || docType != "doc" {
					t.Errorf("Expected ADF type 'doc', got %v", adf["type"])
				}
			})
		})
	}
}

// TestV2V3_EdgeCases tests edge cases like empty values and special characters
func TestV2V3_EdgeCases(t *testing.T) {
	tests := []struct {
		name        string
		payload     map[string]interface{}
		description string
	}{
		{
			name: "empty ADF content",
			payload: map[string]interface{}{
				"fields": map[string]interface{}{
					"project":   map[string]interface{}{"key": "TEST"},
					"issuetype": map[string]interface{}{"id": "1"},
					"summary":   "Issue with empty content",
					"description": map[string]interface{}{
						"type":    "doc",
						"version": 1,
						"content": []interface{}{},
					},
				},
			},
			description: "Empty ADF content",
		},
		{
			name: "special characters in ADF",
			payload: map[string]interface{}{
				"fields": map[string]interface{}{
					"project":   map[string]interface{}{"key": "TEST"},
					"issuetype": map[string]interface{}{"id": "1"},
					"summary":   "Issue with special chars: <>&\"'",
					"description": map[string]interface{}{
						"type":    "doc",
						"version": 1,
						"content": []interface{}{
							map[string]interface{}{
								"type": "paragraph",
								"content": []interface{}{
									map[string]interface{}{
										"type": "text",
										"text": "Special chars: <>&\"'",
									},
								},
							},
						},
					},
				},
			},
			description: "Special characters in ADF",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sim, err := jirasim.NewJiraSimulator(jirasim.ConnectionTest)
			if err != nil {
				t.Fatalf("Failed to create simulator: %v", err)
			}

			address, err := sim.Start(t)
			if err != nil {
				t.Fatalf("Failed to start simulator: %v", err)
			}

			ctx := context.Background()

			cfg := &ConnectionConfig{
				URL: address,
				Authentication: atlassian.Authentication{
					Basic: &atlassian.BasicAuthentication{
						Username: "test@example.com",
						Password: "test-token",
					},
				},
			}

			client, err := cfg.CreateClient(ctx)
			if err != nil {
				t.Fatalf("Failed to create client: %v", err)
			}

			issue, _, err := client.IssueCreate(ctx, tt.payload)
			if err != nil {
				t.Fatalf("IssueCreate() failed: %v", err)
			}

			if issue == nil || issue.Key == "" {
				t.Fatal("Expected valid issue to be created")
			}

			t.Logf("Created issue %s with %s", issue.Key, tt.description)
		})
	}
}

// TestV2V3_APIVersionDetection tests that API version detection works correctly
func TestV2V3_APIVersionDetection(t *testing.T) {
	sim, err := jirasim.NewJiraSimulator(jirasim.ConnectionTest)
	if err != nil {
		t.Fatalf("Failed to create simulator: %v", err)
	}

	address, err := sim.Start(t)
	if err != nil {
		t.Fatalf("Failed to start simulator: %v", err)
	}

	ctx := context.Background()

	// Create config without specifying API version - should auto-detect
	cfg := &ConnectionConfig{
		URL: address,
		Authentication: atlassian.Authentication{
			Basic: &atlassian.BasicAuthentication{
				Username: "test@example.com",
				Password: "test-token",
			},
		},
	}

	// Detect API version
	version, err := cfg.GetAPIVersion(ctx)
	if err != nil {
		t.Fatalf("GetAPIVersion() failed: %v", err)
	}

	// Simulator should report v3 (Jira Cloud)
	if version != 3 {
		t.Logf("Warning: Expected API version 3 (default for Cloud), got %d", version)
	}

	t.Logf("Detected API version: %d", version)
}

// TestAPIVersionDetection_ErrorHandling tests that version detection fails clearly for Temporal retry
func TestAPIVersionDetection_ErrorHandling(t *testing.T) {
	ctx := context.Background()

	t.Run("invalid URL returns clear error", func(t *testing.T) {
		cfg := &ConnectionConfig{
			URL: "http://invalid-jira-server-that-does-not-exist.example.com",
			Authentication: atlassian.Authentication{
				Basic: &atlassian.BasicAuthentication{
					Username: "test@example.com",
					Password: "test-token",
				},
			},
		}

		_, err := cfg.GetAPIVersion(ctx)
		if err == nil {
			t.Fatal("Expected error for invalid URL, got nil")
		}

		// Verify error includes the URL for debugging
		if !strings.Contains(err.Error(), cfg.URL) {
			t.Errorf("Error should include URL for context, got: %v", err)
		}
	})

	t.Run("cached version is returned on subsequent calls", func(t *testing.T) {
		sim, err := jirasim.NewJiraSimulator(jirasim.ConnectionTest)
		if err != nil {
			t.Fatalf("Failed to create simulator: %v", err)
		}

		address, err := sim.Start(t)
		if err != nil {
			t.Fatalf("Failed to start simulator: %v", err)
		}

		cfg := &ConnectionConfig{
			URL: address,
			Authentication: atlassian.Authentication{
				Basic: &atlassian.BasicAuthentication{
					Username: "test@example.com",
					Password: "test-token",
				},
			},
		}

		// First call should detect
		version1, err := cfg.GetAPIVersion(ctx)
		if err != nil {
			t.Fatalf("First GetAPIVersion() failed: %v", err)
		}

		// Second call should return cached value (won't make API call)
		version2, err := cfg.GetAPIVersion(ctx)
		if err != nil {
			t.Fatalf("Second GetAPIVersion() failed: %v", err)
		}

		if version1 != version2 {
			t.Errorf("Cached version mismatch: first=%d, second=%d", version1, version2)
		}
	})

	t.Run("version detection without fallback", func(t *testing.T) {
		// This test verifies that detection doesn't implement fallback logic
		// Instead, it should error clearly and let Temporal retry

		cfg := &ConnectionConfig{
			URL: "http://127.0.0.1:1", // Port unlikely to be open
			Authentication: atlassian.Authentication{
				Basic: &atlassian.BasicAuthentication{
					Username: "test@example.com",
					Password: "test-token",
				},
			},
		}

		_, err := cfg.GetAPIVersion(ctx)

		// Should error (no fallback to default version)
		if err == nil {
			t.Fatal("Expected error when connection fails, got nil (indicates unwanted fallback)")
		}

		// Error should be informative for Temporal retry logging
		errStr := err.Error()
		if !strings.Contains(errStr, "failed") && !strings.Contains(errStr, "could not") {
			t.Errorf("Error should clearly indicate failure for retry, got: %v", err)
		}
	})
}

// TestConvertIssueSearchJQLSchemeV2ToV3_Validation tests the conversion function with validation
func TestConvertIssueSearchJQLSchemeV2ToV3_Validation(t *testing.T) {
	tests := []struct {
		name        string
		input       *v3models.IssueSearchJQLSchemeV2
		expectError bool
		validate    func(*testing.T, *v3models.IssueSearchJQLScheme)
	}{
		{
			name:        "nil input",
			input:       nil,
			expectError: false,
			validate: func(t *testing.T, result *v3models.IssueSearchJQLScheme) {
				if result != nil {
					t.Error("Expected nil result for nil input")
				}
			},
		},
		{
			name: "empty search result",
			input: &v3models.IssueSearchJQLSchemeV2{
				MaxResults: 0,
				Total:      0,
				Issues:     nil,
			},
			expectError: false,
			validate: func(t *testing.T, result *v3models.IssueSearchJQLScheme) {
				if result == nil {
					t.Fatal("Expected non-nil result")
				}
				if result.Total != 0 {
					t.Errorf("Expected Total=0, got %d", result.Total)
				}
				if result.MaxResults != 0 {
					t.Errorf("Expected MaxResults=0, got %d", result.MaxResults)
				}
			},
		},
		{
			name: "preserve pagination fields",
			input: &v3models.IssueSearchJQLSchemeV2{
				StartAt:    10,
				MaxResults: 50,
				Total:      100,
			},
			expectError: false,
			validate: func(t *testing.T, result *v3models.IssueSearchJQLScheme) {
				if result == nil {
					t.Fatal("Expected non-nil result")
				}
				if result.StartAt != 10 {
					t.Errorf("Expected StartAt=10, got %d", result.StartAt)
				}
				if result.MaxResults != 50 {
					t.Errorf("Expected MaxResults=50, got %d", result.MaxResults)
				}
				if result.Total != 100 {
					t.Errorf("Expected Total=100, got %d", result.Total)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := ConvertIssueSearchJQLSchemeV2ToV3(tt.input)
			if (err != nil) != tt.expectError {
				t.Errorf("ConvertIssueSearchJQLSchemeV2ToV3() error = %v, expectError %v", err, tt.expectError)
				return
			}
			if tt.validate != nil {
				tt.validate(t, result)
			}
		})
	}
}

// TestConvertIssueCommentPageV2ToV3_Validation tests comment page conversion with validation
func TestConvertIssueCommentPageV2ToV3_Validation(t *testing.T) {
	tests := []struct {
		name        string
		input       *v3models.IssueCommentPageSchemeV2
		expectError bool
		validate    func(*testing.T, *atlassian.WorkItemCommentPageScheme)
	}{
		{
			name:        "nil input",
			input:       nil,
			expectError: false,
			validate: func(t *testing.T, result *atlassian.WorkItemCommentPageScheme) {
				if result != nil {
					t.Error("Expected nil result for nil input")
				}
			},
		},
		{
			name: "empty comment page",
			input: &v3models.IssueCommentPageSchemeV2{
				MaxResults: 0,
				Total:      0,
				Comments:   nil,
			},
			expectError: false,
			validate: func(t *testing.T, result *atlassian.WorkItemCommentPageScheme) {
				if result == nil {
					t.Fatal("Expected non-nil result")
				}
				if result.Total != 0 {
					t.Errorf("Expected Total=0, got %d", result.Total)
				}
			},
		},
		{
			name: "preserve pagination metadata",
			input: &v3models.IssueCommentPageSchemeV2{
				StartAt:    5,
				MaxResults: 20,
				Total:      50,
			},
			expectError: false,
			validate: func(t *testing.T, result *atlassian.WorkItemCommentPageScheme) {
				if result == nil {
					t.Fatal("Expected non-nil result")
				}
				if result.StartAt != 5 {
					t.Errorf("Expected StartAt=5, got %d", result.StartAt)
				}
				if result.MaxResults != 20 {
					t.Errorf("Expected MaxResults=20, got %d", result.MaxResults)
				}
				if result.Total != 50 {
					t.Errorf("Expected Total=50, got %d", result.Total)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := ConvertIssueCommentPageV2ToV3(tt.input)
			if (err != nil) != tt.expectError {
				t.Errorf("ConvertIssueCommentPageV2ToV3() error = %v, expectError %v", err, tt.expectError)
				return
			}
			if tt.validate != nil {
				tt.validate(t, result)
			}
		})
	}
}

// TestConvertIssueMoveOptionsV3ToV2_Validation tests move options conversion with validation
func TestConvertIssueMoveOptionsV3ToV2_Validation(t *testing.T) {
	tests := []struct {
		name        string
		input       *v3models.IssueMoveOptionsV3
		expectError bool
		validate    func(*testing.T, *v3models.IssueMoveOptionsV2)
	}{
		{
			name:        "nil input",
			input:       nil,
			expectError: false,
			validate: func(t *testing.T, result *v3models.IssueMoveOptionsV2) {
				if result != nil {
					t.Error("Expected nil result for nil input")
				}
			},
		},
		{
			name:        "empty options",
			input:       &v3models.IssueMoveOptionsV3{},
			expectError: false,
			validate: func(t *testing.T, result *v3models.IssueMoveOptionsV2) {
				if result == nil {
					t.Fatal("Expected non-nil result")
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := ConvertIssueMoveOptionsV3ToV2(tt.input)
			if (err != nil) != tt.expectError {
				t.Errorf("ConvertIssueMoveOptionsV3ToV2() error = %v, expectError %v", err, tt.expectError)
				return
			}
			if tt.validate != nil {
				tt.validate(t, result)
			}
		})
	}
}

// TestResponseTypeConversion_DataIntegrity tests that conversions preserve critical data
func TestResponseTypeConversion_DataIntegrity(t *testing.T) {
	t.Run("search results preserve issue count", func(t *testing.T) {
		// Create a v2 search result with multiple issues
		v2Result := &v3models.IssueSearchJQLSchemeV2{
			Total:      3,
			MaxResults: 10,
			StartAt:    0,
			Issues: []*v3models.IssueSchemeV2{
				{Key: "TEST-1"},
				{Key: "TEST-2"},
				{Key: "TEST-3"},
			},
		}

		v3Result, err := ConvertIssueSearchJQLSchemeV2ToV3(v2Result)
		if err != nil {
			t.Fatalf("Conversion failed: %v", err)
		}

		// Verify issue count is preserved
		if v3Result.Total != v2Result.Total {
			t.Errorf("Total count mismatch: expected %d, got %d", v2Result.Total, v3Result.Total)
		}

		if len(v3Result.Issues) != len(v2Result.Issues) {
			t.Errorf("Issue array length mismatch: expected %d, got %d", len(v2Result.Issues), len(v3Result.Issues))
		}

		// Verify issue keys are preserved
		for i, issue := range v2Result.Issues {
			if i < len(v3Result.Issues) && v3Result.Issues[i].Key != issue.Key {
				t.Errorf("Issue key mismatch at index %d: expected %s, got %s", i, issue.Key, v3Result.Issues[i].Key)
			}
		}
	})

	t.Run("comment page preserves comment count", func(t *testing.T) {
		// Create a v2 comment page
		v2Page := &v3models.IssueCommentPageSchemeV2{
			Total:      2,
			MaxResults: 10,
			StartAt:    0,
			Comments: []*v3models.IssueCommentSchemeV2{
				{ID: "1"},
				{ID: "2"},
			},
		}

		v3Page, err := ConvertIssueCommentPageV2ToV3(v2Page)
		if err != nil {
			t.Fatalf("Conversion failed: %v", err)
		}

		// Verify comment count is preserved
		if v3Page.Total != v2Page.Total {
			t.Errorf("Total count mismatch: expected %d, got %d", v2Page.Total, v3Page.Total)
		}

		if len(v3Page.Comments) != len(v2Page.Comments) {
			t.Errorf("Comment array length mismatch: expected %d, got %d", len(v2Page.Comments), len(v3Page.Comments))
		}

		// Verify comment IDs are preserved
		for i, comment := range v2Page.Comments {
			if i < len(v3Page.Comments) && v3Page.Comments[i].ID != comment.ID {
				t.Errorf("Comment ID mismatch at index %d: expected %s, got %s", i, comment.ID, v3Page.Comments[i].ID)
			}
		}
	})
}

// TestV2V3_MediaIDFlow verifies that:
//   - uploading an attachment produces a media UUID reachable via HEAD on the content URL
//   - a v3 comment with a media node retains the UUID when fetched via v3 API
//   - the same comment body becomes a Wiki link containing the content URL when fetched via v2 API
func TestV2V3_MediaIDFlow(t *testing.T) {
	sim, err := jirasim.NewJiraSimulator(jirasim.ConnectionTest)
	if err != nil {
		t.Fatalf("Failed to create simulator: %v", err)
	}
	address, err := sim.Start(t)
	if err != nil {
		t.Fatalf("Failed to start simulator: %v", err)
	}

	// Create an issue.
	issueReq := map[string]interface{}{
		"fields": map[string]interface{}{
			"project":   map[string]interface{}{"key": "TEST"},
			"issuetype": map[string]interface{}{"id": "1"},
			"summary":   "Media ID flow test",
		},
	}
	issueBody, _ := json.Marshal(issueReq)
	resp, _ := http.Post(address+"/rest/api/3/issue", "application/json", bytes.NewReader(issueBody))
	var issueResp map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&issueResp)
	resp.Body.Close()
	issueKey := issueResp["key"].(string)

	// Upload an attachment via multipart POST.
	var formBody bytes.Buffer
	mw := multipart.NewWriter(&formBody)
	fw, _ := mw.CreateFormFile("file", "image.png")
	fw.Write([]byte("fake png bytes"))
	mw.Close()

	uploadReq, _ := http.NewRequest(http.MethodPost,
		address+"/rest/api/3/issue/"+issueKey+"/attachments",
		&formBody)
	uploadReq.Header.Set("Content-Type", mw.FormDataContentType())
	uploadReq.Header.Set("X-Atlassian-Token", "no-check")

	uploadResp, err := http.DefaultClient.Do(uploadReq)
	if err != nil {
		t.Fatalf("Upload failed: %v", err)
	}
	defer uploadResp.Body.Close()

	if uploadResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(uploadResp.Body)
		t.Fatalf("Upload returned %d: %s", uploadResp.StatusCode, string(body))
	}

	var attachments []map[string]interface{}
	json.NewDecoder(uploadResp.Body).Decode(&attachments)
	if len(attachments) == 0 {
		t.Fatal("Expected attachment in upload response")
	}
	contentURL := attachments[0]["content"].(string)
	mediaID := attachments[0]["mediaId"].(string)
	if mediaID == "" {
		t.Fatal("Expected non-empty mediaId in attachment response")
	}

	// Confirm HEAD on content URL redirects to /file/{uuid}/binary.
	noRedirect := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	headReq, _ := http.NewRequest(http.MethodHead, contentURL, nil)
	headResp, err := noRedirect.Do(headReq)
	if err != nil {
		t.Fatalf("HEAD request failed: %v", err)
	}
	headResp.Body.Close()

	if headResp.StatusCode != http.StatusTemporaryRedirect {
		t.Errorf("Expected 307 from HEAD on content URL, got %d", headResp.StatusCode)
	}
	location := headResp.Header.Get("Location")
	if !strings.Contains(location, "/file/"+mediaID+"/binary") {
		t.Errorf("Expected Location to contain /file/%s/binary, got %q", mediaID, location)
	}

	// Post a comment via v3 API with an ADF body containing a media node.
	commentBody := map[string]interface{}{
		"body": map[string]interface{}{
			"type":    "doc",
			"version": 1,
			"content": []interface{}{
				map[string]interface{}{
					"type": "mediaSingle",
					"content": []interface{}{
						map[string]interface{}{
							"type": "media",
							"attrs": map[string]interface{}{
								"id":         mediaID,
								"type":       "file",
								"collection": "MediaServicesSample",
							},
						},
					},
				},
			},
		},
	}
	commentJSON, _ := json.Marshal(commentBody)
	postCommentResp, err := http.Post(
		address+"/rest/api/3/issue/"+issueKey+"/comment",
		"application/json",
		bytes.NewReader(commentJSON),
	)
	if err != nil {
		t.Fatalf("POST comment failed: %v", err)
	}
	defer postCommentResp.Body.Close()

	if postCommentResp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(postCommentResp.Body)
		t.Fatalf("Expected 201 from POST comment, got %d: %s", postCommentResp.StatusCode, string(body))
	}

	var createdComment map[string]interface{}
	json.NewDecoder(postCommentResp.Body).Decode(&createdComment)
	commentID := createdComment["id"].(string)

	// GET comment via v3 API – attrs.id should still be the media UUID.
	v3Resp, err := http.Get(address + "/rest/api/3/issue/" + issueKey + "/comment/" + commentID)
	if err != nil {
		t.Fatalf("GET v3 comment failed: %v", err)
	}
	defer v3Resp.Body.Close()

	var v3Comment map[string]interface{}
	json.NewDecoder(v3Resp.Body).Decode(&v3Comment)

	v3Body, ok := v3Comment["body"].(map[string]interface{})
	if !ok {
		t.Fatal("Expected v3 comment body to be an ADF object (map)")
	}
	content := v3Body["content"].([]interface{})
	mediaSingle := content[0].(map[string]interface{})
	mediaNode := mediaSingle["content"].([]interface{})[0].(map[string]interface{})
	attrs := mediaNode["attrs"].(map[string]interface{})
	if attrs["id"] != mediaID {
		t.Errorf("Expected v3 attrs.id to be media UUID %q, got %q", mediaID, attrs["id"])
	}

	// GET comment via v2 API – body should be a Wiki Markup string containing the content URL.
	v2Resp, err := http.Get(address + "/rest/api/2/issue/" + issueKey + "/comment/" + commentID)
	if err != nil {
		t.Fatalf("GET v2 comment failed: %v", err)
	}
	defer v2Resp.Body.Close()

	var v2Comment map[string]interface{}
	json.NewDecoder(v2Resp.Body).Decode(&v2Comment)

	v2BodyRaw := v2Comment["body"]
	v2BodyStr, ok := v2BodyRaw.(string)
	if !ok {
		t.Fatalf("Expected v2 comment body to be a string (Wiki Markup), got %T", v2BodyRaw)
	}
	if !strings.Contains(v2BodyStr, contentURL) {
		t.Errorf("Expected v2 body to contain content URL %q, got %q", contentURL, v2BodyStr)
	}
	if strings.Contains(v2BodyStr, mediaID) {
		t.Errorf("Expected v2 body to NOT contain media UUID %q, got %q", mediaID, v2BodyStr)
	}

	ctx := context.Background()
	_ = ctx // suppress unused import if needed
}
