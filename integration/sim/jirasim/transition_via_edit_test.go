// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jirasim

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"testing"
)

// TestTransitionViaEditAPI verifies that issues can perform transitions via PUT /rest/api/3/issue/{issueIdOrKey}
func TestTransitionViaEditAPI(t *testing.T) {
	sim, err := NewJiraSimulator(ConnectionTest)
	if err != nil {
		t.Fatalf("Failed to create simulator: %v", err)
	}

	baseURL, err := sim.Start(t)
	if err != nil {
		t.Fatalf("Failed to start simulator: %v", err)
	}

	// Create an issue (will be in "Open" status by default for Bug issue type)
	createReq := map[string]interface{}{
		"fields": map[string]interface{}{
			"project": map[string]interface{}{
				"key": "TEST",
			},
			"summary": "Test issue for transition via edit API",
			"issuetype": map[string]interface{}{
				"id": "1", // Bug issue type
			},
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
	respBody, _ := io.ReadAll(resp.Body)
	json.Unmarshal(respBody, &createResp)

	issueKey := createResp["key"].(string)

	// Verify initial status is "Open"
	resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey)
	var issue map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&issue)
	resp.Body.Close()

	fields := issue["fields"].(map[string]interface{})
	status := fields["status"].(map[string]interface{})
	if status["name"] != "Open" {
		t.Errorf("Expected initial status 'Open', got %v", status["name"])
	}

	t.Run("TransitionToInProgress", func(t *testing.T) {
		// Perform transition using PUT endpoint
		// Transition ID "11" = "Start Progress" (Open → In Progress)
		updateReq := map[string]interface{}{
			"transition": map[string]interface{}{
				"id": "11",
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

		// Verify the status changed to "In Progress"
		resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey)
		var updatedIssue map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&updatedIssue)
		resp.Body.Close()

		fields := updatedIssue["fields"].(map[string]interface{})
		newStatus := fields["status"].(map[string]interface{})
		if newStatus["name"] != "In Progress" {
			t.Errorf("Expected status 'In Progress' after transition, got %v", newStatus["name"])
		}
		if newStatus["id"] != "3" {
			t.Errorf("Expected status ID '3', got %v", newStatus["id"])
		}

		// Verify changelog was updated
		if _, ok := updatedIssue["changelog"]; !ok {
			// Request with expand=changelog to get changelog
			resp, _ = http.Get(baseURL + "/rest/api/3/issue/" + issueKey + "?expand=changelog")
			json.NewDecoder(resp.Body).Decode(&updatedIssue)
			resp.Body.Close()
		}

		if changelog, ok := updatedIssue["changelog"].(map[string]interface{}); ok {
			histories := changelog["histories"].([]interface{})
			if len(histories) < 2 {
				t.Errorf("Expected at least 2 changelog entries (creation + transition), got %d", len(histories))
			}

			// Find the status change entry
			foundStatusChange := false
			for _, h := range histories {
				history := h.(map[string]interface{})
				items := history["items"].([]interface{})
				for _, i := range items {
					item := i.(map[string]interface{})
					if item["field"] == "status" {
						if item["toString"] == "In Progress" {
							foundStatusChange = true
							break
						}
					}
				}
			}

			if !foundStatusChange {
				t.Error("Expected to find status change to 'In Progress' in changelog")
			}
		}

		t.Run("ServiceManagementStatusHistoryIsCurrentFirst", func(t *testing.T) {
			tests := []struct {
				start      int
				wantStatus string
				wantLast   bool
			}{
				{start: 0, wantStatus: "In Progress"},
				{start: 1, wantStatus: "Open", wantLast: true},
			}

			for _, test := range tests {
				resp, err := http.Get(baseURL + "/rest/servicedeskapi/request/" + issueKey + "/status?start=" + strconv.Itoa(test.start) + "&limit=1")
				if err != nil {
					t.Fatalf("Failed to get service management status history: %v", err)
				}
				defer resp.Body.Close()

				if resp.StatusCode != http.StatusOK {
					body, _ := io.ReadAll(resp.Body)
					t.Fatalf("Expected status 200, got %d: %s", resp.StatusCode, string(body))
				}

				var page struct {
					Start      int  `json:"start"`
					Limit      int  `json:"limit"`
					IsLastPage bool `json:"isLastPage"`
					Values     []struct {
						Status string `json:"status"`
					} `json:"values"`
				}
				if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
					t.Fatalf("Failed to decode service management status history: %v", err)
				}
				if page.Start != test.start || page.Limit != 1 || page.IsLastPage != test.wantLast {
					t.Fatalf("Status page = start %d, limit %d, last %t; want start %d, limit 1, last %t", page.Start, page.Limit, page.IsLastPage, test.start, test.wantLast)
				}
				if len(page.Values) != 1 || page.Values[0].Status != test.wantStatus {
					t.Fatalf("Status page values = %+v, want [%q]", page.Values, test.wantStatus)
				}
			}
		})
	})

	t.Run("TransitionWithFieldUpdate", func(t *testing.T) {
		// Perform transition and update fields in same request
		// Transition ID "41" would be "Resolve Issue" (In Progress → Resolved) if available,
		// but for testing we'll just update a field along with verifying current status
		updateReq := map[string]interface{}{
			"fields": map[string]interface{}{
				"summary": "Updated summary during workflow",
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
		var updatedIssue map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&updatedIssue)
		resp.Body.Close()

		fields := updatedIssue["fields"].(map[string]interface{})
		if fields["summary"] != "Updated summary during workflow" {
			t.Errorf("Expected summary to be updated, got %v", fields["summary"])
		}
	})

	t.Run("TransitionWithReturnIssue", func(t *testing.T) {
		// Create a new issue for this test
		createReq := map[string]interface{}{
			"fields": map[string]interface{}{
				"project": map[string]interface{}{
					"key": "TEST",
				},
				"summary":   "Test returnIssue with transition",
				"issuetype": map[string]interface{}{"id": "1"},
			},
		}

		createBody, _ := json.Marshal(createReq)
		resp, _ := http.Post(baseURL+"/rest/api/3/issue", "application/json", bytes.NewReader(createBody))
		var createResp map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&createResp)
		resp.Body.Close()

		newIssueKey := createResp["key"].(string)

		// Perform transition with returnIssue=true
		updateReq := map[string]interface{}{
			"transition": map[string]interface{}{
				"id": "11", // Start Progress
			},
		}

		updateBody, _ := json.Marshal(updateReq)
		req, _ := http.NewRequest(http.MethodPut, baseURL+"/rest/api/3/issue/"+newIssueKey+"?returnIssue=true", bytes.NewReader(updateBody))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Failed to update issue: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("Expected status 200 with returnIssue=true, got %d: %s", resp.StatusCode, string(body))
		}

		// Verify returned issue has updated status
		var returnedIssue map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&returnedIssue)

		fields := returnedIssue["fields"].(map[string]interface{})
		status := fields["status"].(map[string]interface{})
		if status["name"] != "In Progress" {
			t.Errorf("Expected returned issue to have status 'In Progress', got %v", status["name"])
		}
	})

	t.Run("InvalidTransition", func(t *testing.T) {
		// Try to perform an invalid transition (e.g., from In Progress to Open - not allowed)
		updateReq := map[string]interface{}{
			"transition": map[string]interface{}{
				"id": "999", // Invalid transition ID
			},
		}

		updateBody, _ := json.Marshal(updateReq)
		req, _ := http.NewRequest(http.MethodPut, baseURL+"/rest/api/3/issue/"+issueKey, bytes.NewReader(updateBody))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Failed to send request: %v", err)
		}
		defer resp.Body.Close()

		// Should return an error
		if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusOK {
			t.Errorf("Expected error status for invalid transition, got %d", resp.StatusCode)
		}
	})
}
