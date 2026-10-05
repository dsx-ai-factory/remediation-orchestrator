// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package htmlutil

import (
	"context"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// MockTabContentProvider implements the TabContentProvider interface for testing
type MockTabContentProvider struct {
	Content   map[string]template.HTML
	Error     error
	CallCount int
}

func (m *MockTabContentProvider) GetContent(ctx context.Context, tabID string) (template.HTML, error) {
	// Track number of calls
	m.CallCount++

	if m.Error != nil {
		return "", m.Error
	}

	content, ok := m.Content[tabID]
	if !ok {
		return "", fmt.Errorf("unknown tab ID: %s", tabID)
	}

	return content, nil
}

// createTestTabs returns a set of test tabs and their content
func createTestTabs() ([]Tab, map[string]template.HTML) {
	tabs := []Tab{
		{ID: "tab1", Label: "First Tab"},
		{ID: "tab2", Label: "Second Tab"},
		{ID: "tab3", Label: "Third Tab"},
	}

	content := map[string]template.HTML{
		"tab1": template.HTML("<h2>Tab 1 Content</h2><p>This is the content of tab 1</p>"),
		"tab2": template.HTML("<h2>Tab 2 Content</h2><p>This is the content of tab 2</p>"),
		"tab3": template.HTML("<h2>Tab 3 Content</h2><p>This is the content of tab 3</p>"),
	}

	return tabs, content
}

func TestTabsInitialization(t *testing.T) {
	tabs, content := createTestTabs()
	provider := &MockTabContentProvider{Content: content}

	tests := []struct {
		name    string
		opts    TabsOptions
		wantErr bool
	}{
		{
			name: "valid initialization",
			opts: TabsOptions{
				ID:         "test-tabs",
				BasePath:   "/api/tabs",
				Tabs:       tabs,
				DefaultTab: "tab1",
			},
			wantErr: false,
		},
		{
			name: "custom template",
			opts: TabsOptions{
				ID:         "template-tabs",
				BasePath:   "/api/tabs",
				Tabs:       tabs,
				DefaultTab: "tab1",
				Templates:  template.Must(template.New("tabs").Parse(tabsTemplateContent)),
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tabs, err := NewTabs(tt.opts, provider)
			if (err != nil) != tt.wantErr {
				t.Errorf("NewTabs() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !tt.wantErr && tabs == nil {
				t.Error("NewTabs() returned nil but no error")
			}
		})
	}
}

func TestTabsContentRendering(t *testing.T) {
	tabs, content := createTestTabs()
	provider := &MockTabContentProvider{Content: content}

	opts := TabsOptions{
		ID:         "test-tabs",
		BasePath:   "/api/tabs",
		Tabs:       tabs,
		DefaultTab: "tab1",
	}

	tabsComponent, err := NewTabs(opts, provider)
	if err != nil {
		t.Fatalf("Failed to create tabs: %v", err)
	}

	tests := []struct {
		name           string
		tabID          string
		wantContent    bool
		wantCallCount  int
		wantStatusCode int
	}{
		{
			name:           "default tab",
			tabID:          "tab1",
			wantContent:    true,
			wantCallCount:  1,
			wantStatusCode: http.StatusOK,
		},
		{
			name:           "switch to second tab",
			tabID:          "tab2",
			wantContent:    true,
			wantCallCount:  1,
			wantStatusCode: http.StatusOK,
		},
		{
			name:           "invalid tab",
			tabID:          "nonexistent",
			wantContent:    false,
			wantCallCount:  1,
			wantStatusCode: http.StatusInternalServerError,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Reset call count
			provider.CallCount = 0

			// Create request with HTMX headers
			req := httptest.NewRequest("GET", fmt.Sprintf("/api/tabs?tab=%s", tt.tabID), nil)
			req.Header.Set("HX-Request", "true")

			w := httptest.NewRecorder()
			tabsComponent.ServeHTTP(w, req)

			resp := w.Result()
			if resp.StatusCode != tt.wantStatusCode {
				t.Errorf("Expected status %d, got %d", tt.wantStatusCode, resp.StatusCode)
			}

			if provider.CallCount != tt.wantCallCount {
				t.Errorf("Expected provider to be called %d times, got %d", tt.wantCallCount, provider.CallCount)
			}

			body, _ := io.ReadAll(resp.Body)
			bodyStr := string(body)

			// For valid tabs, check if their specific content is present
			// For invalid tabs, check that their content is not present
			if tt.wantContent {
				if !strings.Contains(bodyStr, string(content[tt.tabID])) {
					t.Errorf("Expected content for tab %s not found in response", tt.tabID)
				}
			} else {
				// For invalid tabs, verify we get the error message and not any tab content
				if strings.Contains(bodyStr, "Tab 1 Content") ||
					strings.Contains(bodyStr, "Tab 2 Content") ||
					strings.Contains(bodyStr, "Tab 3 Content") {
					t.Error("Found tab content in error response")
				}
				if !strings.Contains(bodyStr, "unknown tab ID") {
					t.Error("Expected error message not found in response")
				}
			}
		})
	}
}

func TestTabsFullPageRendering(t *testing.T) {
	tabs, content := createTestTabs()
	provider := &MockTabContentProvider{Content: content}

	opts := TabsOptions{
		ID:         "test-tabs",
		BasePath:   "/api/tabs",
		Tabs:       tabs,
		DefaultTab: "tab1",
	}

	tabsComponent, err := NewTabs(opts, provider)
	if err != nil {
		t.Fatalf("Failed to create tabs: %v", err)
	}

	// Create a full page renderer
	fullPageRenderer := func(tabsHTML template.HTML, r *http.Request) ([]byte, error) {
		return []byte(fmt.Sprintf(`
			<!DOCTYPE html>
			<html>
			<head><title>Test Page</title></head>
			<body>%s</body>
			</html>
		`, tabsHTML)), nil
	}

	// Test full page rendering
	req := httptest.NewRequest("GET", "/api/tabs", nil)
	w := httptest.NewRecorder()

	handler := tabsComponent.CreateHandler(fullPageRenderer)
	handler.ServeHTTP(w, req)

	resp := w.Result()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("Expected status 200, got %d", resp.StatusCode)
	}

	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "<!DOCTYPE html>") {
		t.Error("Full page renderer output not found in response")
	}

	// Verify all tabs are present
	for _, tab := range tabs {
		if !strings.Contains(string(body), tab.Label) {
			t.Errorf("Tab %s not found in rendered output", tab.Label)
		}
	}
}

func TestTabsErrorHandling(t *testing.T) {
	tabs, _ := createTestTabs()
	provider := &MockTabContentProvider{
		Error: fmt.Errorf("test error"),
	}

	opts := TabsOptions{
		ID:         "test-tabs",
		BasePath:   "/api/tabs",
		Tabs:       tabs,
		DefaultTab: "tab1",
	}

	tabsComponent, err := NewTabs(opts, provider)
	if err != nil {
		t.Fatalf("Failed to create tabs: %v", err)
	}

	// Test error handling in HTMX request
	req := httptest.NewRequest("GET", "/api/tabs?tab=tab1", nil)
	req.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()

	tabsComponent.ServeHTTP(w, req)

	resp := w.Result()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("Expected status 500, got %d", resp.StatusCode)
	}

	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "test error") {
		t.Error("Error message not found in response")
	}
}

func TestTabsRender(t *testing.T) {
	tabs, content := createTestTabs()
	provider := &MockTabContentProvider{Content: content}

	opts := TabsOptions{
		ID:         "test-tabs",
		BasePath:   "/api/tabs",
		Tabs:       tabs,
		DefaultTab: "tab1",
	}

	tabsComponent, err := NewTabs(opts, provider)
	if err != nil {
		t.Fatalf("Failed to create tabs: %v", err)
	}

	tests := []struct {
		name      string
		activeTab string
		wantErr   bool
	}{
		{
			name:      "render default tab",
			activeTab: "tab1",
			wantErr:   false,
		},
		{
			name:      "render with empty tab ID",
			activeTab: "",
			wantErr:   false,
		},
		{
			name:      "render invalid tab",
			activeTab: "nonexistent",
			wantErr:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			html, err := tabsComponent.Render(context.Background(), tt.activeTab)
			if (err != nil) != tt.wantErr {
				t.Errorf("Render() error = %v, wantErr %v", err, tt.wantErr)
				return
			}

			if !tt.wantErr {
				if len(html) == 0 {
					t.Error("Render() returned empty HTML")
				}

				// Check if all tabs are present in the output
				for _, tab := range tabs {
					if !strings.Contains(string(html), tab.Label) {
						t.Errorf("Tab %s not found in rendered output", tab.Label)
					}
				}
			}
		})
	}
}
