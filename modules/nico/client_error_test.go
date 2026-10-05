// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"go.temporal.io/sdk/temporal"
)

// doJSON must carry the HTTP status out in a typed error. Without it,
// classifyNICoActivityError cannot tell a request the caller has to change from
// an outage worth retrying, and every read falls through to "retry".
func TestDoJSON_NonExpectedStatusPreservesStatusCode(t *testing.T) {
	// 401, 403, 404, and 409 get dedicated types from doJSON and are covered by
	// TestClassify_StatusSpecificErrorTypes instead.
	for name, status := range map[string]int{
		"bad request":  http.StatusBadRequest,
		"server error": http.StatusInternalServerError,
		"unavailable":  http.StatusServiceUnavailable,
	} {
		t.Run(name, func(t *testing.T) {
			c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "nope", status)
			})

			var out []*Rack
			err := c.doJSON(context.Background(), "GET", "nico/rack", nil, nil, &out, http.StatusOK)
			var responseErr *httpResponseError
			if !errors.As(err, &responseErr) {
				t.Fatalf("error type = %T, want *httpResponseError: %v", err, err)
			}
			if responseErr.statusCode != status {
				t.Errorf("statusCode = %d, want %d", responseErr.statusCode, status)
			}
		})
	}
}

// 404 keeps its own type, which the repair flows and idempotent deletes match on.
func TestDoJSON_NotFoundKeepsItsOwnType(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "missing", http.StatusNotFound)
	})

	var out []*Rack
	err := c.doJSON(context.Background(), "GET", "nico/rack", nil, nil, &out, http.StatusOK)
	if !errors.As(err, new(*notFoundError)) {
		t.Fatalf("error type = %T, want *notFoundError: %v", err, err)
	}
}

// The message is part of what operators read in workflow history, so typing the
// error must not reword it.
func TestDoJSON_ErrorMessageIsUnchanged(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, "bad filter")
	})

	var out []*Rack
	err := c.doJSON(context.Background(), "GET", "nico/rack", nil, nil, &out, http.StatusOK)
	if got, want := err.Error(), "GET nico/rack: status 400: bad filter"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
}

// doJSON returns a dedicated type for several statuses, which bypasses the
// httpResponseError branch of classifyNICoActivityError. Each of those types
// has to be matched explicitly or the status silently becomes retryable.
func TestClassify_StatusSpecificErrorTypes(t *testing.T) {
	for name, status := range map[string]int{
		"not found":    http.StatusNotFound,
		"unauthorized": http.StatusUnauthorized,
		"forbidden":    http.StatusForbidden,
		"conflict":     http.StatusConflict,
	} {
		t.Run(name, func(t *testing.T) {
			c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "nope", status)
			})

			err := classifyNICoActivityError(
				c.doJSON(context.Background(), "GET", "nico/rack", nil, nil, &[]*Rack{}, http.StatusOK))
			if err == nil {
				t.Fatal("expected error")
			}
			var appErr *temporal.ApplicationError
			if !errors.As(err, &appErr) || !appErr.NonRetryable() {
				t.Errorf("status %d must be non-retryable, got %v", status, err)
			}
		})
	}
}

// readActivityCalls covers each read family and any activity whose error
// classification wiring is new or otherwise easy to regress.
func readActivityCalls() map[string]func(*testing.T, *activities) error {
	return map[string]func(*testing.T, *activities) error{
		"list_racks": func(t *testing.T, a *activities) error {
			_, err := executeTestActivity(t, a.ListRacksActivity,
				ListRacksArgs{DataHall: "dh1", SiteID: "site-1"})
			return err
		},
		"list_rack_tasks": func(t *testing.T, a *activities) error {
			_, err := executeTestActivity(t, a.ListRackTasksActivity,
				ListRackTasksArgs{DataHall: "dh1", RackID: "rack-1", SiteID: "site-1"})
			return err
		},
		"list_trays": func(t *testing.T, a *activities) error {
			_, err := executeTestActivity(t, a.ListTraysActivity,
				ListTraysArgs{DataHall: "dh1", SiteID: "site-1"})
			return err
		},
		"validate_trays": func(t *testing.T, a *activities) error {
			_, err := executeTestActivity(t, a.ValidateTraysActivity,
				ValidateTraysArgs{DataHall: "dh1", SiteID: "site-1"})
			return err
		},
		"machine_health_reports": func(t *testing.T, a *activities) error {
			_, err := executeTestActivity(t, a.MachineHealthReportsActivity,
				MachineHealthReportsArgs{MachineID: "machine-1", DataHall: "dh1"})
			return err
		},
		"list_task_runs": func(t *testing.T, a *activities) error {
			_, err := executeTestActivity(t, a.ListTaskRunsActivity,
				ListTaskRunsArgs{DataHall: "dh1", SiteID: "site-1"})
			return err
		},
		"list_task_run_targets": func(t *testing.T, a *activities) error {
			_, err := executeTestActivity(t, a.ListTaskRunTargetsActivity,
				ListTaskRunTargetsArgs{DataHall: "dh1", RunID: "run-1", SiteID: "site-1"})
			return err
		},
	}
}

// A 4xx means the request itself is wrong, so retrying only re-issues the same
// bad request until the policy gives up.
func TestReadActivities_DefinitiveResponseIsNonRetryable(t *testing.T) {
	for name, call := range readActivityCalls() {
		t.Run(name, func(t *testing.T) {
			c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "bad filter", http.StatusBadRequest)
			})

			err := call(t, rackActivities(t, c))
			if err == nil {
				t.Fatal("expected error")
			}
			assertApplicationError(t, err, nicoAPIErrorType, true)
		})
	}
}

func TestReadActivities_OverloadResponseStaysRetryable(t *testing.T) {
	for name, call := range readActivityCalls() {
		t.Run(name, func(t *testing.T) {
			c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "try later", http.StatusServiceUnavailable)
			})

			err := call(t, rackActivities(t, c))
			if err == nil {
				t.Fatal("expected error")
			}
			var appErr interface{ NonRetryable() bool }
			if errors.As(err, &appErr) && appErr.NonRetryable() {
				t.Fatalf("an overload response must stay retryable: %v", err)
			}
		})
	}
}

// get_task is the worst case for this: wait_for_task polls it with unbounded
// attempts, so before the status was typed a 400 re-issued the same bad request
// every minute until the schedule-to-close timeout expired.
func TestGetTaskActivity_DefinitiveResponseIsNonRetryable(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "bad task id", http.StatusBadRequest)
	})
	acts := rackActivities(t, c)

	_, err := executeTestActivity(t, acts.GetTaskActivity, GetTaskArgs{DataHall: "dh1", TaskID: "task-1", SiteID: "site-1"})
	if err == nil {
		t.Fatal("expected error")
	}
	assertApplicationError(t, err, nicoAPIErrorType, true)
}

func TestWaitForTaskActivity_DefinitiveResponseIsNonRetryable(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "bad task id", http.StatusBadRequest)
	})
	acts := rackActivities(t, c)

	_, err := executeTestActivity(t, acts.WaitForTaskActivity, GetTaskArgs{DataHall: "dh1", TaskID: "task-1", SiteID: "site-1"})
	if err == nil {
		t.Fatal("expected error")
	}
	assertApplicationError(t, err, nicoAPIErrorType, true)
}
