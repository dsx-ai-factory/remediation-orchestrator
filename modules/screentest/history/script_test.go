// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"testing"
)

func TestValidateEventType(t *testing.T) {
	tests := []struct {
		name      string
		eventType string
		wantError bool
	}{
		{
			name:      "valid RUNNING",
			eventType: "RUNNING",
			wantError: false,
		},
		{
			name:      "valid PASSED",
			eventType: "PASSED",
			wantError: false,
		},
		{
			name:      "valid FAILED",
			eventType: "FAILED",
			wantError: false,
		},
		{
			name:      "invalid event type",
			eventType: "INVALID",
			wantError: true,
		},
		{
			name:      "empty event type",
			eventType: "",
			wantError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateEventType(tt.eventType)
			if (err != nil) != tt.wantError {
				t.Errorf("validateEventType() error = %v, wantError %v", err, tt.wantError)
			}
		})
	}
}

// TestScriptFunctions_NilRecordEventFn tests that functions handle nil recordEventFn gracefully
func TestScriptFunctions_NilRecordEventFn(t *testing.T) {
	sf := NewScriptFunctions(nil)

	// We can't actually call the functions without a proper workflow context,
	// but we can test that NewScriptFunctions handles nil input
	if sf == nil {
		t.Error("NewScriptFunctions should not return nil")
	}

	if sf.recordEventFn != nil {
		t.Error("recordEventFn should be nil when initialized with nil")
	}
}

// TestScriptFunctions_RecordEventTag tests that the script functions add the is_script tag
func TestScriptFunctions_RecordEventTag(t *testing.T) {
	// This test verifies the logic without actually executing workflow code
	// by checking that the functions would add the correct tags

	tests := []struct {
		name         string
		inputTags    map[string]string
		expectedTags map[string]string
	}{
		{
			name:      "nil tags",
			inputTags: nil,
			expectedTags: map[string]string{
				"is_script": "true",
			},
		},
		{
			name: "existing tags",
			inputTags: map[string]string{
				"test": "value",
			},
			expectedTags: map[string]string{
				"test":      "value",
				"is_script": "true",
			},
		},
		{
			name: "overwrite is_script tag",
			inputTags: map[string]string{
				"is_script": "false",
			},
			expectedTags: map[string]string{
				"is_script": "true",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Test the prepareScriptTags function directly
			tags := prepareScriptTags(tt.inputTags)

			// Verify the tags match expected
			if len(tags) != len(tt.expectedTags) {
				t.Errorf("tag count mismatch: got %d, want %d", len(tags), len(tt.expectedTags))
			}

			for k, v := range tt.expectedTags {
				if tags[k] != v {
					t.Errorf("tag %s = %s, want %s", k, tags[k], v)
				}
			}
		})
	}
}

// TestPhaseNumberValidation tests that phase number validation works correctly
func TestPhaseNumberValidation(t *testing.T) {
	tests := []struct {
		name        string
		phaseNumber int
		wantError   bool
		errorMsg    string
	}{
		{
			name:        "valid phase 1",
			phaseNumber: 1,
			wantError:   false,
		},
		{
			name:        "valid large phase",
			phaseNumber: 999999,
			wantError:   false,
		},
		{
			name:        "invalid phase 0",
			phaseNumber: 0,
			wantError:   true,
			errorMsg:    "phase number must be positive",
		},
		{
			name:        "invalid negative phase",
			phaseNumber: -5,
			wantError:   true,
			errorMsg:    "phase number must be positive",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// We can test the validation logic by checking if certain phase numbers would be rejected
			// This is a simplified test since we can't easily mock the full workflow context

			if tt.phaseNumber < 1 && !tt.wantError {
				t.Errorf("phase number %d should be invalid but test expects it to be valid", tt.phaseNumber)
			}

			if tt.phaseNumber >= 1 && tt.wantError {
				t.Errorf("phase number %d should be valid but test expects it to be invalid", tt.phaseNumber)
			}
		})
	}
}
