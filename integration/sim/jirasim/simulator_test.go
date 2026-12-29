// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package jirasim

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSearchLimits(t *testing.T) {
	const body = `{"jql":"issue = TEST-1"}`
	padded := body + strings.Repeat(" ", maxSearchBodyBytes-len(body))
	for _, path := range []string{"/rest/api/2/search", "/rest/api/3/search/jql"} {
		t.Run(path, func(t *testing.T) {
			sim, err := NewJiraSimulator(ConnectionTest)
			if err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				req     *http.Request
				status  int
				message string
			}{
				{httptest.NewRequest(http.MethodGet, path+"?jql="+strings.Repeat("!", 101)+"issue=TEST-1", nil), http.StatusBadRequest, "Invalid JQL"},
				{httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"jql":"`+strings.Repeat("NOT ", 101)+`issue = TEST-1"}`)), http.StatusBadRequest, "Invalid JQL"},
				{httptest.NewRequest(http.MethodPost, path, io.MultiReader(strings.NewReader(padded), strings.NewReader(" "))), http.StatusRequestEntityTooLarge, "exceeds"},
			} {
				rec := httptest.NewRecorder()
				sim.ServeHTTP(rec, tc.req)
				var result struct {
					ErrorMessages []string `json:"errorMessages"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if rec.Code != tc.status || len(result.ErrorMessages) != 1 || !strings.Contains(result.ErrorMessages[0], tc.message) {
					t.Errorf("%s: got %d %s, want %d containing %q", tc.req.Method, rec.Code, rec.Body, tc.status, tc.message)
				}
			}

			sim.issues["TEST-1"] = &Issue{Key: "TEST-1"}
			rec := httptest.NewRecorder()
			sim.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(padded)))
			var result struct {
				Issues []Issue `json:"issues"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if rec.Code != http.StatusOK || len(result.Issues) != 1 || result.Issues[0].Key != "TEST-1" {
				t.Fatalf("search at body limit after rejection: got %d %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestNewSimulator(t *testing.T) {
	sim, err := NewJiraSimulator(ConnectionTest)
	if err != nil {
		t.Fatalf("Failed to create simulator: %v", err)
	}

	if sim == nil {
		t.Fatal("Expected non-nil simulator")
	}

	if len(sim.fields) == 0 {
		t.Error("Expected fields to be loaded")
	}

	if len(sim.projects) == 0 {
		t.Error("Expected projects to be loaded")
	}

	if len(sim.issueTypes) == 0 {
		t.Error("Expected issue types to be loaded")
	}

	if len(sim.transitions) == 0 {
		t.Error("Expected transitions to be loaded")
	}

	// Verify connection name
	if sim.GetConnectionName() != ConnectionTest {
		t.Errorf("Expected connection name %q, got %q", ConnectionTest, sim.GetConnectionName())
	}
}

func TestInvalidConnection(t *testing.T) {
	// Try to create simulator with invalid connection name
	_, err := NewJiraSimulator("invalid_connection")
	if err == nil {
		t.Fatal("Expected error for invalid connection, got nil")
	}

	// Verify error message contains available connections
	errMsg := err.Error()
	if !strings.Contains(errMsg, "unknown connection") {
		t.Errorf("Expected error to mention 'unknown connection', got: %s", errMsg)
	}
	if !strings.Contains(errMsg, "test") {
		t.Errorf("Expected error to list 'test' connection, got: %s", errMsg)
	}
}

func TestJiraSimulatorEndpoints(t *testing.T) {
	sim, err := NewJiraSimulator(ConnectionTest)
	if err != nil {
		t.Fatalf("Failed to create simulator: %v", err)
	}

	address, err := sim.Start(t)
	if err != nil {
		t.Fatalf("Failed to start simulator: %v", err)
	}

	var issueKey string

	t.Run("ServerInfo", func(t *testing.T) {
		resp, err := http.Get(address + "/rest/api/3/serverInfo")
		if err != nil {
			t.Fatalf("Failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Errorf("Expected 200, got %d", resp.StatusCode)
		}
	})

	t.Run("GetFields", func(t *testing.T) {
		resp, err := http.Get(address + "/rest/api/3/field")
		if err != nil {
			t.Fatalf("Failed: %v", err)
		}
		defer resp.Body.Close()

		var fields []Field
		json.NewDecoder(resp.Body).Decode(&fields)

		if len(fields) == 0 {
			t.Error("Expected fields")
		}
	})

	t.Run("GetProject", func(t *testing.T) {
		resp, err := http.Get(address + "/rest/api/3/project/TEST")
		if err != nil {
			t.Fatalf("Failed: %v", err)
		}
		defer resp.Body.Close()

		var project Project
		json.NewDecoder(resp.Body).Decode(&project)

		if project.Key != "TEST" {
			t.Errorf("Expected TEST, got %s", project.Key)
		}
	})

	t.Run("CreateIssue", func(t *testing.T) {
		createReq := map[string]interface{}{
			"fields": map[string]interface{}{
				"project": map[string]interface{}{
					"key": "TEST",
				},
				"summary":     "Test issue",
				"description": "Test description",
				"issuetype": map[string]interface{}{
					"id": "1",
				},
			},
		}

		body, _ := json.Marshal(createReq)
		resp, err := http.Post(address+"/rest/api/3/issue", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("Failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusCreated {
			bodyBytes, _ := io.ReadAll(resp.Body)
			t.Fatalf("Expected 201, got %d: %s", resp.StatusCode, string(bodyBytes))
		}

		var createResp map[string]interface{}
		respBody, _ := io.ReadAll(resp.Body)
		json.Unmarshal(respBody, &createResp)

		issueKey = createResp["key"].(string)
		if issueKey == "" {
			t.Error("Expected issue key")
		}
	})

	t.Run("GetIssue", func(t *testing.T) {
		if issueKey == "" {
			t.Skip("No issue key")
		}

		resp, err := http.Get(address + "/rest/api/3/issue/" + issueKey)
		if err != nil {
			t.Fatalf("Failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Errorf("Expected 200, got %d", resp.StatusCode)
		}
	})

	t.Run("AddComment", func(t *testing.T) {
		if issueKey == "" {
			t.Skip("No issue key")
		}

		commentReq := map[string]interface{}{
			"body": map[string]interface{}{
				"type":    "doc",
				"version": 1,
				"content": []map[string]interface{}{
					{
						"type": "paragraph",
						"content": []map[string]interface{}{
							{"type": "text", "text": "Test comment"},
						},
					},
				},
			},
		}

		body, _ := json.Marshal(commentReq)
		resp, err := http.Post(address+"/rest/api/3/issue/"+issueKey+"/comment", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("Failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusCreated {
			t.Errorf("Expected 201, got %d", resp.StatusCode)
		}
	})

	t.Run("Search", func(t *testing.T) {
		searchReq := map[string]interface{}{
			"jql":        "project = TEST",
			"startAt":    0,
			"maxResults": 50,
		}

		body, _ := json.Marshal(searchReq)
		resp, err := http.Post(address+"/rest/api/3/search", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("Failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Errorf("Expected 200, got %d", resp.StatusCode)
		}
	})

	t.Run("SearchJQL", func(t *testing.T) {
		searchReq := map[string]interface{}{
			"jql":        "project = TEST",
			"maxResults": 50,
		}

		body, _ := json.Marshal(searchReq)
		resp, err := http.Post(address+"/rest/api/3/search/jql", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("Failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			bodyBytes, _ := io.ReadAll(resp.Body)
			t.Fatalf("Expected 200, got %d: %s", resp.StatusCode, string(bodyBytes))
		}

		var searchResp map[string]interface{}
		respBody, _ := io.ReadAll(resp.Body)
		json.Unmarshal(respBody, &searchResp)

		if _, ok := searchResp["isLast"]; !ok {
			t.Error("Expected isLast field in response")
		}

		if _, ok := searchResp["issues"]; !ok {
			t.Error("Expected issues field in response")
		}
	})

	t.Run("SearchJQLWithIssueAlias", func(t *testing.T) {
		if issueKey == "" {
			t.Skip("No issue key")
		}

		// Test that "issue" is a synonym for the issue key
		searchReq := map[string]interface{}{
			"jql":        "issue = " + issueKey,
			"maxResults": 50,
		}

		body, _ := json.Marshal(searchReq)
		resp, err := http.Post(address+"/rest/api/3/search/jql", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("Failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			bodyBytes, _ := io.ReadAll(resp.Body)
			t.Fatalf("Expected 200, got %d: %s", resp.StatusCode, string(bodyBytes))
		}

		var searchResp map[string]interface{}
		respBody, _ := io.ReadAll(resp.Body)
		json.Unmarshal(respBody, &searchResp)

		issues, ok := searchResp["issues"].([]interface{})
		if !ok {
			t.Fatal("Expected issues array in response")
		}

		if len(issues) != 1 {
			t.Errorf("Expected 1 issue, got %d", len(issues))
		}
	})
}

func TestMultipleSimulators(t *testing.T) {
	// Create two independent simulators with the same connection type
	sim1, err := NewJiraSimulator(ConnectionTest)
	if err != nil {
		t.Fatalf("Failed to create simulator 1: %v", err)
	}

	sim2, err := NewJiraSimulator(ConnectionTest)
	if err != nil {
		t.Fatalf("Failed to create simulator 2: %v", err)
	}

	// Start both simulators
	address1, err := sim1.Start(t)
	if err != nil {
		t.Fatalf("Failed to start simulator 1: %v", err)
	}

	address2, err := sim2.Start(t)
	if err != nil {
		t.Fatalf("Failed to start simulator 2: %v", err)
	}

	// Verify they have different addresses
	if address1 == address2 {
		t.Fatalf("Expected different addresses, got same: %s", address1)
	}

	// Create an issue in simulator 1
	createReq1 := map[string]interface{}{
		"fields": map[string]interface{}{
			"project": map[string]interface{}{
				"key": "TEST",
			},
			"summary": "Issue in simulator 1",
			"issuetype": map[string]interface{}{
				"id": "1",
			},
		},
	}

	body1, _ := json.Marshal(createReq1)
	resp1, err := http.Post(address1+"/rest/api/3/issue", "application/json", bytes.NewReader(body1))
	if err != nil {
		t.Fatalf("Failed to create issue in sim1: %v", err)
	}
	resp1.Body.Close()

	if resp1.StatusCode != http.StatusCreated {
		t.Fatalf("Expected 201 from sim1, got %d", resp1.StatusCode)
	}

	// Create an issue in simulator 2
	createReq2 := map[string]interface{}{
		"fields": map[string]interface{}{
			"project": map[string]interface{}{
				"key": "TEST",
			},
			"summary": "Issue in simulator 2",
			"issuetype": map[string]interface{}{
				"id": "1",
			},
		},
	}

	body2, _ := json.Marshal(createReq2)
	resp2, err := http.Post(address2+"/rest/api/3/issue", "application/json", bytes.NewReader(body2))
	if err != nil {
		t.Fatalf("Failed to create issue in sim2: %v", err)
	}
	resp2.Body.Close()

	if resp2.StatusCode != http.StatusCreated {
		t.Fatalf("Expected 201 from sim2, got %d", resp2.StatusCode)
	}

	// Search simulator 1
	searchReq := map[string]interface{}{
		"jql":        "project = TEST",
		"maxResults": 50,
	}
	searchBody, _ := json.Marshal(searchReq)

	searchResp1, err := http.Post(address1+"/rest/api/3/search/jql", "application/json", bytes.NewReader(searchBody))
	if err != nil {
		t.Fatalf("Failed to search sim1: %v", err)
	}
	defer searchResp1.Body.Close()

	var result1 map[string]interface{}
	respBody1, _ := io.ReadAll(searchResp1.Body)
	json.Unmarshal(respBody1, &result1)

	issues1, _ := result1["issues"].([]interface{})

	// Search simulator 2
	searchBody2, _ := json.Marshal(searchReq)
	searchResp2, err := http.Post(address2+"/rest/api/3/search/jql", "application/json", bytes.NewReader(searchBody2))
	if err != nil {
		t.Fatalf("Failed to search sim2: %v", err)
	}
	defer searchResp2.Body.Close()

	var result2 map[string]interface{}
	respBody2, _ := io.ReadAll(searchResp2.Body)
	json.Unmarshal(respBody2, &result2)

	issues2, _ := result2["issues"].([]interface{})

	// Both should have exactly 1 issue (isolation verification)
	if len(issues1) != 1 {
		t.Errorf("Expected 1 issue in sim1, got %d", len(issues1))
	}

	if len(issues2) != 1 {
		t.Errorf("Expected 1 issue in sim2, got %d", len(issues2))
	}

	// Verify the issues have different keys (independent ID counters)
	if len(issues1) > 0 && len(issues2) > 0 {
		issue1 := issues1[0].(map[string]interface{})
		issue2 := issues2[0].(map[string]interface{})

		key1 := issue1["key"].(string)
		key2 := issue2["key"].(string)

		// Both should have TEST-1 since they're independent
		if key1 != "TEST-1" {
			t.Errorf("Expected sim1 issue key TEST-1, got %s", key1)
		}
		if key2 != "TEST-1" {
			t.Errorf("Expected sim2 issue key TEST-1, got %s", key2)
		}
	}
}

func TestIssueExpansions(t *testing.T) {
	sim, err := NewJiraSimulator(ConnectionTest)
	if err != nil {
		t.Fatalf("Failed to create simulator: %v", err)
	}

	baseURL, err := sim.Start(t)
	if err != nil {
		t.Fatalf("Failed to start simulator: %v", err)
	}

	// Create an issue
	createReq := map[string]interface{}{
		"fields": map[string]interface{}{
			"project": map[string]interface{}{
				"key": "TEST",
			},
			"summary":   "Test issue for expansions",
			"issuetype": map[string]interface{}{"id": "1"},
		},
	}

	createBody, _ := json.Marshal(createReq)
	resp, err := http.Post(baseURL+"/rest/api/3/issue", "application/json", bytes.NewReader(createBody))
	if err != nil {
		t.Fatalf("Failed to create issue: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("Expected status 201, got %d: %s", resp.StatusCode, string(body))
	}

	var createResp map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&createResp); err != nil {
		t.Fatalf("Failed to decode create response: %v", err)
	}

	issueKey := createResp["key"].(string)

	// Test 1: No expansions (baseline)
	t.Run("NoExpansions", func(t *testing.T) {
		resp, err := http.Get(baseURL + "/rest/api/3/issue/" + issueKey)
		if err != nil {
			t.Fatalf("Failed to get issue: %v", err)
		}
		defer resp.Body.Close()

		var issue map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&issue); err != nil {
			t.Fatalf("Failed to decode issue: %v", err)
		}

		// Should have basic fields only
		if _, ok := issue["fields"]; !ok {
			t.Error("Expected fields in response")
		}
		if _, ok := issue["renderedFields"]; ok {
			t.Error("Should not have renderedFields without expansion")
		}
		if _, ok := issue["names"]; ok {
			t.Error("Should not have names without expansion")
		}
		if _, ok := issue["schema"]; ok {
			t.Error("Should not have schema without expansion")
		}
		if _, ok := issue["editmeta"]; ok {
			t.Error("Should not have editmeta without expansion")
		}
		if _, ok := issue["transitions"]; ok {
			t.Error("Should not have transitions without expansion")
		}
	})

	// Test 2: renderedFields expansion
	t.Run("RenderedFields", func(t *testing.T) {
		resp, err := http.Get(baseURL + "/rest/api/3/issue/" + issueKey + "?expand=renderedFields")
		if err != nil {
			t.Fatalf("Failed to get issue: %v", err)
		}
		defer resp.Body.Close()

		var issue map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&issue); err != nil {
			t.Fatalf("Failed to decode issue: %v", err)
		}

		rendered, ok := issue["renderedFields"].(map[string]interface{})
		if !ok {
			t.Fatal("Expected renderedFields in response")
		}

		// Check that summary is wrapped in span tags
		if summary, ok := rendered["summary"].(string); ok {
			if !strings.Contains(summary, "<span>") || !strings.Contains(summary, "</span>") {
				t.Errorf("Expected summary to be wrapped in span tags, got: %s", summary)
			}
		}
	})

	// Test 3: names expansion
	t.Run("Names", func(t *testing.T) {
		resp, err := http.Get(baseURL + "/rest/api/3/issue/" + issueKey + "?expand=names")
		if err != nil {
			t.Fatalf("Failed to get issue: %v", err)
		}
		defer resp.Body.Close()

		var issue map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&issue); err != nil {
			t.Fatalf("Failed to decode issue: %v", err)
		}

		names, ok := issue["names"].(map[string]interface{})
		if !ok {
			t.Fatal("Expected names in response")
		}

		// Check that it contains field names
		if len(names) == 0 {
			t.Error("Expected names to contain field mappings")
		}

		// Should have at least summary field
		if _, ok := names["summary"]; !ok {
			t.Error("Expected names to contain 'summary' field")
		}
	})

	// Test 4: schema expansion
	t.Run("Schema", func(t *testing.T) {
		resp, err := http.Get(baseURL + "/rest/api/3/issue/" + issueKey + "?expand=schema")
		if err != nil {
			t.Fatalf("Failed to get issue: %v", err)
		}
		defer resp.Body.Close()

		var issue map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&issue); err != nil {
			t.Fatalf("Failed to decode issue: %v", err)
		}

		schema, ok := issue["schema"].(map[string]interface{})
		if !ok {
			t.Fatal("Expected schema in response")
		}

		// Check that it contains field schemas
		if len(schema) == 0 {
			t.Error("Expected schema to contain field schemas")
		}
	})

	// Test 5: editmeta expansion
	t.Run("EditMeta", func(t *testing.T) {
		resp, err := http.Get(baseURL + "/rest/api/3/issue/" + issueKey + "?expand=editmeta")
		if err != nil {
			t.Fatalf("Failed to get issue: %v", err)
		}
		defer resp.Body.Close()

		var issue map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&issue); err != nil {
			t.Fatalf("Failed to decode issue: %v", err)
		}

		editmeta, ok := issue["editmeta"].(map[string]interface{})
		if !ok {
			t.Fatal("Expected editmeta in response")
		}

		fields, ok := editmeta["fields"].(map[string]interface{})
		if !ok {
			t.Fatal("Expected fields in editmeta")
		}

		if len(fields) == 0 {
			t.Error("Expected editmeta to contain field metadata")
		}
	})

	// Test 6: transitions expansion
	t.Run("Transitions", func(t *testing.T) {
		resp, err := http.Get(baseURL + "/rest/api/3/issue/" + issueKey + "?expand=transitions")
		if err != nil {
			t.Fatalf("Failed to get issue: %v", err)
		}
		defer resp.Body.Close()

		var issue map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&issue); err != nil {
			t.Fatalf("Failed to decode issue: %v", err)
		}

		transitions, ok := issue["transitions"].([]interface{})
		if !ok {
			t.Fatal("Expected transitions array in response")
		}

		// Should have some available transitions
		if len(transitions) == 0 {
			t.Error("Expected at least one available transition")
		}
	})

	// Test 7: Multiple expansions
	t.Run("MultipleExpansions", func(t *testing.T) {
		resp, err := http.Get(baseURL + "/rest/api/3/issue/" + issueKey + "?expand=renderedFields,names,schema")
		if err != nil {
			t.Fatalf("Failed to get issue: %v", err)
		}
		defer resp.Body.Close()

		var issue map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&issue); err != nil {
			t.Fatalf("Failed to decode issue: %v", err)
		}

		// All three should be present
		if _, ok := issue["renderedFields"]; !ok {
			t.Error("Expected renderedFields in response")
		}
		if _, ok := issue["names"]; !ok {
			t.Error("Expected names in response")
		}
		if _, ok := issue["schema"]; !ok {
			t.Error("Expected schema in response")
		}

		// Baseline fields should still be present
		if _, ok := issue["fields"]; !ok {
			t.Error("Expected fields in response")
		}
	})

	// Test 8: Unknown expansion (should be silently ignored)
	t.Run("UnknownExpansion", func(t *testing.T) {
		resp, err := http.Get(baseURL + "/rest/api/3/issue/" + issueKey + "?expand=unknown,names")
		if err != nil {
			t.Fatalf("Failed to get issue: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Errorf("Expected status 200, got %d", resp.StatusCode)
		}

		var issue map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&issue); err != nil {
			t.Fatalf("Failed to decode issue: %v", err)
		}

		// Known expansion should work
		if _, ok := issue["names"]; !ok {
			t.Error("Expected names in response")
		}

		// Unknown expansion should be silently ignored (no error)
		if _, ok := issue["unknown"]; ok {
			t.Error("Unknown expansion should not appear in response")
		}
	})
}

func TestExpressionEvaluate(t *testing.T) {
	sim, err := NewJiraSimulator(ConnectionTest)
	if err != nil {
		t.Fatalf("Failed to create simulator: %v", err)
	}

	baseURL, startErr := sim.Start(t)
	if startErr != nil {
		t.Fatalf("Failed to start simulator: %v", startErr)
	}

	// Create an issue
	createReq := map[string]interface{}{
		"fields": map[string]interface{}{
			"project": map[string]interface{}{
				"key": "TEST",
			},
			"summary":   "Test issue for expression evaluation",
			"issuetype": map[string]interface{}{"id": "1"},
		},
	}

	createBody, _ := json.Marshal(createReq)
	resp, postErr := http.Post(baseURL+"/rest/api/3/issue", "application/json", bytes.NewReader(createBody))
	if postErr != nil {
		t.Fatalf("Failed to create issue: %v", postErr)
	}
	defer resp.Body.Close()

	var createResp map[string]interface{}
	if decodeErr := json.NewDecoder(resp.Body).Decode(&createResp); decodeErr != nil {
		t.Fatalf("Failed to decode create response: %v", decodeErr)
	}

	issueKey := createResp["key"].(string)

	// Set properties at different times
	// Property 1: created first
	prop1Body, _ := json.Marshal("value1")
	req, _ := http.NewRequest(http.MethodPut, baseURL+"/rest/api/3/issue/"+issueKey+"/properties/prop1",
		bytes.NewReader(prop1Body))
	req.Header.Set("Content-Type", "application/json")
	resp1, err1 := http.DefaultClient.Do(req)
	if err1 != nil {
		t.Fatalf("Failed to set prop1: %v", err1)
	}
	resp1.Body.Close()

	// Wait a bit
	time.Sleep(10 * time.Millisecond)
	timeAfterProp1 := time.Now()
	time.Sleep(10 * time.Millisecond)

	// Property 2: created after timeAfterProp1
	prop2Body, _ := json.Marshal("value2")
	req2, _ := http.NewRequest(http.MethodPut, baseURL+"/rest/api/3/issue/"+issueKey+"/properties/prop2",
		bytes.NewReader(prop2Body))
	req2.Header.Set("Content-Type", "application/json")
	resp2, err2 := http.DefaultClient.Do(req2)
	if err2 != nil {
		t.Fatalf("Failed to set prop2: %v", err2)
	}
	resp2.Body.Close()

	// Test 1: Get properties updated since timeAfterProp1 (should only get prop2)
	t.Run("FilteredProperties", func(t *testing.T) {
		evalReq := map[string]interface{}{
			"expression": "ignored",
			"context": map[string]interface{}{
				"issue": map[string]interface{}{
					"key": issueKey,
				},
				"custom": map[string]interface{}{
					"lastSyncedAt": map[string]interface{}{
						"type":  "json",
						"value": timeAfterProp1.Format(time.RFC3339Nano),
					},
				},
			},
		}

		evalBody, _ := json.Marshal(evalReq)
		resp, err := http.Post(baseURL+"/rest/api/3/expression/evaluate",
			"application/json", bytes.NewReader(evalBody))
		if err != nil {
			t.Fatalf("Failed to evaluate expression: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("Expected status 200, got %d: %s", resp.StatusCode, string(body))
		}

		var evalResp map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&evalResp); err != nil {
			t.Fatalf("Failed to decode response: %v", err)
		}

		// Check value field
		value, ok := evalResp["value"].(map[string]interface{})
		if !ok {
			t.Fatal("Expected value object in response")
		}

		properties, ok := value["properties"].([]interface{})
		if !ok {
			t.Fatal("Expected properties array in value")
		}

		// Should only have prop2 (created after timeAfterProp1)
		if len(properties) != 1 {
			t.Errorf("Expected 1 property, got %d", len(properties))
		}

		if len(properties) > 0 {
			prop := properties[0].(map[string]interface{})
			if prop["key"] != "prop2" {
				t.Errorf("Expected key prop2, got %s", prop["key"])
			}
			if prop["value"] != "value2" {
				t.Errorf("Expected value value2, got %v", prop["value"])
			}
		}

		// Check meta field
		if _, ok := evalResp["meta"]; !ok {
			t.Error("Expected meta field in response")
		}
	})

	// Test 2: Null lastSyncedAt (should return empty since all properties are older than "now")
	t.Run("NullLastSyncedAt", func(t *testing.T) {
		evalReq := map[string]interface{}{
			"expression": "ignored",
			"context": map[string]interface{}{
				"issue": map[string]interface{}{
					"key": issueKey,
				},
				"custom": map[string]interface{}{
					"lastSyncedAt": map[string]interface{}{
						"type":  "json",
						"value": nil,
					},
				},
			},
		}

		evalBody, _ := json.Marshal(evalReq)
		resp, err := http.Post(baseURL+"/rest/api/3/expression/evaluate",
			"application/json", bytes.NewReader(evalBody))
		if err != nil {
			t.Fatalf("Failed to evaluate expression: %v", err)
		}
		defer resp.Body.Close()

		var evalResp map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&evalResp); err != nil {
			t.Fatalf("Failed to decode response: %v", err)
		}

		value := evalResp["value"].(map[string]interface{})
		properties := value["properties"].([]interface{})

		// All properties should be filtered out (null = now)
		if len(properties) != 0 {
			t.Errorf("Expected 0 properties with null lastSyncedAt, got %d", len(properties))
		}
	})

	// Test 3: Non-existent issue (should return empty list)
	t.Run("NonExistentIssue", func(t *testing.T) {
		evalReq := map[string]interface{}{
			"expression": "ignored",
			"context": map[string]interface{}{
				"issue": map[string]interface{}{
					"key": "NONEXISTENT-999",
				},
				"custom": map[string]interface{}{
					"lastSyncedAt": map[string]interface{}{
						"type":  "json",
						"value": "2020-01-01T00:00:00Z",
					},
				},
			},
		}

		evalBody, _ := json.Marshal(evalReq)
		resp, err := http.Post(baseURL+"/rest/api/3/expression/evaluate",
			"application/json", bytes.NewReader(evalBody))
		if err != nil {
			t.Fatalf("Failed to evaluate expression: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Errorf("Expected status 200 for non-existent issue, got %d", resp.StatusCode)
		}

		var evalResp map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&evalResp); err != nil {
			t.Fatalf("Failed to decode response: %v", err)
		}

		value := evalResp["value"].(map[string]interface{})
		properties := value["properties"].([]interface{})

		// Should return empty list
		if len(properties) != 0 {
			t.Errorf("Expected empty properties for non-existent issue, got %d", len(properties))
		}
	})

	// Test 4: Old lastSyncedAt (should return all properties)
	t.Run("OldLastSyncedAt", func(t *testing.T) {
		evalReq := map[string]interface{}{
			"expression": "ignored",
			"context": map[string]interface{}{
				"issue": map[string]interface{}{
					"key": issueKey,
				},
				"custom": map[string]interface{}{
					"lastSyncedAt": map[string]interface{}{
						"type":  "json",
						"value": "2020-01-01T00:00:00Z",
					},
				},
			},
		}

		evalBody, _ := json.Marshal(evalReq)
		resp, err := http.Post(baseURL+"/rest/api/3/expression/evaluate",
			"application/json", bytes.NewReader(evalBody))
		if err != nil {
			t.Fatalf("Failed to evaluate expression: %v", err)
		}
		defer resp.Body.Close()

		var evalResp map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&evalResp); err != nil {
			t.Fatalf("Failed to decode response: %v", err)
		}

		value := evalResp["value"].(map[string]interface{})
		properties := value["properties"].([]interface{})

		// Should return both properties
		if len(properties) != 2 {
			t.Errorf("Expected 2 properties, got %d", len(properties))
		}
	})
}

func TestUpdateOperations(t *testing.T) {
	sim, err := NewJiraSimulator(ConnectionTest)
	if err != nil {
		t.Fatalf("Failed to create simulator: %v", err)
	}

	baseURL, startErr := sim.Start(t)
	if startErr != nil {
		t.Fatalf("Failed to start simulator: %v", startErr)
	}

	// Create an issue
	createReq := map[string]interface{}{
		"fields": map[string]interface{}{
			"project": map[string]interface{}{
				"key": "TEST",
			},
			"summary":   "Test issue for update operations",
			"issuetype": map[string]interface{}{"id": "1"},
			"labels":    []string{"initial-label"},
		},
	}

	createBody, _ := json.Marshal(createReq)
	resp, postErr := http.Post(baseURL+"/rest/api/3/issue", "application/json", bytes.NewReader(createBody))
	if postErr != nil {
		t.Fatalf("Failed to create issue: %v", postErr)
	}
	defer resp.Body.Close()

	var createResp map[string]interface{}
	if decodeErr := json.NewDecoder(resp.Body).Decode(&createResp); decodeErr != nil {
		t.Fatalf("Failed to decode create response: %v", decodeErr)
	}

	issueKey := createResp["key"].(string)

	// Add a comment for edit testing
	commentReq := map[string]interface{}{
		"body": "Original comment text",
	}
	commentBody, _ := json.Marshal(commentReq)
	resp, _ = http.Post(baseURL+"/rest/api/3/issue/"+issueKey+"/comment", "application/json", bytes.NewReader(commentBody))
	var commentResp map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&commentResp)
	resp.Body.Close()
	commentID := commentResp["id"].(string)

	// Test 1: Set operation on scalar field
	t.Run("SetScalar", func(t *testing.T) {
		updateReq := map[string]interface{}{
			"update": map[string]interface{}{
				"summary": []map[string]interface{}{
					{"set": "Updated summary via set operation"},
				},
			},
		}

		updateBody, _ := json.Marshal(updateReq)
		req, _ := http.NewRequest(http.MethodPut, baseURL+"/rest/api/3/issue/"+issueKey, bytes.NewReader(updateBody))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Failed to update issue: %v", err)
		}
		resp.Body.Close()

		if resp.StatusCode != http.StatusNoContent {
			t.Errorf("Expected status 204, got %d", resp.StatusCode)
		}

		// Verify the change
		resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey)
		var issue map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&issue)
		resp.Body.Close()

		fields := issue["fields"].(map[string]interface{})
		if fields["summary"] != "Updated summary via set operation" {
			t.Errorf("Expected summary to be updated, got %v", fields["summary"])
		}
	})

	// Test 2: Set operation on array field
	t.Run("SetArray", func(t *testing.T) {
		updateReq := map[string]interface{}{
			"update": map[string]interface{}{
				"labels": []map[string]interface{}{
					{"set": []string{"label1", "label2", "label3"}},
				},
			},
		}

		updateBody, _ := json.Marshal(updateReq)
		req, _ := http.NewRequest(http.MethodPut, baseURL+"/rest/api/3/issue/"+issueKey, bytes.NewReader(updateBody))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Failed to update issue: %v", err)
		}
		resp.Body.Close()

		// Verify the change
		resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey)
		var issue map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&issue)
		resp.Body.Close()

		fields := issue["fields"].(map[string]interface{})
		labels := fields["labels"].([]interface{})
		if len(labels) != 3 {
			t.Errorf("Expected 3 labels, got %d", len(labels))
		}
	})

	// Test 3: Add operation on array
	t.Run("AddToArray", func(t *testing.T) {
		updateReq := map[string]interface{}{
			"update": map[string]interface{}{
				"labels": []map[string]interface{}{
					{"add": "label4"},
					{"add": "label5"},
				},
			},
		}

		updateBody, _ := json.Marshal(updateReq)
		req, _ := http.NewRequest(http.MethodPut, baseURL+"/rest/api/3/issue/"+issueKey, bytes.NewReader(updateBody))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Failed to update issue: %v", err)
		}
		resp.Body.Close()

		// Verify the change
		resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey)
		var issue map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&issue)
		resp.Body.Close()

		fields := issue["fields"].(map[string]interface{})
		labels := fields["labels"].([]interface{})
		if len(labels) != 5 {
			t.Errorf("Expected 5 labels after add, got %d", len(labels))
		}
	})

	// Test 4: Remove operation on array
	t.Run("RemoveFromArray", func(t *testing.T) {
		updateReq := map[string]interface{}{
			"update": map[string]interface{}{
				"labels": []map[string]interface{}{
					{"remove": "label2"},
				},
			},
		}

		updateBody, _ := json.Marshal(updateReq)
		req, _ := http.NewRequest(http.MethodPut, baseURL+"/rest/api/3/issue/"+issueKey, bytes.NewReader(updateBody))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Failed to update issue: %v", err)
		}
		resp.Body.Close()

		// Verify the change
		resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey)
		var issue map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&issue)
		resp.Body.Close()

		fields := issue["fields"].(map[string]interface{})
		labels := fields["labels"].([]interface{})
		if len(labels) != 4 {
			t.Errorf("Expected 4 labels after remove, got %d", len(labels))
		}

		// Verify label2 is gone
		for _, label := range labels {
			if label == "label2" {
				t.Error("label2 should have been removed")
			}
		}
	})

	// Test 5: Remove non-existent item (should fail silently)
	t.Run("RemoveNonExistent", func(t *testing.T) {
		// Get current label count
		resp, _ := http.Get(baseURL + "/rest/api/3/issue/" + issueKey)
		var issueBefore map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&issueBefore)
		resp.Body.Close()
		fieldsBefore := issueBefore["fields"].(map[string]interface{})
		labelsBefore := fieldsBefore["labels"].([]interface{})
		countBefore := len(labelsBefore)

		updateReq := map[string]interface{}{
			"update": map[string]interface{}{
				"labels": []map[string]interface{}{
					{"remove": "non-existent-label"},
				},
			},
		}

		updateBody, _ := json.Marshal(updateReq)
		req, _ := http.NewRequest(http.MethodPut, baseURL+"/rest/api/3/issue/"+issueKey, bytes.NewReader(updateBody))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Failed to update issue: %v", err)
		}
		resp.Body.Close()

		// Should succeed with no change
		if resp.StatusCode != http.StatusNoContent {
			t.Errorf("Expected status 204, got %d", resp.StatusCode)
		}

		// Verify no change
		resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey)
		var issueAfter map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&issueAfter)
		resp.Body.Close()

		fieldsAfter := issueAfter["fields"].(map[string]interface{})
		labelsAfter := fieldsAfter["labels"].([]interface{})
		if len(labelsAfter) != countBefore {
			t.Errorf("Label count should not change when removing non-existent, was %d, now %d", countBefore, len(labelsAfter))
		}
	})

	// Test 6: Add comment via update operation
	t.Run("AddCommentViaUpdate", func(t *testing.T) {
		updateReq := map[string]interface{}{
			"update": map[string]interface{}{
				"comment": []map[string]interface{}{
					{
						"add": map[string]interface{}{
							"body": "Comment added via update operation",
						},
					},
				},
			},
		}

		updateBody, _ := json.Marshal(updateReq)
		req, _ := http.NewRequest(http.MethodPut, baseURL+"/rest/api/3/issue/"+issueKey, bytes.NewReader(updateBody))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Failed to update issue with comment: %v", err)
		}
		resp.Body.Close()

		if resp.StatusCode != http.StatusNoContent {
			t.Errorf("Expected status 204, got %d", resp.StatusCode)
		}

		// Verify the comment was added
		resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey + "/comment")
		var commentsResp map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&commentsResp)
		resp.Body.Close()

		comments := commentsResp["comments"].([]interface{})
		// Should have 2 comments now (one from setup, one from this test)
		if len(comments) != 2 {
			t.Errorf("Expected 2 comments after adding via update, got %d", len(comments))
		}

		// Verify the new comment content
		lastComment := comments[len(comments)-1].(map[string]interface{})
		if lastComment["body"] != "Comment added via update operation" {
			t.Errorf("Expected comment body 'Comment added via update operation', got %v", lastComment["body"])
		}

		// Also verify it appears in the issue's comment field
		resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey)
		var issue map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&issue)
		resp.Body.Close()

		fields := issue["fields"].(map[string]interface{})
		commentPage := fields["comment"].(map[string]interface{})
		issueComments := commentPage["comments"].([]interface{})
		if len(issueComments) != 2 {
			t.Errorf("Expected 2 comments in issue fields, got %d", len(issueComments))
		}
	})

	// Test 7: Edit operation on comment
	t.Run("EditComment", func(t *testing.T) {
		updateReq := map[string]interface{}{
			"update": map[string]interface{}{
				"comment": []map[string]interface{}{
					{
						"edit": map[string]interface{}{
							"id":   commentID,
							"body": "Updated comment text",
						},
					},
				},
			},
		}

		updateBody, _ := json.Marshal(updateReq)
		req, _ := http.NewRequest(http.MethodPut, baseURL+"/rest/api/3/issue/"+issueKey, bytes.NewReader(updateBody))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Failed to update issue: %v", err)
		}
		resp.Body.Close()

		// Verify the comment was updated
		resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey + "/comment")
		var commentsResp map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&commentsResp)
		resp.Body.Close()

		comments := commentsResp["comments"].([]interface{})
		found := false
		for _, c := range comments {
			comment := c.(map[string]interface{})
			if comment["id"] == commentID {
				found = true
				if comment["body"] != "Updated comment text" {
					t.Errorf("Expected comment body to be updated, got %v", comment["body"])
				}
			}
		}
		if !found {
			t.Error("Comment not found after edit")
		}
	})

	// Test 8: Combination of fields and update (mutually exclusive per field)
	t.Run("FieldsAndUpdate", func(t *testing.T) {
		updateReq := map[string]interface{}{
			"fields": map[string]interface{}{
				"description": "Set via fields",
			},
			"update": map[string]interface{}{
				"summary": []map[string]interface{}{
					{"set": "Set via update"},
				},
			},
		}

		updateBody, _ := json.Marshal(updateReq)
		req, _ := http.NewRequest(http.MethodPut, baseURL+"/rest/api/3/issue/"+issueKey, bytes.NewReader(updateBody))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Failed to update issue: %v", err)
		}
		resp.Body.Close()

		// Verify both changes
		resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey)
		var issue map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&issue)
		resp.Body.Close()

		fields := issue["fields"].(map[string]interface{})
		if fields["description"] != "Set via fields" {
			t.Errorf("Expected description set via fields, got %v", fields["description"])
		}
		if fields["summary"] != "Set via update" {
			t.Errorf("Expected summary set via update, got %v", fields["summary"])
		}
	})

	// Test 9: returnIssue=true parameter
	t.Run("ReturnIssue", func(t *testing.T) {
		updateReq := map[string]interface{}{
			"fields": map[string]interface{}{
				"summary": "Updated with returnIssue",
			},
		}

		updateBody, _ := json.Marshal(updateReq)
		req, _ := http.NewRequest(http.MethodPut, baseURL+"/rest/api/3/issue/"+issueKey+"?returnIssue=true", bytes.NewReader(updateBody))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Failed to update issue: %v", err)
		}
		defer resp.Body.Close()

		// Should return 200 OK with issue body
		if resp.StatusCode != http.StatusOK {
			t.Errorf("Expected status 200 with returnIssue=true, got %d", resp.StatusCode)
		}

		// Should have issue in response
		var issue map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&issue); err != nil {
			t.Fatalf("Failed to decode issue response: %v", err)
		}

		// Verify the issue was returned
		if issue["key"] != issueKey {
			t.Errorf("Expected issue key %s, got %v", issueKey, issue["key"])
		}

		fields := issue["fields"].(map[string]interface{})
		if fields["summary"] != "Updated with returnIssue" {
			t.Errorf("Expected summary to be updated, got %v", fields["summary"])
		}

		// Verify comment field is in CommentPage format
		commentField, ok := fields["comment"].(map[string]interface{})
		if !ok {
			t.Error("Expected comment field to be a map (CommentPage), got different type")
		} else {
			if _, hasComments := commentField["comments"]; !hasComments {
				t.Error("Expected comment field to have 'comments' array")
			}
			if _, hasMaxResults := commentField["maxResults"]; !hasMaxResults {
				t.Error("Expected comment field to have 'maxResults'")
			}
			if _, hasTotal := commentField["total"]; !hasTotal {
				t.Error("Expected comment field to have 'total'")
			}
			if _, hasStartAt := commentField["startAt"]; !hasStartAt {
				t.Error("Expected comment field to have 'startAt'")
			}
		}
	})

	// Test 10: returnIssue=false (default behavior)
	t.Run("NoReturnIssue", func(t *testing.T) {
		updateReq := map[string]interface{}{
			"fields": map[string]interface{}{
				"summary": "Updated without returnIssue",
			},
		}

		updateBody, _ := json.Marshal(updateReq)
		req, _ := http.NewRequest(http.MethodPut, baseURL+"/rest/api/3/issue/"+issueKey, bytes.NewReader(updateBody))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Failed to update issue: %v", err)
		}
		defer resp.Body.Close()

		// Should return 204 No Content (default)
		if resp.StatusCode != http.StatusNoContent {
			t.Errorf("Expected status 204 without returnIssue, got %d", resp.StatusCode)
		}

		// Body should be empty
		body, _ := io.ReadAll(resp.Body)
		if len(body) > 0 {
			t.Errorf("Expected empty body with 204, got %d bytes", len(body))
		}
	})
}

// TestCommentPageStructure verifies that comments are returned in CommentPage format
func TestCommentPageStructure(t *testing.T) {
	sim, simErr := NewJiraSimulator("test")
	if simErr != nil {
		t.Fatalf("Failed to create simulator: %v", simErr)
	}
	baseURL, startErr := sim.Start(t)
	if startErr != nil {
		t.Fatalf("Failed to start simulator: %v", startErr)
	}

	// Create an issue
	issueReq := map[string]interface{}{
		"fields": map[string]interface{}{
			"project":   map[string]interface{}{"key": "TEST"},
			"issuetype": map[string]interface{}{"id": "1"},
			"summary":   "Test issue with comments",
		},
	}
	issueBody, _ := json.Marshal(issueReq)
	resp, _ := http.Post(baseURL+"/rest/api/3/issue", "application/json", bytes.NewReader(issueBody))
	var issueResp map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&issueResp)
	resp.Body.Close()
	issueKey := issueResp["key"].(string)

	// Add a comment
	commentReq := map[string]interface{}{
		"body": "First comment",
	}
	commentBody, _ := json.Marshal(commentReq)
	resp, _ = http.Post(baseURL+"/rest/api/3/issue/"+issueKey+"/comment", "application/json", bytes.NewReader(commentBody))
	resp.Body.Close()

	// Add another comment
	commentReq = map[string]interface{}{
		"body": "Second comment",
	}
	commentBody, _ = json.Marshal(commentReq)
	resp, _ = http.Post(baseURL+"/rest/api/3/issue/"+issueKey+"/comment", "application/json", bytes.NewReader(commentBody))
	resp.Body.Close()

	// Get the issue and verify comment structure
	resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey)
	var issue map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&issue)
	resp.Body.Close()

	// Check that fields contains comment
	fields, ok := issue["fields"].(map[string]interface{})
	if !ok {
		t.Fatal("Expected fields to be a map")
	}

	commentField, ok := fields["comment"].(map[string]interface{})
	if !ok {
		t.Fatal("Expected comment field to be a map (CommentPage)")
	}

	// Verify CommentPage structure
	if _, hasComments := commentField["comments"]; !hasComments {
		t.Error("Expected comment field to have 'comments' array")
	}
	if _, hasMaxResults := commentField["maxResults"]; !hasMaxResults {
		t.Error("Expected comment field to have 'maxResults'")
	}
	if _, hasTotal := commentField["total"]; !hasTotal {
		t.Error("Expected comment field to have 'total'")
	}
	if _, hasStartAt := commentField["startAt"]; !hasStartAt {
		t.Error("Expected comment field to have 'startAt'")
	}

	// Verify values
	comments := commentField["comments"].([]interface{})
	if len(comments) != 2 {
		t.Errorf("Expected 2 comments, got %d", len(comments))
	}
	if commentField["maxResults"].(float64) != 2 {
		t.Errorf("Expected maxResults=2, got %v", commentField["maxResults"])
	}
	if commentField["total"].(float64) != 2 {
		t.Errorf("Expected total=2, got %v", commentField["total"])
	}
	if commentField["startAt"].(float64) != 0 {
		t.Errorf("Expected startAt=0, got %v", commentField["startAt"])
	}
	// Scripts sync comments written after a floor time, so whole seconds
	// would drop a comment written in the same second as the floor.
	for _, c := range comments {
		created := c.(map[string]interface{})["created"].(string)
		if _, err := time.Parse(timestampFormat, created); err != nil {
			t.Errorf("Expected created %q to carry milliseconds as Jira does: %v", created, err)
		}
	}
}

// TestComponentExpansion verifies that components are expanded to full objects when returning issues
func TestComponentExpansion(t *testing.T) {
	sim, simErr := NewJiraSimulator("test")
	if simErr != nil {
		t.Fatalf("Failed to create simulator: %v", simErr)
	}
	baseURL, startErr := sim.Start(t)
	if startErr != nil {
		t.Fatalf("Failed to start simulator: %v", startErr)
	}

	// Create an issue with components (just IDs)
	issueReq := map[string]interface{}{
		"fields": map[string]interface{}{
			"project":   map[string]interface{}{"key": "TEST"},
			"issuetype": map[string]interface{}{"id": "1"},
			"summary":   "Test issue with components",
			"components": []interface{}{
				map[string]interface{}{"id": "10732"},
				map[string]interface{}{"id": "10729"},
			},
		},
	}
	issueBody, _ := json.Marshal(issueReq)
	resp, _ := http.Post(baseURL+"/rest/api/3/issue", "application/json", bytes.NewReader(issueBody))
	var issueResp map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&issueResp)
	resp.Body.Close()
	issueKey := issueResp["key"].(string)

	// Get the issue and verify components are expanded
	resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey)
	var issue map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&issue)
	resp.Body.Close()

	fields, ok := issue["fields"].(map[string]interface{})
	if !ok {
		t.Fatal("Expected fields to be a map")
	}

	components, ok := fields["components"].([]interface{})
	if !ok {
		t.Fatal("Expected components field to be an array")
	}

	// Verify we have 2 components
	if len(components) != 2 {
		t.Errorf("Expected 2 components, got %d", len(components))
	}

	// Verify first component is fully expanded
	comp1 := components[0].(map[string]interface{})
	if comp1["id"] != "10732" {
		t.Errorf("Expected component ID 10732, got %v", comp1["id"])
	}
	if comp1["name"] != "Disk" {
		t.Errorf("Expected component name 'Disk', got %v", comp1["name"])
	}
	if comp1["description"] != "HDD/SSD related issues" {
		t.Errorf("Expected component description, got %v", comp1["description"])
	}
	if comp1["self"] == nil || comp1["self"] == "" {
		t.Error("Expected component to have 'self' URL")
	}

	// Verify second component
	comp2 := components[1].(map[string]interface{})
	if comp2["id"] != "10729" {
		t.Errorf("Expected component ID 10729, got %v", comp2["id"])
	}
	if comp2["name"] != "GPU" {
		t.Errorf("Expected component name 'GPU', got %v", comp2["name"])
	}
}

// TestComponentExpansionWithReturnIssue verifies that components are expanded when returnIssue=true
func TestComponentExpansionWithReturnIssue(t *testing.T) {
	sim, simErr := NewJiraSimulator("test")
	if simErr != nil {
		t.Fatalf("Failed to create simulator: %v", simErr)
	}
	baseURL, startErr := sim.Start(t)
	if startErr != nil {
		t.Fatalf("Failed to start simulator: %v", startErr)
	}

	// Create an issue
	issueReq := map[string]interface{}{
		"fields": map[string]interface{}{
			"project":   map[string]interface{}{"key": "TEST"},
			"issuetype": map[string]interface{}{"id": "1"},
			"summary":   "Test issue for component update",
		},
	}
	issueBody, _ := json.Marshal(issueReq)
	resp, _ := http.Post(baseURL+"/rest/api/3/issue", "application/json", bytes.NewReader(issueBody))
	var issueResp map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&issueResp)
	resp.Body.Close()
	issueKey := issueResp["key"].(string)

	// Update the issue to add components with returnIssue=true
	updateReq := map[string]interface{}{
		"fields": map[string]interface{}{
			"components": []interface{}{
				map[string]interface{}{"id": "10730"}, // Network component
			},
		},
	}
	updateBody, _ := json.Marshal(updateReq)
	req, _ := http.NewRequest(http.MethodPut, baseURL+"/rest/api/3/issue/"+issueKey+"?returnIssue=true", bytes.NewReader(updateBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Failed to update issue: %v", err)
	}
	defer resp.Body.Close()

	// Should return 200 OK with issue body
	if resp.StatusCode != http.StatusOK {
		t.Errorf("Expected status 200, got %d", resp.StatusCode)
	}

	var issue map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&issue)

	fields := issue["fields"].(map[string]interface{})
	components := fields["components"].([]interface{})

	if len(components) != 1 {
		t.Errorf("Expected 1 component, got %d", len(components))
	}

	comp := components[0].(map[string]interface{})
	if comp["id"] != "10730" {
		t.Errorf("Expected component ID 10730, got %v", comp["id"])
	}
	if comp["name"] != "Network" {
		t.Errorf("Expected component name 'Network', got %v", comp["name"])
	}
	if comp["description"] != "Network connectivity issues" {
		t.Errorf("Expected component description, got %v", comp["description"])
	}

	// Verify components field is an array type, not a scalar
	componentsRaw := fields["components"]
	_, isArray := componentsRaw.([]interface{})
	if !isArray {
		t.Errorf("Expected components to be an array, got type %T with value %v", componentsRaw, componentsRaw)
	}
}

// TestSingleComponentIsArray verifies that a single component is returned as an array, not a scalar
func TestSingleComponentIsArray(t *testing.T) {
	sim, simErr := NewJiraSimulator("test")
	if simErr != nil {
		t.Fatalf("Failed to create simulator: %v", simErr)
	}
	baseURL, startErr := sim.Start(t)
	if startErr != nil {
		t.Fatalf("Failed to start simulator: %v", startErr)
	}

	// Create an issue with a single component
	issueReq := map[string]interface{}{
		"fields": map[string]interface{}{
			"project":   map[string]interface{}{"key": "TEST"},
			"issuetype": map[string]interface{}{"id": "1"},
			"summary":   "Test single component array",
			"components": []interface{}{
				map[string]interface{}{"id": "10732"}, // Single component
			},
		},
	}
	issueBody, _ := json.Marshal(issueReq)
	resp, _ := http.Post(baseURL+"/rest/api/3/issue", "application/json", bytes.NewReader(issueBody))
	var issueResp map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&issueResp)
	resp.Body.Close()
	issueKey := issueResp["key"].(string)

	// Get the issue
	resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey)
	var issue map[string]interface{}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if err := json.Unmarshal(body, &issue); err != nil {
		t.Fatalf("Failed to unmarshal response: %v", err)
	}

	fields := issue["fields"].(map[string]interface{})
	componentsRaw := fields["components"]

	// Critical check: components must be an array, not a scalar
	components, isArray := componentsRaw.([]interface{})
	if !isArray {
		t.Fatalf("CRITICAL: components field is not an array! Type: %T, Value: %v", componentsRaw, componentsRaw)
	}

	if len(components) != 1 {
		t.Errorf("Expected 1 component, got %d", len(components))
	}

	comp := components[0].(map[string]interface{})
	if comp["id"] != "10732" {
		t.Errorf("Expected component ID 10732, got %v", comp["id"])
	}
	if comp["name"] != "Disk" {
		t.Errorf("Expected component name 'Disk', got %v", comp["name"])
	}

	// Also test with PUT and returnIssue=true
	updateReq := map[string]interface{}{
		"fields": map[string]interface{}{
			"components": []interface{}{
				map[string]interface{}{"id": "10729"}, // Different single component
			},
		},
	}
	updateBody, _ := json.Marshal(updateReq)
	req, _ := http.NewRequest(http.MethodPut, baseURL+"/rest/api/3/issue/"+issueKey+"?returnIssue=true", bytes.NewReader(updateBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Failed to update issue: %v", err)
	}

	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()

	if err := json.Unmarshal(body, &issue); err != nil {
		t.Fatalf("Failed to unmarshal update response: %v", err)
	}

	fields = issue["fields"].(map[string]interface{})
	componentsRaw = fields["components"]

	// Critical check again for PUT response
	components, isArray = componentsRaw.([]interface{})
	if !isArray {
		t.Fatalf("CRITICAL: components field from PUT is not an array! Type: %T, Value: %v", componentsRaw, componentsRaw)
	}

	if len(components) != 1 {
		t.Errorf("Expected 1 component after update, got %d", len(components))
	}

	comp = components[0].(map[string]interface{})
	if comp["id"] != "10729" {
		t.Errorf("Expected component ID 10729, got %v", comp["id"])
	}
}

// TestCommentViaUpdateOperation verifies comments added via update/add operation
func TestCommentViaUpdateOperation(t *testing.T) {
	sim, simErr := NewJiraSimulator("test")
	if simErr != nil {
		t.Fatalf("Failed to create simulator: %v", simErr)
	}
	baseURL, startErr := sim.Start(t)
	if startErr != nil {
		t.Fatalf("Failed to start simulator: %v", startErr)
	}

	// Create an issue
	issueReq := map[string]interface{}{
		"fields": map[string]interface{}{
			"project":   map[string]interface{}{"key": "TEST"},
			"issuetype": map[string]interface{}{"id": "1"},
			"summary":   "Test issue",
		},
	}
	issueBody, _ := json.Marshal(issueReq)
	resp, _ := http.Post(baseURL+"/rest/api/3/issue", "application/json", bytes.NewReader(issueBody))
	var issueResp map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&issueResp)
	resp.Body.Close()
	issueKey := issueResp["key"].(string)

	t.Logf("Created issue: %s", issueKey)

	// Add comment via update operation (how the integration layer does it)
	updateReq := map[string]interface{}{
		"update": map[string]interface{}{
			"comment": []map[string]interface{}{
				{
					"add": map[string]interface{}{
						"body": "comment added via update",
					},
				},
			},
		},
	}
	updateBody, _ := json.Marshal(updateReq)
	req, _ := http.NewRequest(http.MethodPut, baseURL+"/rest/api/3/issue/"+issueKey, bytes.NewReader(updateBody))
	req.Header.Set("Content-Type", "application/json")
	resp, _ = http.DefaultClient.Do(req)
	resp.Body.Close()

	t.Logf("Update response status: %d", resp.StatusCode)

	// Get comments
	resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey + "/comment")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	t.Logf("Comments response: %s", string(body))

	var commentsResp map[string]interface{}
	json.Unmarshal(body, &commentsResp)

	comments := commentsResp["comments"].([]interface{})
	if len(comments) != 1 {
		t.Errorf("Expected 1 comment, got %d", len(comments))
	}
}

// TestGetCommentsEndpoint verifies the GET /comment endpoint returns stored comments
func TestGetCommentsEndpoint(t *testing.T) {
	sim, simErr := NewJiraSimulator("test")
	if simErr != nil {
		t.Fatalf("Failed to create simulator: %v", simErr)
	}
	baseURL, startErr := sim.Start(t)
	if startErr != nil {
		t.Fatalf("Failed to start simulator: %v", startErr)
	}

	// Create an issue with a comment
	issueReq := map[string]interface{}{
		"fields": map[string]interface{}{
			"project":   map[string]interface{}{"key": "TEST"},
			"issuetype": map[string]interface{}{"id": "1"},
			"summary":   "Test issue with comment",
			"comment":   "this is a comment",
		},
	}
	issueBody, _ := json.Marshal(issueReq)
	resp, _ := http.Post(baseURL+"/rest/api/3/issue", "application/json", bytes.NewReader(issueBody))
	var issueResp map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&issueResp)
	resp.Body.Close()
	issueID := issueResp["id"].(string)
	issueKey := issueResp["key"].(string)

	t.Logf("Created issue: ID=%s, Key=%s", issueID, issueKey)

	// Try to get comments using the ID (like the user's example)
	resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueID + "/comment?expand=renderedBody%2Cproperties&maxResults=10&orderBy=%2Bcreated&startAt=0")
	var commentsResp map[string]interface{}
	body, _ := io.ReadAll(resp.Body)
	json.Unmarshal(body, &commentsResp)
	resp.Body.Close()

	t.Logf("Comments response: %s", string(body))

	comments, ok := commentsResp["comments"].([]interface{})
	if !ok {
		t.Fatalf("Expected comments array, got %T", commentsResp["comments"])
	}

	if len(comments) != 1 {
		t.Errorf("Expected 1 comment when accessing by ID, got %d", len(comments))
	}

	// Also try with the key
	resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey + "/comment")
	json.NewDecoder(resp.Body).Decode(&commentsResp)
	resp.Body.Close()

	comments = commentsResp["comments"].([]interface{})
	if len(comments) != 1 {
		t.Errorf("Expected 1 comment when accessing by Key, got %d", len(comments))
	}
}

// TestCommentViaFieldsSection verifies comments can be added via fields section
func TestCommentViaFieldsSection(t *testing.T) {
	sim, simErr := NewJiraSimulator("test")
	if simErr != nil {
		t.Fatalf("Failed to create simulator: %v", simErr)
	}
	baseURL, startErr := sim.Start(t)
	if startErr != nil {
		t.Fatalf("Failed to start simulator: %v", startErr)
	}

	// Create an issue
	issueReq := map[string]interface{}{
		"fields": map[string]interface{}{
			"project":   map[string]interface{}{"key": "TEST"},
			"issuetype": map[string]interface{}{"id": "1"},
			"summary":   "Test issue",
		},
	}
	issueBody, _ := json.Marshal(issueReq)
	resp, _ := http.Post(baseURL+"/rest/api/3/issue", "application/json", bytes.NewReader(issueBody))
	var issueResp map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&issueResp)
	resp.Body.Close()
	issueKey := issueResp["key"].(string)

	// Update issue with comment via fields section
	updateReq := map[string]interface{}{
		"fields": map[string]interface{}{
			"comment": "this is a comment added via fields",
		},
	}
	updateBody, _ := json.Marshal(updateReq)
	req, _ := http.NewRequest(http.MethodPut, baseURL+"/rest/api/3/issue/"+issueKey, bytes.NewReader(updateBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Failed to update issue: %v", err)
	}
	resp.Body.Close()

	// Verify comment was added
	resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey + "/comment")
	var commentsResp map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&commentsResp)
	resp.Body.Close()

	comments := commentsResp["comments"].([]interface{})
	if len(comments) != 1 {
		t.Errorf("Expected 1 comment, got %d", len(comments))
	}

	if len(comments) > 0 {
		comment := comments[0].(map[string]interface{})
		if comment["body"] != "this is a comment added via fields" {
			t.Errorf("Expected comment body to match, got %v", comment["body"])
		}
	}

	// Also verify it appears when getting the issue
	resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey)
	var issue map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&issue)
	resp.Body.Close()

	fields := issue["fields"].(map[string]interface{})
	commentPage := fields["comment"].(map[string]interface{})
	issueComments := commentPage["comments"].([]interface{})
	if len(issueComments) != 1 {
		t.Errorf("Expected 1 comment in issue fields, got %d", len(issueComments))
	}
}

// TestComponentNormalization verifies that component scalars get normalized to arrays
func TestComponentNormalization(t *testing.T) {
	sim, simErr := NewJiraSimulator("test")
	if simErr != nil {
		t.Fatalf("Failed to create simulator: %v", simErr)
	}
	baseURL, startErr := sim.Start(t)
	if startErr != nil {
		t.Fatalf("Failed to start simulator: %v", startErr)
	}

	// Test 1: Create issue with component as string - should be normalized to array
	issueReq := map[string]interface{}{
		"fields": map[string]interface{}{
			"project":    map[string]interface{}{"key": "TEST"},
			"issuetype":  map[string]interface{}{"id": "1"},
			"summary":    "Test component string normalization",
			"components": "GPU", // Just a string!
		},
	}
	issueBody, _ := json.Marshal(issueReq)
	resp, _ := http.Post(baseURL+"/rest/api/3/issue", "application/json", bytes.NewReader(issueBody))
	var issueResp map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&issueResp)
	resp.Body.Close()
	issueKey := issueResp["key"].(string)

	// Get the issue and verify components is an array
	resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	var issue map[string]interface{}
	if err := json.Unmarshal(body, &issue); err != nil {
		t.Fatalf("Failed to unmarshal response: %v", err)
	}

	fields := issue["fields"].(map[string]interface{})
	componentsRaw := fields["components"]

	// CRITICAL: Even though we sent a string, it should be normalized to an array
	components, isArray := componentsRaw.([]interface{})
	if !isArray {
		t.Fatalf("CRITICAL: string component not normalized to array! Type: %T, Value: %v", componentsRaw, componentsRaw)
	}

	if len(components) != 1 {
		t.Errorf("Expected 1 component after string normalization, got %d", len(components))
	}

	comp := components[0].(map[string]interface{})
	if comp["name"] != "GPU" {
		t.Errorf("Expected component name 'GPU', got %v", comp["name"])
	}
	if comp["id"] != "10729" {
		t.Errorf("Expected component to be looked up by name and have ID 10729, got %v", comp["id"])
	}

	// Test 2: Create issue with single component object (not array) - should be normalized
	issueReq = map[string]interface{}{
		"fields": map[string]interface{}{
			"project":    map[string]interface{}{"key": "TEST"},
			"issuetype":  map[string]interface{}{"id": "1"},
			"summary":    "Test component normalization",
			"components": map[string]interface{}{"id": "10732"}, // Single object, not array!
		},
	}
	issueBody, _ = json.Marshal(issueReq)
	resp, _ = http.Post(baseURL+"/rest/api/3/issue", "application/json", bytes.NewReader(issueBody))
	issueResp = map[string]interface{}{}
	json.NewDecoder(resp.Body).Decode(&issueResp)
	resp.Body.Close()
	issueKey = issueResp["key"].(string)

	// Get the issue and verify components is an array
	resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey)
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()

	issue = map[string]interface{}{}
	if err := json.Unmarshal(body, &issue); err != nil {
		t.Fatalf("Failed to unmarshal response: %v", err)
	}

	fields = issue["fields"].(map[string]interface{})
	componentsRaw = fields["components"]

	// CRITICAL: Even though we sent a single object, it should be normalized to an array
	components, isArray = componentsRaw.([]interface{})
	if !isArray {
		t.Fatalf("CRITICAL: components not normalized to array! Type: %T, Value: %v", componentsRaw, componentsRaw)
	}

	if len(components) != 1 {
		t.Errorf("Expected 1 component after normalization, got %d", len(components))
	}

	comp = components[0].(map[string]interface{})
	if comp["id"] != "10732" {
		t.Errorf("Expected component ID 10732, got %v", comp["id"])
	}

	// Test 3: Update with single component object (not array) via PUT
	updateReq := map[string]interface{}{
		"fields": map[string]interface{}{
			"components": map[string]interface{}{"id": "10729"}, // Single object again
		},
	}
	updateBody, _ := json.Marshal(updateReq)
	req, _ := http.NewRequest(http.MethodPut, baseURL+"/rest/api/3/issue/"+issueKey+"?returnIssue=true", bytes.NewReader(updateBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Failed to update issue: %v", err)
	}

	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()

	if unmarshalErr := json.Unmarshal(body, &issue); unmarshalErr != nil {
		t.Fatalf("Failed to unmarshal update response: %v", unmarshalErr)
	}

	fields = issue["fields"].(map[string]interface{})
	componentsRaw = fields["components"]

	// Verify normalization after PUT
	components, isArray = componentsRaw.([]interface{})
	if !isArray {
		t.Fatalf("CRITICAL: components not normalized after PUT! Type: %T, Value: %v", componentsRaw, componentsRaw)
	}

	if len(components) != 1 {
		t.Errorf("Expected 1 component after PUT, got %d", len(components))
	}

	comp = components[0].(map[string]interface{})
	if comp["id"] != "10729" {
		t.Errorf("Expected component ID 10729 after PUT, got %v", comp["id"])
	}

	// Test 4: Update via set operation
	updateReq = map[string]interface{}{
		"update": map[string]interface{}{
			"components": []interface{}{
				map[string]interface{}{
					"set": map[string]interface{}{"id": "10730"}, // Single object in set
				},
			},
		},
	}
	updateBody, _ = json.Marshal(updateReq)
	req, _ = http.NewRequest(http.MethodPut, baseURL+"/rest/api/3/issue/"+issueKey+"?returnIssue=true", bytes.NewReader(updateBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Failed to update issue with set operation: %v", err)
	}

	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()

	if unmarshalErr := json.Unmarshal(body, &issue); unmarshalErr != nil {
		t.Fatalf("Failed to unmarshal set operation response: %v", unmarshalErr)
	}

	fields = issue["fields"].(map[string]interface{})
	componentsRaw = fields["components"]

	// Verify normalization after set operation
	components, isArray = componentsRaw.([]interface{})
	if !isArray {
		t.Fatalf("CRITICAL: components not normalized after set! Type: %T, Value: %v", componentsRaw, componentsRaw)
	}

	if len(components) != 1 {
		t.Errorf("Expected 1 component after set, got %d", len(components))
	}

	comp = components[0].(map[string]interface{})
	if comp["id"] != "10730" {
		t.Errorf("Expected component ID 10730 after set, got %v", comp["id"])
	}
}

// uploadTestAttachment uploads a small in-memory file to an issue and returns the Attachment list.
func uploadTestAttachment(t *testing.T, baseURL, issueKey, filename string, content []byte) []Attachment {
	t.Helper()

	var formBody bytes.Buffer
	mw := multipart.NewWriter(&formBody)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("Failed to create form file: %v", err)
	}
	fw.Write(content)
	mw.Close()

	req, err := http.NewRequest(http.MethodPost,
		baseURL+"/rest/api/3/issue/"+issueKey+"/attachments",
		&formBody)
	if err != nil {
		t.Fatalf("Failed to build upload request: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Atlassian-Token", "no-check")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Upload request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("Expected 200 from upload, got %d: %s", resp.StatusCode, string(body))
	}

	var attachments []Attachment
	if err := json.NewDecoder(resp.Body).Decode(&attachments); err != nil {
		t.Fatalf("Failed to decode attachment response: %v", err)
	}
	return attachments
}

// TestAttachmentUploadRejectsNonListAttachmentField verifies that an upload to
// an issue whose attachment field is not a list is rejected and releases the
// simulator lock. The test calls ServeHTTP directly because a held lock would
// also block the server's stop function.
func TestAttachmentUploadRejectsNonListAttachmentField(t *testing.T) {
	sim, err := NewJiraSimulator(ConnectionTest)
	if err != nil {
		t.Fatalf("Failed to create simulator: %v", err)
	}

	issueBody, _ := json.Marshal(map[string]interface{}{
		"fields": map[string]interface{}{
			"project":    map[string]interface{}{"key": "TEST"},
			"issuetype":  map[string]interface{}{"id": "1"},
			"summary":    "Attachment field is not a list",
			"attachment": "not a list",
		},
	})
	createRec := httptest.NewRecorder()
	sim.ServeHTTP(createRec, httptest.NewRequest(http.MethodPost, "/rest/api/3/issue", bytes.NewReader(issueBody)))
	if createRec.Code != http.StatusCreated {
		t.Fatalf("Expected 201 from create, got %d: %s", createRec.Code, createRec.Body.String())
	}
	var created map[string]interface{}
	if err := json.NewDecoder(createRec.Body).Decode(&created); err != nil {
		t.Fatalf("Failed to decode create response: %v", err)
	}
	issueKey := created["key"].(string)

	upload := func() (code int, panicked any) {
		defer func() { panicked = recover() }()
		var formBody bytes.Buffer
		mw := multipart.NewWriter(&formBody)
		fw, err := mw.CreateFormFile("file", "test.txt")
		if err != nil {
			t.Fatalf("Failed to create form file: %v", err)
		}
		fw.Write([]byte("hello"))
		mw.Close()
		req := httptest.NewRequest(http.MethodPost, "/rest/api/3/issue/"+issueKey+"/attachments", &formBody)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("X-Atlassian-Token", "no-check")
		rec := httptest.NewRecorder()
		sim.ServeHTTP(rec, req)
		return rec.Code, nil
	}

	code, panicked := upload()
	if panicked != nil {
		t.Errorf("Upload panicked: %v", panicked)
	}
	if !sim.mu.TryLock() {
		t.Fatal("Upload left the simulator lock held")
	}
	sim.mu.Unlock()
	if code != http.StatusBadRequest {
		t.Errorf("Expected 400 from upload, got %d", code)
	}
}

// TestAttachmentMediaRedirect verifies that a HEAD request to the attachment content URL
// returns a 307 redirect whose Location header points to /file/{uuid}/binary.
func TestAttachmentMediaRedirect(t *testing.T) {
	sim, err := NewJiraSimulator(ConnectionTest)
	if err != nil {
		t.Fatalf("Failed to create simulator: %v", err)
	}
	baseURL, err := sim.Start(t)
	if err != nil {
		t.Fatalf("Failed to start simulator: %v", err)
	}

	// Create an issue to attach to.
	issueReq := map[string]interface{}{
		"fields": map[string]interface{}{
			"project":   map[string]interface{}{"key": "TEST"},
			"issuetype": map[string]interface{}{"id": "1"},
			"summary":   "Test attachment media redirect",
		},
	}
	issueBody, _ := json.Marshal(issueReq)
	resp, _ := http.Post(baseURL+"/rest/api/3/issue", "application/json", bytes.NewReader(issueBody))
	var issueResp map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&issueResp)
	resp.Body.Close()
	issueKey := issueResp["key"].(string)

	attachments := uploadTestAttachment(t, baseURL, issueKey, "test.txt", []byte("hello"))
	if len(attachments) == 0 {
		t.Fatal("Expected at least one attachment")
	}
	att := attachments[0]

	if att.MediaID == "" {
		t.Fatal("Expected attachment to have a MediaID")
	}

	// HEAD the content URL; do not follow the redirect.
	noRedirect := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	req, _ := http.NewRequest(http.MethodHead, att.Content, nil)
	headResp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatalf("HEAD request failed: %v", err)
	}
	defer headResp.Body.Close()

	if headResp.StatusCode != http.StatusTemporaryRedirect {
		t.Errorf("Expected 307, got %d", headResp.StatusCode)
	}

	location := headResp.Header.Get("Location")
	if location == "" {
		t.Fatal("Expected Location header in 307 response")
	}

	want := "/file/" + att.MediaID + "/binary"
	if !strings.HasSuffix(location, want) {
		t.Errorf("Expected Location to end with %q, got %q", want, location)
	}
}

// TestMediaBinaryDownload verifies that GET /file/{mediaUUID}/binary serves the attachment bytes.
func TestMediaBinaryDownload(t *testing.T) {
	sim, err := NewJiraSimulator(ConnectionTest)
	if err != nil {
		t.Fatalf("Failed to create simulator: %v", err)
	}
	baseURL, err := sim.Start(t)
	if err != nil {
		t.Fatalf("Failed to start simulator: %v", err)
	}

	// Create issue and upload attachment.
	issueReq := map[string]interface{}{
		"fields": map[string]interface{}{
			"project":   map[string]interface{}{"key": "TEST"},
			"issuetype": map[string]interface{}{"id": "1"},
			"summary":   "Test media binary download",
		},
	}
	issueBody, _ := json.Marshal(issueReq)
	resp, _ := http.Post(baseURL+"/rest/api/3/issue", "application/json", bytes.NewReader(issueBody))
	var issueResp map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&issueResp)
	resp.Body.Close()
	issueKey := issueResp["key"].(string)

	fileContent := []byte("binary file content for test")
	attachments := uploadTestAttachment(t, baseURL, issueKey, "data.bin", fileContent)
	if len(attachments) == 0 {
		t.Fatal("Expected at least one attachment")
	}
	att := attachments[0]

	// GET /file/{uuid}/binary
	getResp, err := http.Get(baseURL + "/file/" + att.MediaID + "/binary")
	if err != nil {
		t.Fatalf("GET /file/{uuid}/binary failed: %v", err)
	}
	defer getResp.Body.Close()

	if getResp.StatusCode != http.StatusOK {
		t.Errorf("Expected 200, got %d", getResp.StatusCode)
	}

	body, err := io.ReadAll(getResp.Body)
	if err != nil {
		t.Fatalf("Failed to read response body: %v", err)
	}

	if string(body) != string(fileContent) {
		t.Errorf("Expected body %q, got %q", string(fileContent), string(body))
	}
}
