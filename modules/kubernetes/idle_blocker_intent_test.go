// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package kubernetes

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/testsuite"
	coreV1 "k8s.io/api/core/v1"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func newIdleBlockerTestActivities(t *testing.T, clientset kubernetes.Interface) *Activities {
	t.Helper()
	return &Activities{
		p:                    dbtest.NewMaestroTestDB(t),
		idleBlockerEnabled:   true,
		idleBlockerNamespace: "default",
		clientsetFactory: func(_ string) (kubernetes.Interface, error) {
			return clientset, nil
		},
	}
}

func idleBlockerTestContext(t *testing.T) context.Context {
	t.Helper()
	return tenantcontext.WithTenantUUIDInContext(t.Context(), tenant.DefaultTenantUUID.String())
}

func idleBlockerTestNode(name, uid string) *coreV1.Node {
	return &coreV1.Node{
		ObjectMeta: metaV1.ObjectMeta{
			Name: name,
			UID:  types.UID(uid),
		},
	}
}

func testNodeInstance(name, uid string) NodeInstance {
	return NodeInstance{UID: uid, Name: name}
}

func TestCreateIdleBlockerPod_Disabled(t *testing.T) {
	t.Parallel()

	clientset := fake.NewSimpleClientset(idleBlockerTestNode("worker-1", "uid-worker-1"))
	a := &Activities{
		idleBlockerEnabled: false,
		clientsetFactory: func(_ string) (kubernetes.Interface, error) {
			return clientset, nil
		},
	}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(a.createIdleBlockerPod)

	_, err := env.ExecuteActivity(a.createIdleBlockerPod, createIdleBlockerPodArgs{
		ClusterName: "test-cluster",
		Namespace:   "default",
		NodeName:    "worker-1",
	})
	if err == nil {
		t.Fatal("createIdleBlockerPod() error = nil, want disabled error")
	}
}

func TestReleaseIdleBlockerIntent_NoIntentRow(t *testing.T) {
	t.Parallel()

	a := &Activities{
		p:                  dbtest.NewMaestroTestDB(t),
		idleBlockerEnabled: true,
	}
	ctx := idleBlockerTestContext(t)

	err := a.releaseIdleBlockerIntent(ctx, "cluster-a", "uid-missing")
	if err == nil {
		t.Fatal("releaseIdleBlockerIntent() error = nil, want no intent row error")
	}
	if !errors.Is(err, errIdleBlockerIntentNotFound) {
		t.Fatalf("releaseIdleBlockerIntent() error = %v, want %v", err, errIdleBlockerIntentNotFound)
	}
}

func TestUpsertActiveIdleBlockerIntent(t *testing.T) {
	t.Parallel()

	a := &Activities{
		p:                  dbtest.NewMaestroTestDB(t),
		idleBlockerEnabled: true,
	}
	ctx := idleBlockerTestContext(t)
	node := testNodeInstance("worker-1", "uid-worker-1")

	if err := a.upsertActiveIdleBlockerIntent(ctx, "cluster-a", node, "maestro", ""); err != nil {
		t.Fatalf("upsertActiveIdleBlockerIntent() error = %v", err)
	}

	releasedAt, err := a.getIdleBlockerIntentReleasedAtForTest(ctx, "cluster-a", node.UID)
	if err != nil {
		t.Fatalf("getIdleBlockerIntentReleasedAtForTest() error = %v", err)
	}
	if releasedAt != nil {
		t.Fatalf("released_at = %v, want nil after upsert", releasedAt)
	}

	if releaseErr := a.releaseIdleBlockerIntent(ctx, "cluster-a", node.UID); releaseErr != nil {
		t.Fatalf("releaseIdleBlockerIntent() error = %v", releaseErr)
	}
	releasedAt, err = a.getIdleBlockerIntentReleasedAtForTest(ctx, "cluster-a", node.UID)
	if err != nil {
		t.Fatalf("getIdleBlockerIntentReleasedAtForTest() error = %v", err)
	}
	if releasedAt == nil {
		t.Fatal("released_at = nil, want timestamp after release")
	}

	if reactivateErr := a.upsertActiveIdleBlockerIntent(ctx, "cluster-a", node, "default", defaultIdleBlockerImage); reactivateErr != nil {
		t.Fatalf("upsertActiveIdleBlockerIntent() reactivate error = %v", reactivateErr)
	}
	releasedAt, err = a.getIdleBlockerIntentReleasedAtForTest(ctx, "cluster-a", node.UID)
	if err != nil {
		t.Fatalf("getIdleBlockerIntentReleasedAtForTest() error = %v", err)
	}
	if releasedAt != nil {
		t.Fatalf("released_at = %v, want nil after reactivation", releasedAt)
	}
}

func TestInsertIdleBlockerIntentIfAbsent_DoesNotResurrectReleased(t *testing.T) {
	t.Parallel()

	a := &Activities{
		p:                  dbtest.NewMaestroTestDB(t),
		idleBlockerEnabled: true,
	}
	ctx := idleBlockerTestContext(t)
	node := testNodeInstance("worker-1", "uid-worker-1")

	if err := a.upsertActiveIdleBlockerIntent(ctx, "cluster-a", node, "default", defaultIdleBlockerImage); err != nil {
		t.Fatalf("upsertActiveIdleBlockerIntent() error = %v", err)
	}
	if err := a.releaseIdleBlockerIntent(ctx, "cluster-a", node.UID); err != nil {
		t.Fatalf("releaseIdleBlockerIntent() error = %v", err)
	}

	inserted, err := a.insertIdleBlockerIntentIfAbsent(ctx, "cluster-a", node, "default", defaultIdleBlockerImage)
	if err != nil {
		t.Fatalf("insertIdleBlockerIntentIfAbsent() error = %v", err)
	}
	if inserted {
		t.Fatal("insertIdleBlockerIntentIfAbsent() inserted = true, want false for released row")
	}

	active, err := a.listActiveIdleBlockerIntents(ctx, "cluster-a")
	if err != nil {
		t.Fatalf("listActiveIdleBlockerIntents() error = %v", err)
	}
	if len(active) != 0 {
		t.Fatalf("len(active intents) = %d, want 0", len(active))
	}
}

func TestPruneIdleBlockerIntents(t *testing.T) {
	t.Parallel()

	a := &Activities{
		p:                  dbtest.NewMaestroTestDB(t),
		idleBlockerEnabled: true,
	}
	ctx := idleBlockerTestContext(t)

	if err := a.upsertActiveIdleBlockerIntent(ctx, "cluster-a", testNodeInstance("worker-1", "uid-1"), "default", defaultIdleBlockerImage); err != nil {
		t.Fatalf("upsertActiveIdleBlockerIntent(worker-1) error = %v", err)
	}
	if err := a.upsertActiveIdleBlockerIntent(ctx, "cluster-a", testNodeInstance("worker-2", "uid-2"), "default", defaultIdleBlockerImage); err != nil {
		t.Fatalf("upsertActiveIdleBlockerIntent(worker-2) error = %v", err)
	}

	pruned, err := a.pruneIdleBlockerIntents(ctx, "cluster-a", []string{"uid-1"})
	if err != nil {
		t.Fatalf("pruneIdleBlockerIntents() error = %v", err)
	}
	if pruned != 1 {
		t.Fatalf("pruned = %d, want 1", pruned)
	}

	active, err := a.listActiveIdleBlockerIntents(ctx, "cluster-a")
	if err != nil {
		t.Fatalf("listActiveIdleBlockerIntents() error = %v", err)
	}
	if len(active) != 1 || active[0].NodeName != "worker-1" {
		t.Fatalf("active intents = %+v, want only worker-1", active)
	}
}

func TestPruneIdleBlockerIntents_PreservesReleasedTombstone(t *testing.T) {
	t.Parallel()

	a := &Activities{
		p:                  dbtest.NewMaestroTestDB(t),
		idleBlockerEnabled: true,
	}
	ctx := idleBlockerTestContext(t)
	node := testNodeInstance("worker-1", "uid-worker-1")

	if err := a.upsertActiveIdleBlockerIntent(ctx, "cluster-a", node, "default", defaultIdleBlockerImage); err != nil {
		t.Fatalf("upsertActiveIdleBlockerIntent() error = %v", err)
	}
	if err := a.releaseIdleBlockerIntent(ctx, "cluster-a", node.UID); err != nil {
		t.Fatalf("releaseIdleBlockerIntent() error = %v", err)
	}

	pruned, err := a.pruneIdleBlockerIntents(ctx, "cluster-a", []string{})
	if err != nil {
		t.Fatalf("pruneIdleBlockerIntents() error = %v", err)
	}
	if pruned != 0 {
		t.Fatalf("pruned = %d, want 0 for released tombstone", pruned)
	}

	releasedAt, err := a.getIdleBlockerIntentReleasedAtForTest(ctx, "cluster-a", node.UID)
	if err != nil {
		t.Fatalf("getIdleBlockerIntentReleasedAtForTest() error = %v", err)
	}
	if releasedAt == nil {
		t.Fatal("released_at = nil, want tombstone preserved")
	}

	inserted, err := a.insertIdleBlockerIntentIfAbsent(ctx, "cluster-a", node, "default", defaultIdleBlockerImage)
	if err != nil {
		t.Fatalf("insertIdleBlockerIntentIfAbsent() error = %v", err)
	}
	if inserted {
		t.Fatal("insertIdleBlockerIntentIfAbsent() inserted = true, want false after tombstone survived prune")
	}
}

func TestInsertIdleBlockerIntentIfAbsent_NewUIDSameHostname(t *testing.T) {
	t.Parallel()

	a := &Activities{
		p:                  dbtest.NewMaestroTestDB(t),
		idleBlockerEnabled: true,
	}
	ctx := idleBlockerTestContext(t)

	oldNode := testNodeInstance("worker-1", "uid-old")
	if err := a.upsertActiveIdleBlockerIntent(ctx, "cluster-a", oldNode, "default", defaultIdleBlockerImage); err != nil {
		t.Fatalf("upsertActiveIdleBlockerIntent() error = %v", err)
	}
	if err := a.releaseIdleBlockerIntent(ctx, "cluster-a", oldNode.UID); err != nil {
		t.Fatalf("releaseIdleBlockerIntent() error = %v", err)
	}

	newNode := testNodeInstance("worker-1", "uid-new")
	inserted, err := a.insertIdleBlockerIntentIfAbsent(ctx, "cluster-a", newNode, "default", defaultIdleBlockerImage)
	if err != nil {
		t.Fatalf("insertIdleBlockerIntentIfAbsent() error = %v", err)
	}
	if !inserted {
		t.Fatal("insertIdleBlockerIntentIfAbsent() inserted = false, want true for new UID")
	}

	active, err := a.listActiveIdleBlockerIntents(ctx, "cluster-a")
	if err != nil {
		t.Fatalf("listActiveIdleBlockerIntents() error = %v", err)
	}
	if len(active) != 1 || active[0].NodeUID != "uid-new" {
		t.Fatalf("active intents = %+v, want one active intent for uid-new", active)
	}
}

func TestReconcileIdleBlockerIntent_ActivatesNewNodes(t *testing.T) {
	t.Parallel()

	nodeName := "worker-1"
	nodeUID := "uid-worker-1"
	podName := idleBlockerPodName(nodeName)
	existing := &coreV1.Pod{
		ObjectMeta: metaV1.ObjectMeta{
			Name:      podName,
			Namespace: "default",
			Labels: map[string]string{
				idleBlockerLabelKey: idleBlockerLabelValue,
			},
		},
		Spec: coreV1.PodSpec{NodeName: nodeName},
		Status: coreV1.PodStatus{
			Phase: coreV1.PodRunning,
		},
	}

	a := newIdleBlockerTestActivities(t, fake.NewSimpleClientset(existing))
	ctx := idleBlockerTestContext(t)
	if err := a.upsertNodes(ctx, []*Node{{
		UID:     nodeUID,
		Name:    nodeName,
		Cluster: "test-cluster",
		Taints:  []*Taint{},
	}}, "test-cluster"); err != nil {
		t.Fatalf("upsertNodes() error = %v", err)
	}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(a.reconcileIdleBlockerIntent)

	val, err := env.ExecuteActivity(a.reconcileIdleBlockerIntent, reconcileIdleBlockerIntentArgs{
		ClusterName: "test-cluster",
	})
	if err != nil {
		t.Fatalf("reconcileIdleBlockerIntent() error = %v", err)
	}
	var result reconcileIdleBlockerIntentResult
	if getErr := val.Get(&result); getErr != nil {
		t.Fatalf("decode reconcileIdleBlockerIntent result: %v", getErr)
	}
	if result.NumIntentsActivated != 1 {
		t.Fatalf("NumIntentsActivated = %d, want 1", result.NumIntentsActivated)
	}
	if result.NumPodsReconciled != 1 {
		t.Fatalf("NumPodsReconciled = %d, want 1", result.NumPodsReconciled)
	}

	active, err := a.listActiveIdleBlockerIntents(ctx, "test-cluster")
	if err != nil {
		t.Fatalf("listActiveIdleBlockerIntents() error = %v", err)
	}
	if len(active) != 1 {
		t.Fatalf("len(active intents) = %d, want 1", len(active))
	}
}

func TestReconcileIdleBlockerIntent_ContinuesAfterPodFailure(t *testing.T) {
	t.Parallel()

	runningNode := "worker-1"
	runningUID := "uid-worker-1"
	failedNode := "worker-2"
	failedUID := "uid-worker-2"
	runningPod := &coreV1.Pod{
		ObjectMeta: metaV1.ObjectMeta{
			Name:      idleBlockerPodName(runningNode),
			Namespace: "default",
			Labels: map[string]string{
				idleBlockerLabelKey: idleBlockerLabelValue,
			},
		},
		Spec: coreV1.PodSpec{NodeName: runningNode},
		Status: coreV1.PodStatus{
			Phase: coreV1.PodRunning,
		},
	}
	failedPod := &coreV1.Pod{
		ObjectMeta: metaV1.ObjectMeta{
			Name:      idleBlockerPodName(failedNode),
			Namespace: "default",
		},
		Spec: coreV1.PodSpec{NodeName: failedNode},
	}

	a := newIdleBlockerTestActivities(t, fake.NewSimpleClientset(runningPod, failedPod))
	ctx := idleBlockerTestContext(t)
	if err := a.upsertNodes(ctx, []*Node{
		{UID: runningUID, Name: runningNode, Cluster: "test-cluster", Taints: []*Taint{}},
		{UID: failedUID, Name: failedNode, Cluster: "test-cluster", Taints: []*Taint{}},
	}, "test-cluster"); err != nil {
		t.Fatalf("upsertNodes() error = %v", err)
	}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(a.reconcileIdleBlockerIntent)

	val, err := env.ExecuteActivity(a.reconcileIdleBlockerIntent, reconcileIdleBlockerIntentArgs{
		ClusterName: "test-cluster",
	})
	if err != nil {
		t.Fatalf("reconcileIdleBlockerIntent() error = %v", err)
	}
	var result reconcileIdleBlockerIntentResult
	if getErr := val.Get(&result); getErr != nil {
		t.Fatalf("decode reconcileIdleBlockerIntent result: %v", getErr)
	}
	if result.NumIntentsActivated != 2 {
		t.Fatalf("NumIntentsActivated = %d, want 2", result.NumIntentsActivated)
	}
	if result.NumPodsReconciled != 1 {
		t.Fatalf("NumPodsReconciled = %d, want 1", result.NumPodsReconciled)
	}
	if len(result.Errors) != 1 {
		t.Fatalf("Errors = %v, want one pod reconcile error", result.Errors)
	}
	if !strings.Contains(result.Errors[0], failedNode) {
		t.Fatalf("Errors[0] = %q, want to mention node %q", result.Errors[0], failedNode)
	}
}

func TestReconcileIdleBlockerIntent_SkippedWhenDisabled(t *testing.T) {
	t.Parallel()

	a := &Activities{
		p:                  dbtest.NewMaestroTestDB(t),
		idleBlockerEnabled: false,
	}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(a.reconcileIdleBlockerIntent)

	val, err := env.ExecuteActivity(a.reconcileIdleBlockerIntent, reconcileIdleBlockerIntentArgs{
		ClusterName: "test-cluster",
	})
	if err != nil {
		t.Fatalf("reconcileIdleBlockerIntent() error = %v", err)
	}
	var result reconcileIdleBlockerIntentResult
	if getErr := val.Get(&result); getErr != nil {
		t.Fatalf("decode reconcileIdleBlockerIntent result: %v", getErr)
	}
	if result.NumIntentsActivated != 0 || result.NumPodsReconciled != 0 {
		t.Fatalf("result = %+v, want zero counts when disabled", result)
	}
}

func (a *Activities) getIdleBlockerIntentReleasedAtForTest(ctx context.Context, clusterName, nodeUID string) (*time.Time, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	var releasedAt *time.Time
	err := a.p.QueryRow(ctx,
		`SELECT released_at FROM kubernetes_idle_blocker_intent
		WHERE tenant_uuid = @tenant_uuid AND cluster_name = @cluster_name AND node_uid = @node_uid`,
		pgx.NamedArgs{
			"tenant_uuid":  tenantUUID,
			"cluster_name": clusterName,
			"node_uid":     nodeUID,
		}).Scan(&releasedAt)
	if err != nil {
		return nil, err
	}
	return releasedAt, nil
}

func TestModuleConfigIdleBlockerDefaults(t *testing.T) {
	t.Parallel()

	cfg := ModuleConfig{
		KubeConfigPath:    "/etc/maestro/kubeconfig",
		SyncNodesInterval: "5m",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if cfg.IdleBlockerEnabled {
		t.Fatal("IdleBlockerEnabled = true, want false by default")
	}
	if got := cfg.IdleBlockerNamespaceOrDefault(); got != "default" {
		t.Fatalf("IdleBlockerNamespaceOrDefault() = %q, want default", got)
	}

	override := ModuleConfig{IdleBlockerNamespace: "maestro-idle"}
	if got := override.IdleBlockerNamespaceOrDefault(); got != "maestro-idle" {
		t.Fatalf("IdleBlockerNamespaceOrDefault() = %q, want maestro-idle", got)
	}
}

func TestModuleConfigIdleBlockerTenantIsolation(t *testing.T) {
	t.Parallel()

	pool := dbtest.NewMaestroTestDB(t)
	tenantA := "11111111-1111-1111-1111-111111111111"
	tenantB := "22222222-2222-2222-2222-222222222222"

	a := &Activities{
		p:                  pool,
		idleBlockerEnabled: true,
	}

	ctxA := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantA)
	ctxB := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantB)
	node := testNodeInstance("worker-1", "uid-worker-1")

	if err := a.upsertActiveIdleBlockerIntent(ctxA, "cluster-a", node, "default", defaultIdleBlockerImage); err != nil {
		t.Fatalf("upsert for tenant A error = %v", err)
	}
	if err := a.upsertActiveIdleBlockerIntent(ctxB, "cluster-a", node, "default", defaultIdleBlockerImage); err != nil {
		t.Fatalf("upsert for tenant B error = %v", err)
	}

	activeA, err := a.listActiveIdleBlockerIntents(ctxA, "cluster-a")
	if err != nil {
		t.Fatalf("list tenant A error = %v", err)
	}
	activeB, err := a.listActiveIdleBlockerIntents(ctxB, "cluster-a")
	if err != nil {
		t.Fatalf("list tenant B error = %v", err)
	}
	if len(activeA) != 1 || len(activeB) != 1 {
		t.Fatalf("tenant A intents = %d, tenant B intents = %d, want 1 each", len(activeA), len(activeB))
	}
}

func TestResolveIdleBlockerNamespace(t *testing.T) {
	t.Parallel()

	pool := dbtest.NewMaestroTestDB(t)
	a := &Activities{
		p:                    pool,
		idleBlockerEnabled:   true,
		idleBlockerNamespace: "tenant-default",
	}
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenant.DefaultTenantUUID.String())
	node := testNodeInstance("worker-1", "uid-worker-1")

	if got, err := a.resolveIdleBlockerNamespace(ctx, "cluster-a", "worker-1", "explicit-ns"); err != nil {
		t.Fatalf("resolveIdleBlockerNamespace(explicit) error = %v", err)
	} else if got != "explicit-ns" {
		t.Fatalf("resolveIdleBlockerNamespace(explicit) = %q, want explicit-ns", got)
	}

	if got, err := a.resolveIdleBlockerNamespace(ctx, "cluster-a", "worker-1", ""); err != nil {
		t.Fatalf("resolveIdleBlockerNamespace(config default) error = %v", err)
	} else if got != "tenant-default" {
		t.Fatalf("resolveIdleBlockerNamespace(config default) = %q, want tenant-default", got)
	}

	if err := a.upsertActiveIdleBlockerIntent(ctx, "cluster-a", node, "intent-ns", defaultIdleBlockerImage); err != nil {
		t.Fatalf("upsertActiveIdleBlockerIntent() error = %v", err)
	}
	if got, err := a.resolveIdleBlockerNamespace(ctx, "cluster-a", "worker-1", ""); err != nil {
		t.Fatalf("resolveIdleBlockerNamespace(intent) error = %v", err)
	} else if got != "intent-ns" {
		t.Fatalf("resolveIdleBlockerNamespace(intent) = %q, want intent-ns", got)
	}
}

func TestIntentNamespaceForNodeDatabasePoolNotConfigured(t *testing.T) {
	t.Parallel()

	a := &Activities{
		idleBlockerEnabled:   true,
		idleBlockerNamespace: "tenant-default",
	}
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenant.DefaultTenantUUID.String())

	if _, err := a.intentNamespaceForNode(ctx, "cluster-a", "worker-1"); err == nil {
		t.Fatal("intentNamespaceForNode() error = nil, want database pool not configured")
	}

	if _, err := a.resolveIdleBlockerNamespace(ctx, "cluster-a", "worker-1", ""); err == nil {
		t.Fatal("resolveIdleBlockerNamespace() error = nil, want database pool not configured")
	}
}
