// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package claim

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

func claimAttemptCount(t *testing.T, pool *pgxpool.Pool, poolName string) int {
	t.Helper()
	rows, err := pool.Query(t.Context(),
		"SELECT attempts FROM durable_claims WHERE pool_name = @pool",
		pgx.NamedArgs{"pool": poolName})
	if err != nil {
		t.Fatalf("query DPU host attempt count: %v", err)
	}
	count, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[int])
	if err != nil {
		t.Fatalf("read DPU host attempt count: %v", err)
	}
	return count
}

func TestDurableClaimDurabilityAndLimits(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := &claimStore{pool: pool}
	ctx := t.Context()
	args := durableClaimArgs{
		Identity: "hall-a/site-a", Pool: "nico-host/host-a", IncidentKey: "incident-a",
	}
	policy := claimPolicy{MaxAttempts: 2, AttemptWindow: time.Hour, Cooldown: 10 * time.Minute}

	type attempt struct {
		owner    claimOwner
		decision claimDecision
		err      error
	}
	attempts := make(chan attempt, 16)
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			owner := claimOwner{WorkflowID: fmt.Sprintf("workflow-%d", i), RunID: fmt.Sprintf("run-%d", i)}
			decision, err := tryAcquireDurable(store, ctx, args, owner, policy)
			attempts <- attempt{owner: owner, decision: decision, err: err}
		}(i)
	}
	wg.Wait()
	close(attempts)

	var winner claimOwner
	var acquired, busy int
	for result := range attempts {
		if result.err != nil {
			t.Fatalf("concurrent claim: %v", result.err)
		}
		switch result.decision {
		case claimAcquired:
			winner = result.owner
			acquired++
		case claimBusy:
			busy++
		default:
			t.Fatalf("concurrent claim decision = %q", result.decision)
		}
	}
	if acquired != 1 || busy != 15 {
		t.Fatalf("concurrent claims: acquired=%d busy=%d, want 1 and 15", acquired, busy)
	}

	// An activity retry with the same Temporal owner must not consume another attempt.
	restartedStore := &claimStore{pool: pool}
	if got, err := tryAcquireDurable(restartedStore, ctx, args, winner, policy); err != nil || got != claimAcquired {
		t.Fatalf("same-run retry after module restart = %q, %v", got, err)
	}
	if count := claimAttemptCount(t, pool, args.Pool); count != 1 {
		t.Fatalf("attempt count after retry = %d; want 1", count)
	}
	if got, err := tryAcquireDurable(restartedStore, ctx, args, claimOwner{WorkflowID: "other", RunID: "other-run"}, policy); err != nil || got != claimBusy {
		t.Fatalf("other run after restart = %q, %v; want busy", got, err)
	}
	if _, err := tryAcquireDurable(restartedStore, ctx, durableClaimArgs{
		Identity: "hall-a/different-site", Pool: args.Pool, IncidentKey: args.IncidentKey,
	}, winner, policy); err == nil || !strings.Contains(err.Error(), "differs") {
		t.Fatalf("site mismatch error = %v, want identity rejection", err)
	}
	if _, err := tryAcquireDurable(restartedStore, ctx, durableClaimArgs{
		Identity: args.Identity, Pool: args.Pool, IncidentKey: "different-incident",
	}, winner, policy); err == nil || !strings.Contains(err.Error(), "different incident") {
		t.Fatalf("same owner, different incident error = %v", err)
	}

	wrongOwner := claimOwner{WorkflowID: "other", RunID: "other-run"}
	if err := restartedStore.complete(ctx, args, wrongOwner, time.Now().Add(-time.Minute), time.Now().Add(time.Minute)); err == nil {
		t.Fatal("non-owner completed the claim")
	}
	if err := restartedStore.complete(ctx, args, winner, time.Now().Add(-time.Minute), time.Now().Add(time.Minute)); err != nil {
		t.Fatalf("owner completion: %v", err)
	}
	if err := restartedStore.complete(ctx, args, winner, time.Now().Add(-time.Minute), time.Now().Add(time.Minute)); err != nil {
		t.Fatalf("idempotent owner completion: %v", err)
	}
	wrongIncident := args
	wrongIncident.IncidentKey = "different-incident"
	if err := restartedStore.complete(ctx, wrongIncident, winner, time.Now().Add(-time.Minute), time.Now().Add(time.Minute)); err == nil {
		t.Fatal("different incident reused an earlier completion")
	}
	second := claimOwner{WorkflowID: "second", RunID: "second-run"}
	if got, err := tryAcquireDurable(restartedStore, ctx, args, second, policy); err != nil || got != claimCoolingDown {
		t.Fatalf("claim during cooldown = %q, %v; want cooldown", got, err)
	}

	// Move the database clock boundary without sleeping in the test.
	if _, err := pool.Exec(ctx,
		"UPDATE durable_claims SET cooldown_until = clock_timestamp() - interval '1 second' WHERE pool_name = @pool",
		pgx.NamedArgs{"pool": args.Pool},
	); err != nil {
		t.Fatalf("expire cooldown: %v", err)
	}
	if got, err := tryAcquireDurable(restartedStore, ctx, args, second, policy); err != nil || got != claimAcquired {
		t.Fatalf("second attempt = %q, %v; want acquired", got, err)
	}
	if err := restartedStore.complete(ctx, args, second, time.Now().Add(-time.Minute), time.Now().Add(time.Minute)); err != nil {
		t.Fatalf("complete second attempt: %v", err)
	}
	if _, err := pool.Exec(ctx,
		"UPDATE durable_claims SET cooldown_until = clock_timestamp() - interval '1 second' WHERE pool_name = @pool",
		pgx.NamedArgs{"pool": args.Pool},
	); err != nil {
		t.Fatalf("expire second cooldown: %v", err)
	}
	third := claimOwner{WorkflowID: "third", RunID: "third-run"}
	if got, err := tryAcquireDurable(restartedStore, ctx, args, third, policy); err != nil || got != claimAttemptsExhausted {
		t.Fatalf("third attempt in window = %q, %v; want attempts exhausted", got, err)
	}
	if got, err := restartedStore.tryAcquire(ctx, upToArgs{Limit: 1, Pool: args.Pool}, third); err != nil || got != claimBusy {
		t.Fatalf("counter acquisition bypassed exhausted durable budget: %q, %v", got, err)
	}
	if _, err := pool.Exec(ctx,
		"UPDATE durable_claims SET attempt_window_started_at = clock_timestamp() - interval '2 hours' WHERE pool_name = @pool",
		pgx.NamedArgs{"pool": args.Pool},
	); err != nil {
		t.Fatalf("expire attempt window: %v", err)
	}
	if got, err := tryAcquireDurable(restartedStore, ctx, args, third, policy); err != nil || got != claimAcquired {
		t.Fatalf("new attempt window = %q, %v; want acquired", got, err)
	}
	if count := claimAttemptCount(t, pool, args.Pool); count != 1 {
		t.Fatalf("new-window attempt count = %d; want 1", count)
	}
}

func TestDurableClaimDisabledByDefault(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	m, err := New(&ModuleConfig{}, worker.NewMockWorker(), pool, slogt.New(t))
	if err != nil {
		t.Fatalf("new claim module: %v", err)
	}
	_, err = m.upToActivity(context.Background(), upToArgs{
		Pool: "nico-host/host-a", Limit: 1, Durable: &durableClaimArgs{
			Identity: "hall-a/site-a", IncidentKey: "incident-a",
			Policy: claimPolicy{MaxAttempts: 2, AttemptWindow: time.Hour, Cooldown: time.Minute},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("disabled claim error = %v", err)
	}
	rows, err := pool.Query(t.Context(), "SELECT count(*) FROM durable_claims")
	if err != nil {
		t.Fatalf("query disabled claim rows: %v", err)
	}
	count, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[int])
	if err != nil || count != 0 {
		t.Fatalf("disabled claim rows = %d, %v; want none", count, err)
	}

	if _, err := New(&ModuleConfig{EnableDurableClaims: true}, worker.NewMockWorker(), nil, slogt.New(t)); err == nil {
		t.Fatal("enabled claim module accepted missing database")
	}
}

func tryAcquireDurable(store *claimStore, ctx context.Context, args durableClaimArgs, owner claimOwner, policy claimPolicy) (claimDecision, error) {
	args.Policy = policy
	return store.tryAcquire(ctx, upToArgs{Limit: 1, Pool: args.Pool, Durable: &args}, owner)
}

func TestDurableClaimsShareCounterPoolAndSurviveRelease(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := &claimStore{pool: pool}
	owner := claimOwner{WorkflowID: "workflow", RunID: "run"}
	other := claimOwner{WorkflowID: "other", RunID: "other-run"}
	args := durableClaimArgs{Pool: "repair/host-a", Identity: "site-a/host-a", IncidentKey: "incident-a"}
	policy := claimPolicy{MaxAttempts: 2, AttemptWindow: time.Hour, Cooldown: time.Minute}
	counter := upToArgs{Limit: 1, Pool: args.Pool}
	if got, err := store.tryAcquire(t.Context(), counter, other); err != nil || got != claimAcquired {
		t.Fatalf("counter acquisition: %s, %v", got, err)
	}
	if got, err := tryAcquireDurable(store, t.Context(), args, owner, policy); err != nil || got != claimBusy {
		t.Fatalf("durable acquisition over counter: %s, %v", got, err)
	}
	m, moduleErr := New(&ModuleConfig{EnableDurableClaims: true}, worker.NewMockWorker(), pool, slogt.New(t))
	if moduleErr != nil {
		t.Fatal(moduleErr)
	}
	if _, err := m.releaseActivity(t.Context(), releaseArgs(other)); err != nil {
		t.Fatal(err)
	}
	if got, err := tryAcquireDurable(store, t.Context(), args, owner, policy); err != nil || got != claimAcquired {
		t.Fatalf("durable after release: %s, %v", got, err)
	}
	// Workflow cleanup and scheduled cleanup must never release retained claims.
	if _, err := m.releaseActivity(t.Context(), releaseArgs(owner)); err != nil {
		t.Fatal(err)
	}
	listed, err := m.listClaimsActivity(t.Context(), listClaimsArgs{})
	if err != nil || len(listed.Claims) != 0 {
		t.Fatalf("retained claim entered automatic cleanup: %+v, %v", listed, err)
	}
	counter.Limit = 100
	if got, err := store.tryAcquire(t.Context(), counter, other); err != nil || got != claimBusy {
		t.Fatalf("counter acquisition over retained claim: %s, %v", got, err)
	}
	changed := policy
	changed.MaxAttempts++
	if _, err := tryAcquireDurable(store, t.Context(), args, owner, changed); err == nil || !strings.Contains(err.Error(), "policy differs") {
		t.Fatalf("changed policy: %v", err)
	}
	if err := store.complete(t.Context(), args, owner, time.Now().Add(-time.Minute), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got, err := store.tryAcquire(t.Context(), counter, other); err != nil || got != claimBusy {
		t.Fatalf("counter acquisition during cooldown: %s, %v", got, err)
	}
}

func TestParseClaimPolicy(t *testing.T) {
	for _, tt := range []struct {
		name, window, cooldown string
		attempts               int
		invalid                bool
	}{
		{"valid", "1h", "10m", 2, false},
		{"missing attempts", "1h", "10m", 0, true},
		{"bad window", "invalid", "10m", 2, true},
		{"bad cooldown", "1h", "invalid", 2, true},
		{"submicrosecond window", "1ns", "10m", 2, true},
		{"zero cooldown", "1h", "0s", 2, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseClaimPolicy(tt.attempts, tt.window, tt.cooldown)
			if (err != nil) != tt.invalid {
				t.Fatalf("policy error: %v", err)
			}
		})
	}
}

func TestUpToBindingCarriesCallerPolicy(t *testing.T) {
	for _, tt := range []struct {
		name, call string
		durable    bool
	}{
		{"counter", `claim.up_to(1, pool="repair/host-a")`, false},
		{"durable", `claim.up_to(1, pool="repair/host-a", retain_on_failure=True, identity="site-a/host-a", incident_key="incident-a", max_attempts=2, attempt_window="1h", cooldown="10m")`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, err := New(&ModuleConfig{}, worker.NewMockWorker(), nil, slogt.New(t))
			if err != nil {
				t.Fatal(err)
			}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			var received upToArgs
			env.RegisterActivityWithOptions(func(ctx context.Context, args upToArgs) (*upToResult, error) {
				received = args
				return &upToResult{Success: true}, nil
			}, activity.RegisterOptions{Name: "claim/up_to"})
			env.RegisterActivityWithOptions(func(ctx context.Context, args releaseArgs) (*releaseResult, error) {
				return &releaseResult{}, nil
			}, activity.RegisterOptions{Name: "claim/release"})
			rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(scriptrt.WithModule("claim", m)))
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				session, err := rt.LoadScript(&scriptrt.Script{Name: "claim_test.star", Contents: "def main():\n    return " + tt.call + "\n"}, scriptrt.WithWorkflowContext(ctx))
				if err != nil {
					return err
				}
				main, err := session.GetGlobal("main")
				if err != nil {
					return err
				}
				_, err = session.Execute(main, &scriptrt.Args{}, scriptrt.WithTemporalThreadModifier(ctx))
				return err
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if received.Pool != "repair/host-a" || received.Limit != 1 {
				t.Fatalf("activity args: %+v", received)
			}
			if tt.durable {
				want := durableClaimArgs{Identity: "site-a/host-a", IncidentKey: "incident-a", Policy: claimPolicy{MaxAttempts: 2, AttemptWindow: time.Hour, Cooldown: 10 * time.Minute}}
				if received.Durable == nil || *received.Durable != want {
					t.Fatalf("durable args: %+v, want %+v", received.Durable, want)
				}
			} else {
				serialized, err := json.Marshal(received)
				if err != nil {
					t.Fatal(err)
				}
				if string(serialized) != `{"Limit":1,"Pool":"repair/host-a"}` {
					t.Fatalf("legacy activity payload changed: %s", serialized)
				}
			}
		})
	}
}
