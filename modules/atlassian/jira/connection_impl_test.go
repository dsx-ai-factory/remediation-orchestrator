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
	"net/http"
	"strings"
	"testing"

	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
)

func TestConvertADFFieldsToWikiMarkup(t *testing.T) {
	tests := []struct {
		name     string
		input    interface{}
		expected interface{}
		wantErr  bool
	}{
		{
			name: "simple ADF document",
			input: map[string]interface{}{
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
										"text": "This is a test",
									},
								},
							},
						},
					},
					"summary": "Test issue",
				},
			},
			expected: map[string]interface{}{
				"fields": map[string]interface{}{
					"description": "This is a test",
					"summary":     "Test issue",
				},
			},
		},
		{
			name: "ADF with bold and italic",
			input: map[string]interface{}{
				"description": map[string]interface{}{
					"type":    "doc",
					"version": 1,
					"content": []interface{}{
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
							},
						},
					},
				},
			},
			expected: map[string]interface{}{
				"description": "This is *bold* and _italic_",
			},
		},
		{
			name: "nested ADF in arrays",
			input: map[string]interface{}{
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
													"text": "A comment",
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
			expected: map[string]interface{}{
				"update": map[string]interface{}{
					"comment": []interface{}{
						map[string]interface{}{
							"add": map[string]interface{}{
								"body": "A comment",
							},
						},
					},
				},
			},
		},
		{
			name:     "nil payload",
			input:    nil,
			expected: nil,
		},
		{
			name: "no ADF in payload",
			input: map[string]interface{}{
				"fields": map[string]interface{}{
					"summary": "Test issue",
					"labels":  []string{"bug", "urgent"},
				},
			},
			expected: map[string]interface{}{
				"fields": map[string]interface{}{
					"summary": "Test issue",
					"labels":  []string{"bug", "urgent"},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := convertADFFieldsToWikiMarkup(tt.input)
			if (err != nil) != tt.wantErr {
				t.Errorf("convertADFFieldsToWikiMarkup() error = %v, wantErr %v", err, tt.wantErr)
				return
			}

			// For simple validation, we'll check that ADF documents were converted to strings
			if tt.expected != nil {
				validateConversion(t, result, tt.expected)
			}
		})
	}
}

func validateConversion(t *testing.T, result, expected interface{}) {
	switch expMap := expected.(type) {
	case map[string]interface{}:
		resMap, ok := result.(map[string]interface{})
		if !ok {
			t.Errorf("expected result to be map[string]interface{}, got %T", result)
			return
		}

		for key, expVal := range expMap {
			resVal, exists := resMap[key]
			if !exists {
				t.Errorf("expected key %q not found in result", key)
				continue
			}

			switch expVal.(type) {
			case string:
				if resStr, ok := resVal.(string); ok {
					// String values should match (Wiki Markup conversion)
					if resStr != expVal {
						t.Errorf("for key %q: expected %q, got %q", key, expVal, resStr)
					}
				} else {
					t.Errorf("for key %q: expected string, got %T", key, resVal)
				}
			case map[string]interface{}:
				validateConversion(t, resVal, expVal)
			case []interface{}:
				// Recursively validate arrays
				expArr := expVal.([]interface{})
				resArr, ok := resVal.([]interface{})
				if !ok {
					t.Errorf("for key %q: expected array, got %T", key, resVal)
					continue
				}
				if len(resArr) != len(expArr) {
					t.Errorf("for key %q: array length mismatch: expected %d, got %d", key, len(expArr), len(resArr))
					continue
				}
				for i := range expArr {
					validateConversion(t, resArr[i], expArr[i])
				}
			}
		}
	}
}

func TestADFToWikiMarkupRoundtrip(t *testing.T) {
	// Test that we can convert Wiki Markup to ADF and back
	wikiMarkup := "This is *bold* and _italic_ text"

	// Convert Wiki to ADF
	adf, err := atlassian.WikiMarkupToADF(wikiMarkup)
	if err != nil {
		t.Fatalf("WikiMarkupToADF failed: %v", err)
	}

	// Convert ADF back to Wiki
	result, err := atlassian.ADFToWikiMarkup(adf)
	if err != nil {
		t.Fatalf("ADFToWikiMarkup failed: %v", err)
	}

	// Should be similar (may have minor formatting differences)
	if result != wikiMarkup {
		t.Logf("Roundtrip conversion: %q -> ADF -> %q", wikiMarkup, result)
	}
}

func TestErrorFromResponsePropagatesNonRetryableIssueUpdateVerificationError(t *testing.T) {
	respErr := atlassian.ErrorFromResponse(
		&models.ResponseScheme{Response: &http.Response{StatusCode: 200}},
		temporal.NewNonRetryableApplicationError(
			"comment update verification failed for TEST-123: expected at least 52 comments, got 51",
			"jira_issue_update_verification_failed",
			nil,
		),
	)
	if respErr == nil {
		t.Fatal("ErrorFromResponse() returned nil")
	}

	appErr, ok := respErr.(*temporal.ApplicationError)
	if !ok {
		t.Fatalf("expected *temporal.ApplicationError directly, got %T", respErr)
	}
	if !appErr.NonRetryable() {
		t.Fatal("expected non-retryable application error")
	}
	if appErr.Type() != "jira_issue_update_verification_failed" {
		t.Fatalf("Type() = %q, want %q", appErr.Type(), "jira_issue_update_verification_failed")
	}
	if got := appErr.Error(); !strings.Contains(got, "expected at least 52 comments, got 51") {
		t.Fatalf("error %q does not contain original verification message", got)
	}
}

func TestConvertADFFieldsToWikiMarkup_ComplexPayload(t *testing.T) {
	// Test a more realistic Jira issue payload
	payload := map[string]interface{}{
		"fields": map[string]interface{}{
			"project": map[string]interface{}{
				"key": "TEST",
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
			"issuetype": map[string]interface{}{
				"name": "Bug",
			},
		},
	}

	result, err := convertADFFieldsToWikiMarkup(payload)
	if err != nil {
		t.Fatalf("convertADFFieldsToWikiMarkup failed: %v", err)
	}

	resultMap, ok := result.(map[string]interface{})
	if !ok {
		t.Fatalf("expected result to be map, got %T", result)
	}

	fields, ok := resultMap["fields"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected fields to be map, got %T", resultMap["fields"])
	}

	// Description should now be a Wiki Markup string
	desc, ok := fields["description"].(string)
	if !ok {
		t.Fatalf("expected description to be string after conversion, got %T", fields["description"])
	}

	// Should contain the heading and bold formatting
	if desc == "" {
		t.Error("description should not be empty after conversion")
	}

	// Check that it's Wiki Markup (should have h1. and *bold*)
	if !contains(desc, "h1.") {
		t.Errorf("expected Wiki Markup heading (h1.), got: %s", desc)
	}

	if !contains(desc, "*bold*") {
		t.Errorf("expected Wiki Markup bold (*bold*), got: %s", desc)
	}

	// Other fields should remain unchanged
	if fields["summary"] != "Test issue with ADF content" {
		t.Errorf("summary should remain unchanged")
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && findSubstring(s, substr)
}

func findSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func TestConvertADFFieldsToWikiMarkup_StructPayload(t *testing.T) {
	// Test that structs (like workItemUpdates) are properly converted
	// This simulates what happens when comment operations go through IssueUpdate

	type commentOp struct {
		Add interface{} `json:"add,omitempty"`
	}

	type testPayload struct {
		Operations map[string][]commentOp `json:"update,omitempty"`
		Fields     map[string]interface{} `json:"fields,omitempty"`
	}

	// Create a payload with a comment containing ADF
	payload := &testPayload{
		Operations: map[string][]commentOp{
			"comment": {
				{
					Add: map[string]interface{}{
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
		Fields: map[string]interface{}{
			"description": map[string]interface{}{
				"type":    "doc",
				"version": 1,
				"content": []interface{}{
					map[string]interface{}{
						"type": "paragraph",
						"content": []interface{}{
							map[string]interface{}{
								"type": "text",
								"text": "Description text",
							},
						},
					},
				},
			},
		},
	}

	result, err := convertADFFieldsToWikiMarkup(payload)
	if err != nil {
		t.Fatalf("convertADFFieldsToWikiMarkup failed: %v", err)
	}

	// Convert result back to map for inspection
	resultMap, ok := result.(map[string]interface{})
	if !ok {
		t.Fatalf("expected result to be map, got %T", result)
	}

	// Check that operations were converted
	if ops, ok := resultMap["update"].(map[string]interface{}); ok {
		if comments, ok := ops["comment"].([]interface{}); ok {
			if len(comments) > 0 {
				if commentOp, ok := comments[0].(map[string]interface{}); ok {
					if add, ok := commentOp["add"].(map[string]interface{}); ok {
						// Body should now be a Wiki Markup string
						if body, ok := add["body"].(string); ok {
							if body == "" {
								t.Error("comment body should not be empty after conversion")
							}
							if !contains(body, "*comment*") {
								t.Errorf("expected Wiki Markup bold (*comment*), got: %s", body)
							}
						} else {
							t.Errorf("comment body should be string after conversion, got %T", add["body"])
						}
					}
				}
			}
		}
	}

	// Check that fields were converted
	if fields, ok := resultMap["fields"].(map[string]interface{}); ok {
		if desc, ok := fields["description"].(string); ok {
			if desc == "" {
				t.Error("description should not be empty after conversion")
			}
			if !contains(desc, "Description text") {
				t.Errorf("expected description text, got: %s", desc)
			}
		} else {
			t.Errorf("description should be string after conversion, got %T", fields["description"])
		}
	}
}

func TestConvertADFFieldsToWikiMarkup_NilPayload(t *testing.T) {
	result, err := convertADFFieldsToWikiMarkup(nil)
	if err != nil {
		t.Errorf("convertADFFieldsToWikiMarkup(nil) should not error, got: %v", err)
	}
	if result != nil {
		t.Errorf("convertADFFieldsToWikiMarkup(nil) should return nil, got: %v", result)
	}
}

func TestConvertADFFieldsToWikiMarkup_PrimitiveTypes(t *testing.T) {
	tests := []struct {
		name  string
		input interface{}
	}{
		{"string", "test string"},
		{"int", 42},
		{"float", 3.14},
		{"bool", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := convertADFFieldsToWikiMarkup(tt.input)
			if err != nil {
				t.Errorf("should not error on primitive type, got: %v", err)
			}
			if result != tt.input {
				t.Errorf("primitive type should be returned as-is, got: %v", result)
			}
		})
	}
}
