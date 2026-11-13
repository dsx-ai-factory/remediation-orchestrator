// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
	coreV1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

func bulkTaintActivities(clientset kubernetes.Interface) *Activities {
	return &Activities{
		allowedClusterNames: newAllowedClusterNames([]string{"alpha"}),
		clientsetFactory: func(string) (kubernetes.Interface, error) {
			return clientset, nil
		},
	}
}

func executeBulkAddTaint(t *testing.T, a *Activities, args bulkAddTaintArgs) (*bulkAddTaintResult, error) {
	t.Helper()
	env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.RegisterActivity(a.bulkAddTaint)
	val, err := env.ExecuteActivity(a.bulkAddTaint, args)
	if err != nil {
		return nil, err
	}
	result := &bulkAddTaintResult{}
	if err := val.Get(result); err != nil {
		t.Fatalf("decode bulkAddTaint result: %v", err)
	}
	return result, nil
}

func TestSetNodeTaint(t *testing.T) {
	t.Parallel()

	fence := coreV1.Taint{Key: "screentest.dgxc.nvidia.com/role", Effect: coreV1.TaintEffectNoSchedule}
	other := coreV1.Taint{Key: "nvidia.com/gpu", Value: "present", Effect: coreV1.TaintEffectNoSchedule}

	tests := []struct {
		name        string
		taints      []coreV1.Taint
		wantTaints  []coreV1.Taint
		wantUpdates int
	}{
		{
			name:        "appends and keeps other taints",
			taints:      []coreV1.Taint{other},
			wantTaints:  []coreV1.Taint{other, fence},
			wantUpdates: 1,
		},
		{
			name:        "exact taint writes nothing",
			taints:      []coreV1.Taint{other, fence},
			wantTaints:  []coreV1.Taint{other, fence},
			wantUpdates: 0,
		},
		{
			name:        "same key with another value is replaced",
			taints:      []coreV1.Taint{{Key: fence.Key, Value: "stale", Effect: fence.Effect}},
			wantTaints:  []coreV1.Taint{fence},
			wantUpdates: 1,
		},
		{
			name: "same key with another effect is replaced, one key is one fence",
			taints: []coreV1.Taint{
				{Key: fence.Key, Effect: coreV1.TaintEffectNoExecute},
				fence,
			},
			wantTaints:  []coreV1.Taint{fence},
			wantUpdates: 1,
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			clientset := fake.NewSimpleClientset(&coreV1.Node{
				ObjectMeta: metaV1.ObjectMeta{Name: "worker-1"},
				Spec:       coreV1.NodeSpec{Taints: tt.taints},
			})
			updates := 0
			clientset.PrependReactor("update", "nodes", func(_ clienttesting.Action) (bool, runtime.Object, error) {
				updates++
				return false, nil, nil
			})

			if err := setNodeTaint(context.Background(), clientset, "worker-1", fence); err != nil {
				t.Fatalf("setNodeTaint() error = %v", err)
			}

			node, err := clientset.CoreV1().Nodes().Get(context.Background(), "worker-1", metaV1.GetOptions{})
			if err != nil {
				t.Fatalf("get updated node: %v", err)
			}
			if !slices.Equal(node.Spec.Taints, tt.wantTaints) {
				t.Fatalf("node taints = %+v, want %+v", node.Spec.Taints, tt.wantTaints)
			}
			if updates != tt.wantUpdates {
				t.Fatalf("updates = %d, want %d", updates, tt.wantUpdates)
			}
		})
	}
}

func TestBulkAddTaint(t *testing.T) {
	t.Parallel()

	fenceKey := "screentest.dgxc.nvidia.com/role"
	clientset := fake.NewSimpleClientset(
		&coreV1.Node{ObjectMeta: metaV1.ObjectMeta{Name: "worker-1"}},
		&coreV1.Node{ObjectMeta: metaV1.ObjectMeta{Name: "worker-2"}},
		&coreV1.Node{ObjectMeta: metaV1.ObjectMeta{Name: "worker-3"}},
	)
	activities := bulkTaintActivities(clientset)
	// worker-1 appears twice to cover the dedupe path end to end.
	args := bulkAddTaintArgs{
		ClusterName: "alpha",
		Nodes:       []string{"worker-1", "worker-2", "worker-3", "missing", "worker-1"},
		Key:         fenceKey,
		Effect:      "NoSchedule",
	}

	assertFenced := func(t *testing.T) {
		t.Helper()
		for _, name := range []string{"worker-1", "worker-2", "worker-3"} {
			node, err := clientset.CoreV1().Nodes().Get(context.Background(), name, metaV1.GetOptions{})
			if err != nil {
				t.Fatalf("get node %s: %v", name, err)
			}
			want := []coreV1.Taint{{Key: fenceKey, Effect: coreV1.TaintEffectNoSchedule}}
			if !slices.Equal(node.Spec.Taints, want) {
				t.Fatalf("node %s taints = %+v, want %+v", name, node.Spec.Taints, want)
			}
		}
	}

	// Fail-forward: the missing node fails alone, the others are tainted.
	result, err := executeBulkAddTaint(t, activities, args)
	if err != nil {
		t.Fatalf("bulkAddTaint() error = %v", err)
	}
	if len(result.Failures) != 1 || !strings.Contains(result.Failures["missing"], "not found") {
		t.Fatalf("failures = %v, want only a not-found entry for %q", result.Failures, "missing")
	}
	assertFenced(t)

	// Idempotent: the rerun changes nothing and fails the same node.
	result, err = executeBulkAddTaint(t, activities, args)
	if err != nil {
		t.Fatalf("bulkAddTaint() rerun error = %v", err)
	}
	if len(result.Failures) != 1 {
		t.Fatalf("rerun failures = %v, want only the missing node", result.Failures)
	}
	assertFenced(t)
}

func TestBulkAddTaintRejectsInvalidInput(t *testing.T) {
	t.Parallel()

	tooMany := make([]string, maxBulkNodes+1)
	for i := range tooMany {
		tooMany[i] = "worker"
	}

	tests := []struct {
		name    string
		args    bulkAddTaintArgs
		wantErr string
	}{
		{
			name:    "empty nodes rejected",
			args:    bulkAddTaintArgs{Key: "k", Effect: "NoSchedule"},
			wantErr: "nodes are required",
		},
		{
			name:    "too many nodes rejected",
			args:    bulkAddTaintArgs{Nodes: tooMany, Key: "k", Effect: "NoSchedule"},
			wantErr: "too many nodes",
		},
		{
			name:    "empty node name rejected",
			args:    bulkAddTaintArgs{Nodes: []string{"worker-1", ""}, Key: "k", Effect: "NoSchedule"},
			wantErr: "node names must not be empty",
		},
		{
			name:    "empty key rejected",
			args:    bulkAddTaintArgs{Nodes: []string{"worker-1"}, Effect: "NoSchedule"},
			wantErr: "taint key is required",
		},
		{
			name:    "invalid effect rejected",
			args:    bulkAddTaintArgs{Nodes: []string{"worker-1"}, Key: "k", Effect: "Sometimes"},
			wantErr: "invalid taint effect",
		},
		{
			name:    "malformed key rejected",
			args:    bulkAddTaintArgs{Nodes: []string{"worker-1"}, Key: "bad key!", Effect: "NoSchedule"},
			wantErr: "invalid taint key",
		},
		{
			name:    "malformed value rejected",
			args:    bulkAddTaintArgs{Nodes: []string{"worker-1"}, Key: "k", Value: "bad value!", Effect: "NoSchedule"},
			wantErr: "invalid taint value",
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			activities := bulkTaintActivities(fake.NewSimpleClientset())
			_, err := executeBulkAddTaint(t, activities, tt.args)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("bulkAddTaint() error = %v, want error containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestTruncateFailureReason(t *testing.T) {
	t.Parallel()

	short := `nodes "missing" not found`
	if got := truncateFailureReason(short); got != short {
		t.Fatalf("truncateFailureReason(short) = %q, want unchanged", got)
	}

	long := strings.Repeat("x", 2*maxFailureReasonBytes)
	got := truncateFailureReason(long)
	if !strings.HasSuffix(got, " [truncated]") {
		t.Fatalf("truncateFailureReason(long) = %q, want a truncation marker", got)
	}
	if want := maxFailureReasonBytes + len(" [truncated]"); len(got) != want {
		t.Fatalf("len = %d, want %d", len(got), want)
	}
}

func TestForEachNodeConcurrently(t *testing.T) {
	t.Parallel()

	plainFailMsg := func(node string, err error) string {
		return fmt.Sprintf("op failed on %q: %v", node, err)
	}

	t.Run("retries a conflict and the predicate sees the raw error", func(t *testing.T) {
		t.Parallel()
		var mu sync.Mutex
		calls := 0
		failures, err := forEachNodeConcurrently(context.Background(), []string{"worker-1"}, "tainted",
			func(string) error {
				mu.Lock()
				defer mu.Unlock()
				calls++
				if calls == 1 {
					return k8serrors.NewConflict(schema.GroupResource{Resource: "nodes"}, "worker-1", errors.New("stale read"))
				}
				return nil
			}, plainFailMsg)
		if err != nil || len(failures) != 0 || calls != 2 {
			t.Fatalf("forEachNodeConcurrently() = %v, %v after %d calls, want success after a retry", failures, err, calls)
		}
	})

	t.Run("cancelled context returns the context error, no fabricated failures", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		calls := 0
		failures, err := forEachNodeConcurrently(ctx, []string{"worker-1", "worker-2"}, "tainted",
			func(string) error {
				calls++
				return nil
			}, plainFailMsg)
		if !errors.Is(err, context.Canceled) || failures != nil || calls != 0 {
			t.Fatalf("forEachNodeConcurrently() = %v, %v after %d calls, want nil map and context.Canceled", failures, err, calls)
		}
	})

	t.Run("runs every node while holding the concurrency bound", func(t *testing.T) {
		t.Parallel()
		nodes := make([]string, 3*bulkNodeConcurrency)
		for i := range nodes {
			nodes[i] = fmt.Sprintf("worker-%d", i)
		}
		var mu sync.Mutex
		inFlight, calls := 0, 0
		boundHeld := true
		failures, err := forEachNodeConcurrently(context.Background(), nodes, "tainted",
			func(string) error {
				mu.Lock()
				inFlight++
				calls++
				if inFlight > bulkNodeConcurrency {
					boundHeld = false
				}
				mu.Unlock()
				mu.Lock()
				inFlight--
				mu.Unlock()
				return nil
			}, plainFailMsg)
		if err != nil || len(failures) != 0 {
			t.Fatalf("forEachNodeConcurrently() = %v, %v, want full success", failures, err)
		}
		if calls != len(nodes) || !boundHeld {
			t.Fatalf("calls = %d (want %d), bound held = %v", calls, len(nodes), boundHeld)
		}
	})

	t.Run("long failure messages are truncated", func(t *testing.T) {
		t.Parallel()
		opErr := errors.New("boom")
		failures, err := forEachNodeConcurrently(context.Background(), []string{"worker-1"}, "tainted",
			func(string) error { return opErr },
			func(string, error) string { return strings.Repeat("x", 2*maxFailureReasonBytes) })
		if err != nil {
			t.Fatalf("forEachNodeConcurrently() error = %v", err)
		}
		want := maxFailureReasonBytes + len(" [truncated]")
		if got := failures["worker-1"]; len(got) != want {
			t.Fatalf("failure length = %d, want %d", len(got), want)
		}
	})
}

func TestRetryTransient(t *testing.T) {
	t.Parallel()

	t.Run("conflicts are retried", func(t *testing.T) {
		t.Parallel()
		calls := 0
		err := retryTransient(func() error {
			calls++
			if calls == 1 {
				return k8serrors.NewConflict(schema.GroupResource{Resource: "nodes"}, "worker-1", errors.New("stale read"))
			}
			return nil
		})
		if err != nil || calls != 2 {
			t.Fatalf("retryTransient() error = %v after %d calls, want nil after 2", err, calls)
		}
	})

	t.Run("context cancellation is never retried", func(t *testing.T) {
		t.Parallel()
		calls := 0
		err := retryTransient(func() error {
			calls++
			return context.Canceled
		})
		if !errors.Is(err, context.Canceled) || calls != 1 {
			t.Fatalf("retryTransient() error = %v after %d calls, want context.Canceled after 1", err, calls)
		}
	})

	t.Run("forbidden fails immediately", func(t *testing.T) {
		t.Parallel()
		calls := 0
		forbidden := k8serrors.NewForbidden(schema.GroupResource{Resource: "nodes"}, "worker-1", errors.New("denied"))
		err := retryTransient(func() error {
			calls++
			return forbidden
		})
		if !errors.Is(err, forbidden) || calls != 1 {
			t.Fatalf("retryTransient() error = %v after %d calls, want the forbidden error after 1", err, calls)
		}
	})
}

func TestBulkAddTaintStarlarkBinding(t *testing.T) {
	t.Parallel()

	gotArgs := make([]bulkAddTaintArgs, 0)

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(
		func(_ context.Context, args bulkAddTaintArgs) (*bulkAddTaintResult, error) {
			gotArgs = append(gotArgs, args)
			failures := map[string]string{}
			if slices.Contains(args.Nodes, "missing") {
				failures["missing"] = "nodes \"missing\" not found"
			}
			return &bulkAddTaintResult{Failures: failures}, nil
		},
		activity.RegisterOptions{Name: ModuleName + "/bulk_add_taint"},
	)

	module := &Module{
		config: &ModuleConfig{ClusterNames: []string{"cluster-a"}},
		bulkAddTaintFn: temporalutil.NewExecuteActivityFunc[bulkAddTaintArgs, bulkAddTaintResult](
			ModuleName, "bulk_add_taint", nil, temporalutil.DefaultFastTimeout,
		),
	}
	runtime, session := nodeMutationScript(t, module, `
    result = kubernetes.bulk_add_taint(["worker-1", "worker-2"], "screentest.dgxc.nvidia.com/role")
    if len(result.failures) != 0:
        fail("expected no failures, got " + str(result.failures))
    result = kubernetes.bulk_add_taint(["missing"], "screentest.dgxc.nvidia.com/role", value="v", effect="NoExecute")
    if result.failures["missing"] != 'nodes "missing" not found':
        fail("expected the missing node's failure, got " + str(result.failures))
`)

	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return executeNodeMutationScript(ctx, runtime, session)
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("bulk add taint workflow error = %v", err)
	}

	want := []bulkAddTaintArgs{
		{ClusterName: "cluster-a", Nodes: []string{"worker-1", "worker-2"}, Key: "screentest.dgxc.nvidia.com/role", Value: "", Effect: "NoSchedule"},
		{ClusterName: "cluster-a", Nodes: []string{"missing"}, Key: "screentest.dgxc.nvidia.com/role", Value: "v", Effect: "NoExecute"},
	}
	if len(gotArgs) != len(want) {
		t.Fatalf("bulk add taint args = %#v, want %#v", gotArgs, want)
	}
	for i := range want {
		if !slices.Equal(gotArgs[i].Nodes, want[i].Nodes) || gotArgs[i].Key != want[i].Key ||
			gotArgs[i].Value != want[i].Value || gotArgs[i].Effect != want[i].Effect {
			t.Fatalf("bulk add taint args[%d] = %#v, want %#v", i, gotArgs[i], want[i])
		}
	}
}

func executeBulkRemoveTaint(t *testing.T, a *Activities, args bulkRemoveTaintArgs) (*bulkRemoveTaintResult, error) {
	t.Helper()
	env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.RegisterActivity(a.bulkRemoveTaint)
	val, err := env.ExecuteActivity(a.bulkRemoveTaint, args)
	if err != nil {
		return nil, err
	}
	result := &bulkRemoveTaintResult{}
	if err := val.Get(result); err != nil {
		t.Fatalf("decode bulkRemoveTaint result: %v", err)
	}
	return result, nil
}

func TestRemoveNodeTaint(t *testing.T) {
	t.Parallel()

	fence := coreV1.Taint{Key: "screentest.dgxc.nvidia.com/role", Effect: coreV1.TaintEffectNoSchedule}
	other := coreV1.Taint{Key: "nvidia.com/gpu", Value: "present", Effect: coreV1.TaintEffectNoSchedule}

	tests := []struct {
		name        string
		taints      []coreV1.Taint
		wantTaints  []coreV1.Taint
		wantUpdates int
	}{
		{
			name:        "removes the key and keeps other taints",
			taints:      []coreV1.Taint{other, fence},
			wantTaints:  []coreV1.Taint{other},
			wantUpdates: 1,
		},
		{
			name: "removes every taint under the key regardless of effect",
			taints: []coreV1.Taint{
				fence,
				{Key: fence.Key, Effect: coreV1.TaintEffectNoExecute},
				other,
			},
			wantTaints:  []coreV1.Taint{other},
			wantUpdates: 1,
		},
		{
			name:        "absent key writes nothing",
			taints:      []coreV1.Taint{other},
			wantTaints:  []coreV1.Taint{other},
			wantUpdates: 0,
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			clientset := fake.NewSimpleClientset(&coreV1.Node{
				ObjectMeta: metaV1.ObjectMeta{Name: "worker-1"},
				Spec:       coreV1.NodeSpec{Taints: tt.taints},
			})
			updates := 0
			clientset.PrependReactor("update", "nodes", func(_ clienttesting.Action) (bool, runtime.Object, error) {
				updates++
				return false, nil, nil
			})

			if err := removeNodeTaint(context.Background(), clientset, "worker-1", fence.Key); err != nil {
				t.Fatalf("removeNodeTaint() error = %v", err)
			}

			node, err := clientset.CoreV1().Nodes().Get(context.Background(), "worker-1", metaV1.GetOptions{})
			if err != nil {
				t.Fatalf("get updated node: %v", err)
			}
			if !slices.Equal(node.Spec.Taints, tt.wantTaints) {
				t.Errorf("node taints = %+v, want %+v", node.Spec.Taints, tt.wantTaints)
			}
			if updates != tt.wantUpdates {
				t.Errorf("update calls = %d, want %d", updates, tt.wantUpdates)
			}
		})
	}
}

func TestBulkRemoveTaint(t *testing.T) {
	t.Parallel()

	fence := coreV1.Taint{Key: "screentest.dgxc.nvidia.com/role", Effect: coreV1.TaintEffectNoSchedule}
	other := coreV1.Taint{Key: "nvidia.com/gpu", Value: "present", Effect: coreV1.TaintEffectNoExecute}

	clientset := fake.NewSimpleClientset(
		&coreV1.Node{
			ObjectMeta: metaV1.ObjectMeta{Name: "worker-1"},
			Spec:       coreV1.NodeSpec{Taints: []coreV1.Taint{fence, other}},
		},
		&coreV1.Node{
			ObjectMeta: metaV1.ObjectMeta{Name: "worker-2"},
			Spec:       coreV1.NodeSpec{Taints: []coreV1.Taint{fence}},
		},
	)

	// Duplicates collapse to one write per node, a missing node fails
	// forward, and the other nodes still succeed.
	result, err := executeBulkRemoveTaint(t, bulkTaintActivities(clientset), bulkRemoveTaintArgs{
		ClusterName: "alpha",
		Nodes:       []string{"worker-1", "worker-1", "missing", "worker-2"},
		Key:         fence.Key,
	})
	if err != nil {
		t.Fatalf("bulkRemoveTaint() error = %v", err)
	}
	if len(result.Failures) != 1 || !strings.Contains(result.Failures["missing"], "not found") {
		t.Fatalf("failures = %v, want only the missing node", result.Failures)
	}

	node, err := clientset.CoreV1().Nodes().Get(context.Background(), "worker-1", metaV1.GetOptions{})
	if err != nil {
		t.Fatalf("get updated node: %v", err)
	}
	if !slices.Equal(node.Spec.Taints, []coreV1.Taint{other}) {
		t.Errorf("worker-1 taints = %+v, want only the unrelated taint", node.Spec.Taints)
	}
	node, err = clientset.CoreV1().Nodes().Get(context.Background(), "worker-2", metaV1.GetOptions{})
	if err != nil {
		t.Fatalf("get updated node: %v", err)
	}
	if len(node.Spec.Taints) != 0 {
		t.Errorf("worker-2 taints = %+v, want none", node.Spec.Taints)
	}
}

func TestBulkRemoveTaintRejectsInvalidInput(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		args    bulkRemoveTaintArgs
		wantErr string
	}{
		{
			name:    "empty node list",
			args:    bulkRemoveTaintArgs{ClusterName: "alpha", Key: "k"},
			wantErr: "nodes are required",
		},
		{
			name:    "empty node name",
			args:    bulkRemoveTaintArgs{ClusterName: "alpha", Nodes: []string{"worker-1", ""}, Key: "k"},
			wantErr: "node names must not be empty",
		},
		{
			name:    "empty taint key",
			args:    bulkRemoveTaintArgs{ClusterName: "alpha", Nodes: []string{"worker-1"}},
			wantErr: "taint key is required",
		},
		{
			name:    "malformed taint key",
			args:    bulkRemoveTaintArgs{ClusterName: "alpha", Nodes: []string{"worker-1"}, Key: "bad key!"},
			wantErr: "invalid taint key",
		},
		{
			name: "too many nodes",
			args: bulkRemoveTaintArgs{
				ClusterName: "alpha",
				Nodes:       make([]string, maxBulkNodes+1),
				Key:         "k",
			},
			wantErr: "too many nodes",
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := executeBulkRemoveTaint(t, bulkTaintActivities(fake.NewSimpleClientset()), tt.args)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("bulkRemoveTaint() error = %v, want error containing %q", err, tt.wantErr)
			}
			var applicationErr *temporal.ApplicationError
			if !errors.As(err, &applicationErr) || !applicationErr.NonRetryable() {
				t.Fatalf("bulkRemoveTaint() error = %v, want non-retryable application error", err)
			}
		})
	}
}

func TestBulkRemoveTaintStarlarkBinding(t *testing.T) {
	t.Parallel()

	gotArgs := make([]bulkRemoveTaintArgs, 0)

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(
		func(_ context.Context, args bulkRemoveTaintArgs) (*bulkRemoveTaintResult, error) {
			gotArgs = append(gotArgs, args)
			failures := map[string]string{}
			if slices.Contains(args.Nodes, "missing") {
				failures["missing"] = "nodes \"missing\" not found"
			}
			return &bulkRemoveTaintResult{Failures: failures}, nil
		},
		activity.RegisterOptions{Name: ModuleName + "/bulk_remove_taint"},
	)

	module := &Module{
		config: &ModuleConfig{ClusterNames: []string{"cluster-a"}},
		bulkRemoveTaintFn: temporalutil.NewExecuteActivityFunc[bulkRemoveTaintArgs, bulkRemoveTaintResult](
			ModuleName, "bulk_remove_taint", nil, temporalutil.DefaultFastTimeout,
		),
	}
	runtime, session := nodeMutationScript(t, module, `
    result = kubernetes.bulk_remove_taint(["worker-1", "worker-2"], "screentest.dgxc.nvidia.com/role")
    if len(result.failures) != 0:
        fail("expected no failures, got " + str(result.failures))
    result = kubernetes.bulk_remove_taint(["missing"], "screentest.dgxc.nvidia.com/role")
    if result.failures["missing"] != 'nodes "missing" not found':
        fail("expected the missing node's failure, got " + str(result.failures))
`)

	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return executeNodeMutationScript(ctx, runtime, session)
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("bulk remove taint workflow error = %v", err)
	}

	want := []bulkRemoveTaintArgs{
		{ClusterName: "cluster-a", Nodes: []string{"worker-1", "worker-2"}, Key: "screentest.dgxc.nvidia.com/role"},
		{ClusterName: "cluster-a", Nodes: []string{"missing"}, Key: "screentest.dgxc.nvidia.com/role"},
	}
	if len(gotArgs) != len(want) {
		t.Fatalf("bulk remove taint args = %#v, want %#v", gotArgs, want)
	}
	for i := range want {
		if gotArgs[i].ClusterName != want[i].ClusterName || !slices.Equal(gotArgs[i].Nodes, want[i].Nodes) || gotArgs[i].Key != want[i].Key {
			t.Fatalf("bulk remove taint args[%d] = %#v, want %#v", i, gotArgs[i], want[i])
		}
	}
}
