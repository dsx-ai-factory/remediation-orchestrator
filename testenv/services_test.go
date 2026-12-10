// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package testenv

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func TestServicesPreserveExecutionAcrossApplications(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cfg, configErr := dbtest.PostgresConfig(true)
	if configErr != nil {
		t.Fatal(configErr)
	}
	s, servicesErr := NewServices(ctx, slogt.New(t), ServicesConfig{TestName: t.Name(), PostgreSQL: cfg})
	if servicesErr != nil {
		t.Fatal(servicesErr)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	var calls atomic.Int32
	start := func(identity string) *Environment {
		env, startErr := New(ctx, slogt.New(t), Config{
			TestName: t.Name(), Services: s, WorkerIdentity: identity,
			SetupEnvBeforeWorkerStartHook: func(e *Environment) error {
				e.TemporalWorker.RegisterActivity("count", func(context.Context) (int, error) { return int(calls.Add(1)), nil })
				e.TemporalWorker.RegisterWorkflow("durable", func(ctx workflow.Context) (int, error) {
					ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: 10 * time.Second})
					var n int
					if err := workflow.ExecuteActivity(ctx, "count").Get(ctx, &n); err != nil {
						return 0, err
					}
					var release string
					workflow.GetSignalChannel(ctx, "release").Receive(ctx, &release)
					return n, nil
				})
				return nil
			},
		})
		if startErr != nil {
			t.Fatal(startErr)
		}
		t.Cleanup(func() {
			if err := env.Close(); err != nil {
				t.Error(err)
			}
		})
		return env
	}
	first := start("first-application")
	if err := s.Close(); err == nil || !strings.Contains(err.Error(), "applications") {
		t.Fatalf("close borrowed services = %v", err)
	}
	if _, err := first.Pool.Exec(ctx, "CREATE TABLE restart_sentinel (value text); INSERT INTO restart_sentinel VALUES ('retained')"); err != nil {
		t.Fatal(err)
	}
	tc := s.TemporalService.GetClient()
	run, runErr := tc.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: "persistent-execution", TaskQueue: first.TemporalWorker.TaskQueue()}, "durable")
	if runErr != nil {
		t.Fatal(runErr)
	}
	history := tc.GetWorkflowHistory(ctx, run.GetID(), run.GetRunID(), true, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	for {
		event, err := history.Next()
		if err != nil {
			t.Fatal(err)
		}
		if event.GetActivityTaskCompletedEventAttributes() != nil {
			break
		}
	}
	oldURL, oldPool := first.ServerURL, first.Pool
	failedCleanup := errors.New("transient application cleanup")
	firstAttempt := true
	first.cleanups = append(first.cleanups, func() error {
		if firstAttempt {
			firstAttempt = false
			return failedCleanup
		}
		return nil
	})
	if err := first.Close(); !errors.Is(err, failedCleanup) {
		t.Fatalf("first close = %v", err)
	}
	if err := s.Close(); err == nil {
		t.Fatal("failed application cleanup released its services borrow")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := oldPool.Ping(ctx); err == nil {
		t.Fatal("old application pool is still open")
	}
	response, httpErr := (&http.Client{Timeout: time.Second}).Get(oldURL + "/api/v1/scripts")
	if httpErr == nil {
		response.Body.Close()
		t.Fatal("old application HTTP server is still open")
	}
	if err := tc.SignalWorkflow(ctx, run.GetID(), run.GetRunID(), "release", "continue"); err != nil {
		t.Fatal(err)
	}
	second := start("second-application")
	if first.Runtime == second.Runtime || first.TemporalWorker == second.TemporalWorker {
		t.Fatal("application objects were reused")
	}
	if first.TemporalService.GetNamespace() != second.TemporalService.GetNamespace() {
		t.Fatal("namespace changed")
	}
	var sentinel string
	if err := second.Pool.QueryRow(ctx, "SELECT value FROM restart_sentinel").Scan(&sentinel); err != nil || sentinel != "retained" {
		t.Fatalf("retained database: %q, %v", sentinel, err)
	}
	var result int
	if err := run.Get(ctx, &result); err != nil || result != 1 || calls.Load() != 1 {
		t.Fatalf("resumed run result=%d, calls=%d, error=%v", result, calls.Load(), err)
	}
	description, descriptionErr := tc.DescribeWorkflowExecution(ctx, run.GetID(), run.GetRunID())
	if descriptionErr != nil {
		t.Fatal(descriptionErr)
	}
	if description.WorkflowExecutionInfo.Execution.RunId != run.GetRunID() || description.WorkflowExecutionInfo.Status != enums.WORKFLOW_EXECUTION_STATUS_COMPLETED {
		t.Fatal("execution was replaced or did not complete")
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.acquire(); err == nil {
		t.Fatal("closed services accepted an application")
	}
}

func TestServicesRejectInvalidConfiguration(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := NewServices(ctx, slogt.New(t), ServicesConfig{TestName: t.Name()}); err == nil {
		t.Fatal("cancelled initialization succeeded")
	}
	if _, err := NewServices(t.Context(), slogt.New(t), ServicesConfig{}); err == nil {
		t.Fatal("unnamed services succeeded")
	}
	for _, cfg := range []Config{{MockDB: true}, {FastScheduling: true}, {UseDynamicModuleLoading: true}} {
		cfg.Services = &Services{}
		if _, err := New(t.Context(), slogt.New(t), cfg); err == nil || !strings.Contains(err.Error(), "persistent services require static modules and cannot combine mock database or application-owned Temporal settings") {
			t.Fatalf("configuration conflict error = %v", err)
		}
	}
}

func TestServicesRetryFailedInitializationCleanup(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	pg, err := dbtest.PostgresConfig(true)
	if err != nil {
		t.Fatal(err)
	}
	services, err := NewServices(ctx, slogt.New(t), ServicesConfig{TestName: t.Name(), PostgreSQL: pg})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := services.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	startupErr := errors.New("injected startup failure")
	cleanupErr := errors.New("transient simulator cleanup failure")
	attempts := 0
	var failed *Environment
	env, err := New(ctx, slogt.New(t), Config{
		TestName: t.Name(), Services: services,
		SetupEnvBeforeWorkerStartHook: func(e *Environment) error {
			failed = e
			e.cleanups = append(e.cleanups, func() error {
				attempts++
				if attempts < 3 {
					return cleanupErr
				}
				return nil
			})
			return startupErr
		},
	})
	if env != nil || !errors.Is(err, startupErr) || !errors.Is(err, cleanupErr) {
		t.Fatalf("New returned env=%v error=%v", env, err)
	}
	if attempts != 1 || services.applications != 1 {
		t.Fatalf("initial cleanup attempts=%d leases=%d", attempts, services.applications)
	}
	if err := services.Close(); !errors.Is(err, cleanupErr) {
		t.Fatalf("retry cleanup = %v", err)
	}
	if attempts != 2 || services.applications != 1 || services.closing {
		t.Fatalf("failed retry: attempts=%d leases=%d closing=%v", attempts, services.applications, services.closing)
	}
	if _, err := services.TemporalService.GetClient().CheckHealth(ctx, nil); err != nil {
		t.Fatalf("dependencies closed before application cleanup: %v", err)
	}
	if err := services.Close(); err != nil {
		t.Fatal(err)
	}
	if attempts != 3 || services.applications != 0 || !failed.closed || !services.closing {
		t.Fatalf("successful retry: attempts=%d leases=%d application closed=%v services closing=%v", attempts, services.applications, failed.closed, services.closing)
	}
	if err := services.Close(); err != nil || attempts != 3 {
		t.Fatalf("repeated close: attempts=%d error=%v", attempts, err)
	}
}
