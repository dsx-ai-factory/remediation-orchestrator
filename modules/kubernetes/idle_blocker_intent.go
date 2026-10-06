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
	"fmt"

	pgx "github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

const (
	nonRetryableErrorTypeIdleBlockerDisabled       = "KubernetesIdleBlockerDisabledError"
	nonRetryableErrorTypeIdleBlockerIntentNotFound = "KubernetesIdleBlockerIntentNotFoundError"
)

var errIdleBlockerIntentNotFound = errors.New("no idle-blocker intent row exists for node")

type idleBlockerIntentRow struct {
	NodeUID   string
	NodeName  string
	Namespace string
	Image     string
}

type (
	reconcileIdleBlockerIntentArgs struct {
		ClusterName string         `json:"cluster_name"`
		Nodes       []NodeInstance `json:"nodes,omitempty"`
	}
	reconcileIdleBlockerIntentResult struct {
		NumIntentsActivated int      `json:"num_intents_activated"`
		NumPodsReconciled   int      `json:"num_pods_reconciled"`
		NumIntentsPruned    int      `json:"num_intents_pruned"`
		Errors              []string `json:"errors"`
	}
)

func (a *Activities) getSyncedNodeInstances(ctx context.Context, clusterName string) ([]NodeInstance, error) {
	if a.p == nil {
		return nil, fmt.Errorf("database pool is not configured")
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := a.p.Query(ctx,
		`SELECT uid, name
		FROM kubernetes_nodes
		WHERE tenant_uuid = @tenant_uuid
			AND cluster_name = @cluster_name
		ORDER BY name`,
		pgx.NamedArgs{
			"tenant_uuid":  tenantUUID,
			"cluster_name": clusterName,
		})
	if err != nil {
		return nil, fmt.Errorf("couldn't query synced node instances: %w", err)
	}

	nodes, err := pgx.CollectRows(rows, pgx.RowToStructByPos[NodeInstance])
	if err != nil {
		return nil, fmt.Errorf("couldn't collect synced node instances: %w", err)
	}
	return nodes, nil
}

func (a *Activities) checkIdleBlockerEnabled() error {
	if !a.idleBlockerEnabled {
		return temporal.NewNonRetryableApplicationError(
			"idle blocker is not enabled for this tenant",
			nonRetryableErrorTypeIdleBlockerDisabled,
			nil)
	}
	return nil
}

func (a *Activities) idleBlockerNamespaceOrDefault() string {
	if a.idleBlockerNamespace != "" {
		return a.idleBlockerNamespace
	}
	return "default"
}

func (a *Activities) upsertActiveIdleBlockerIntent(ctx context.Context, clusterName string, node NodeInstance, namespace, image string) error {
	if a.p == nil {
		return fmt.Errorf("database pool is not configured")
	}
	if node.UID == "" {
		return fmt.Errorf("node UID is required for idle-blocker intent")
	}
	if namespace == "" {
		namespace = a.idleBlockerNamespaceOrDefault()
	}
	if image == "" {
		image = defaultIdleBlockerImage
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	_, err := a.p.Exec(ctx,
		`INSERT INTO kubernetes_idle_blocker_intent (
			tenant_uuid, cluster_name, node_uid, node_name, namespace, image, released_at, updated_at
		) VALUES (@tenant_uuid, @cluster_name, @node_uid, @node_name, @namespace, @image, NULL, now())
		ON CONFLICT (tenant_uuid, cluster_name, node_uid)
		DO UPDATE SET
			node_name = EXCLUDED.node_name,
			namespace = EXCLUDED.namespace,
			image = EXCLUDED.image,
			released_at = NULL,
			updated_at = now()`,
		pgx.NamedArgs{
			"tenant_uuid":  tenantUUID,
			"cluster_name": clusterName,
			"node_uid":     node.UID,
			"node_name":    node.Name,
			"namespace":    namespace,
			"image":        image,
		})
	if err != nil {
		return fmt.Errorf("couldn't upsert active idle-blocker intent for node %s: %w", node.Name, err)
	}
	return nil
}

func (a *Activities) insertIdleBlockerIntentIfAbsent(ctx context.Context, clusterName string, node NodeInstance, namespace, image string) (bool, error) {
	if a.p == nil {
		return false, fmt.Errorf("database pool is not configured")
	}
	if node.UID == "" {
		return false, fmt.Errorf("node UID is required for idle-blocker intent")
	}
	if namespace == "" {
		namespace = a.idleBlockerNamespaceOrDefault()
	}
	if image == "" {
		image = defaultIdleBlockerImage
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	tag, err := a.p.Exec(ctx,
		`INSERT INTO kubernetes_idle_blocker_intent (
			tenant_uuid, cluster_name, node_uid, node_name, namespace, image, released_at, updated_at
		) VALUES (@tenant_uuid, @cluster_name, @node_uid, @node_name, @namespace, @image, NULL, now())
		ON CONFLICT (tenant_uuid, cluster_name, node_uid) DO NOTHING`,
		pgx.NamedArgs{
			"tenant_uuid":  tenantUUID,
			"cluster_name": clusterName,
			"node_uid":     node.UID,
			"node_name":    node.Name,
			"namespace":    namespace,
			"image":        image,
		})
	if err != nil {
		return false, fmt.Errorf("couldn't insert idle-blocker intent for node %s: %w", node.Name, err)
	}
	return tag.RowsAffected() > 0, nil
}

func (a *Activities) updateIdleBlockerIntentNodeName(ctx context.Context, clusterName string, node NodeInstance) error {
	if a.p == nil {
		return fmt.Errorf("database pool is not configured")
	}
	if node.UID == "" {
		return fmt.Errorf("node UID is required for idle-blocker intent")
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	_, err := a.p.Exec(ctx,
		`UPDATE kubernetes_idle_blocker_intent
		SET node_name = @node_name, updated_at = now()
		WHERE tenant_uuid = @tenant_uuid
			AND cluster_name = @cluster_name
			AND node_uid = @node_uid`,
		pgx.NamedArgs{
			"tenant_uuid":  tenantUUID,
			"cluster_name": clusterName,
			"node_uid":     node.UID,
			"node_name":    node.Name,
		})
	if err != nil {
		return fmt.Errorf("couldn't update idle-blocker intent node name for %s: %w", node.Name, err)
	}
	return nil
}

func (a *Activities) intentNamespaceForNode(ctx context.Context, clusterName, nodeName string) (string, error) {
	if a.p == nil {
		return "", fmt.Errorf("database pool is not configured")
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	var namespace string
	err := a.p.QueryRow(ctx,
		`SELECT namespace
		FROM kubernetes_idle_blocker_intent
		WHERE tenant_uuid = @tenant_uuid
			AND cluster_name = @cluster_name
			AND node_name = @node_name
		ORDER BY updated_at DESC
		LIMIT 1`,
		pgx.NamedArgs{
			"tenant_uuid":  tenantUUID,
			"cluster_name": clusterName,
			"node_name":    nodeName,
		}).Scan(&namespace)
	if err != nil {
		if err == pgx.ErrNoRows {
			return a.idleBlockerNamespaceOrDefault(), nil
		}
		return "", fmt.Errorf("couldn't get idle-blocker intent namespace for node %s: %w", nodeName, err)
	}
	if namespace == "" {
		return a.idleBlockerNamespaceOrDefault(), nil
	}
	return namespace, nil
}

func (a *Activities) resolveIdleBlockerNamespace(ctx context.Context, clusterName, nodeName, requested string) (string, error) {
	if requested != "" {
		return requested, nil
	}
	return a.intentNamespaceForNode(ctx, clusterName, nodeName)
}

func (a *Activities) releaseIdleBlockerIntent(ctx context.Context, clusterName, nodeUID string) error {
	if a.p == nil {
		return fmt.Errorf("database pool is not configured")
	}
	if nodeUID == "" {
		return fmt.Errorf("node UID is required to release idle-blocker intent")
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	tag, err := a.p.Exec(ctx,
		`UPDATE kubernetes_idle_blocker_intent
		SET released_at = now(), updated_at = now()
		WHERE tenant_uuid = @tenant_uuid
			AND cluster_name = @cluster_name
			AND node_uid = @node_uid`,
		pgx.NamedArgs{
			"tenant_uuid":  tenantUUID,
			"cluster_name": clusterName,
			"node_uid":     nodeUID,
		})
	if err != nil {
		return fmt.Errorf("couldn't release idle-blocker intent for node UID %s: %w", nodeUID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w UID %s in cluster %s", errIdleBlockerIntentNotFound, nodeUID, clusterName)
	}
	return nil
}

func (a *Activities) listActiveIdleBlockerIntents(ctx context.Context, clusterName string) ([]idleBlockerIntentRow, error) {
	if a.p == nil {
		return nil, fmt.Errorf("database pool is not configured")
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := a.p.Query(ctx,
		`SELECT node_uid, node_name, namespace, image
		FROM kubernetes_idle_blocker_intent
		WHERE tenant_uuid = @tenant_uuid
			AND cluster_name = @cluster_name
			AND released_at IS NULL
		ORDER BY node_name`,
		pgx.NamedArgs{
			"tenant_uuid":  tenantUUID,
			"cluster_name": clusterName,
		})
	if err != nil {
		return nil, fmt.Errorf("couldn't list active idle-blocker intents: %w", err)
	}
	defer rows.Close()

	intents := make([]idleBlockerIntentRow, 0)
	for rows.Next() {
		var row idleBlockerIntentRow
		if err := rows.Scan(&row.NodeUID, &row.NodeName, &row.Namespace, &row.Image); err != nil {
			return nil, fmt.Errorf("couldn't scan idle-blocker intent row: %w", err)
		}
		intents = append(intents, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating idle-blocker intent rows: %w", err)
	}
	return intents, nil
}

func (a *Activities) pruneIdleBlockerIntents(ctx context.Context, clusterName string, nodeUIDs []string) (int64, error) {
	if a.p == nil {
		return 0, fmt.Errorf("database pool is not configured")
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	var tag pgconn.CommandTag
	var err error
	if len(nodeUIDs) == 0 {
		tag, err = a.p.Exec(ctx,
			`DELETE FROM kubernetes_idle_blocker_intent
			WHERE tenant_uuid = @tenant_uuid
				AND cluster_name = @cluster_name
				AND released_at IS NULL`,
			pgx.NamedArgs{
				"tenant_uuid":  tenantUUID,
				"cluster_name": clusterName,
			})
	} else {
		tag, err = a.p.Exec(ctx,
			`DELETE FROM kubernetes_idle_blocker_intent
			WHERE tenant_uuid = @tenant_uuid
				AND cluster_name = @cluster_name
				AND released_at IS NULL
				AND NOT (node_uid = ANY(@node_uids))`,
			pgx.NamedArgs{
				"tenant_uuid":  tenantUUID,
				"cluster_name": clusterName,
				"node_uids":    nodeUIDs,
			})
	}
	if err != nil {
		return 0, fmt.Errorf("couldn't prune idle-blocker intents: %w", err)
	}
	return tag.RowsAffected(), nil
}

func (a *Activities) reconcileIdleBlockerIntent(ctx context.Context, args reconcileIdleBlockerIntentArgs) (*reconcileIdleBlockerIntentResult, error) {
	logger := activity.GetLogger(ctx)

	if !a.idleBlockerEnabled {
		return &reconcileIdleBlockerIntentResult{}, nil
	}
	nodes, err := a.getSyncedNodeInstances(ctx, args.ClusterName)
	if err != nil {
		return nil, err
	}

	namespace := a.idleBlockerNamespaceOrDefault()
	image := defaultIdleBlockerImage

	result := &reconcileIdleBlockerIntentResult{}
	for _, node := range nodes {
		inserted, insertErr := a.insertIdleBlockerIntentIfAbsent(ctx, args.ClusterName, node, namespace, image)
		if insertErr != nil {
			return nil, insertErr
		}
		if inserted {
			result.NumIntentsActivated++
		} else if updateErr := a.updateIdleBlockerIntentNodeName(ctx, args.ClusterName, node); updateErr != nil {
			return nil, updateErr
		}
	}

	pruned, err := a.pruneIdleBlockerIntents(ctx, args.ClusterName, nodeUIDsFromInstances(nodes))
	if err != nil {
		return nil, err
	}
	result.NumIntentsPruned = int(pruned)

	activeIntents, err := a.listActiveIdleBlockerIntents(ctx, args.ClusterName)
	if err != nil {
		return nil, err
	}

	var reconcileErrs []error
	for _, intent := range activeIntents {
		_, podErr := a.ensureIdleBlockerPod(ctx, createIdleBlockerPodArgs{
			ClusterName: args.ClusterName,
			Namespace:   intent.Namespace,
			NodeName:    intent.NodeName,
			Image:       intent.Image,
		})
		if podErr != nil {
			reconcileErrs = append(reconcileErrs, fmt.Errorf("node %s: %w", intent.NodeName, podErr))
			continue
		}
		result.NumPodsReconciled++
	}

	if len(reconcileErrs) > 0 {
		result.Errors = make([]string, 0, len(reconcileErrs))
		for _, reconcileErr := range reconcileErrs {
			result.Errors = append(result.Errors, reconcileErr.Error())
		}
		logger.Warn("some idle-blocker pods failed to reconcile", "errors", reconcileErrs)
	}

	return result, nil
}
