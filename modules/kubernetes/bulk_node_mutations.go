// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"go.temporal.io/sdk/activity"
	"golang.org/x/sync/errgroup"
	coreV1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	utilnet "k8s.io/apimachinery/pkg/util/net"
	utilvalidation "k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
)

const (
	// maxBulkNodes exists because a batch runs in one Temporal attempt:
	// an unbounded batch could outlive the activity timeout and push the
	// result payload toward Temporal's 2 MiB limit. Callers split larger
	// sets.
	maxBulkNodes = 1000
	// bulkNodeConcurrency is 1 for now: client-go's default rate limit (5
	// requests per second per client) serializes the writes anyway, so fanning
	// out adds load without speed. The knob stays so a future client rate
	// config can raise both together.
	bulkNodeConcurrency = 1
	// maxBulkLabelKeys bounds a bulk call's label key list so validation,
	// the per-node work, and failure messages stay small.
	maxBulkLabelKeys = 256
)

type (
	bulkAddTaintArgs struct {
		ClusterName string   `json:"cluster_name"`
		Nodes       []string `json:"nodes"`
		Key         string   `json:"key"`
		Value       string   `json:"value"`
		Effect      string   `json:"effect"`
	}
	bulkAddTaintResult struct {
		// Failures carries only failed nodes so the payload scales with
		// failures, not batch size; absence from the map means success.
		Failures map[string]string `json:"failures"`
	}
)

func validateBulkNodes(nodes []string) error {
	if len(nodes) == 0 {
		return invalidNodeMutationArgsError("nodes are required")
	}
	if len(nodes) > maxBulkNodes {
		return invalidNodeMutationArgsError(
			fmt.Sprintf("too many nodes: %d exceeds the max of %d per call", len(nodes), maxBulkNodes))
	}
	for _, node := range nodes {
		if node == "" {
			return invalidNodeMutationArgsError("node names must not be empty")
		}
	}
	return nil
}

// maxFailureReasonBytes caps one per-node failure message. A correlated
// failure across maxBulkNodes nodes with long webhook or transport errors
// could otherwise push the activity result past Temporal's 2 MiB payload
// limit, failing the whole result and losing every per-node failure.
const maxFailureReasonBytes = 512

func truncateFailureReason(reason string) string {
	if len(reason) <= maxFailureReasonBytes {
		return reason
	}
	return reason[:maxFailureReasonBytes] + " [truncated]"
}

// transientBackoff waits roughly twelve seconds across five tries because
// client-go's DefaultBackoff gives up in about a third of a second, too short
// for throttling or a brief API server blip. The budget stays small on
// purpose: a node still failing afterwards fails forward and the engine
// retries it from its own stored intent on the next tick.
var transientBackoff = wait.Backoff{
	Steps:    5,
	Duration: 1 * time.Second,
	Factor:   2,
	Jitter:   0.1,
	Cap:      5 * time.Second,
}

// retryTransient retries conflicts and transient API server or transport
// errors with bounded backoff. Everything else (not found, forbidden, webhook
// rejection, cancellation) fails the node immediately; the caller's next tick
// retries.
func retryTransient(fn func() error) error {
	// retry.OnError mistakes a context error from fn for its own
	// interruption and returns nil, which would record a cancelled write as
	// a success; remembering fn's last result lets us surface it instead.
	var finalErr error
	err := retry.OnError(transientBackoff, func(err error) bool {
		// Cancellation must fail at once, never sit out backoff waits. No
		// matcher below fires on a context error today, so this is defensive.
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return false
		}
		return k8serrors.IsConflict(err) || k8serrors.IsServerTimeout(err) ||
			k8serrors.IsTooManyRequests(err) || k8serrors.IsServiceUnavailable(err) ||
			k8serrors.IsInternalError(err) || k8serrors.IsTimeout(err) ||
			utilnet.IsConnectionReset(err) || utilnet.IsConnectionRefused(err) ||
			utilnet.IsProbableEOF(err)
	}, func() error {
		finalErr = fn()
		return finalErr
	})
	if err != nil {
		return err
	}
	return finalErr
}

// bulkAddTaint applies one taint to many nodes, fail-forward: each node
// succeeds or fails on its own and failures come back per node, never as a
// group verdict. There is no rollback; a failed node stays untainted and the
// caller's next tick retries. The whole batch runs in one Temporal attempt.
func (a *Activities) bulkAddTaint(ctx context.Context, args bulkAddTaintArgs) (*bulkAddTaintResult, error) {
	if err := validateBulkNodes(args.Nodes); err != nil {
		return nil, err
	}
	if args.Key == "" {
		return nil, invalidNodeMutationArgsError("taint key is required")
	}
	// Syntax is checked up front because the API server would otherwise
	// reject a malformed key or value once per node, burning the whole batch
	// on one typo.
	if errs := utilvalidation.IsQualifiedName(args.Key); len(errs) > 0 {
		return nil, invalidNodeMutationArgsError(
			fmt.Sprintf("invalid taint key %q: %s", args.Key, strings.Join(errs, ", ")))
	}
	if errs := utilvalidation.IsValidLabelValue(args.Value); len(errs) > 0 {
		return nil, invalidNodeMutationArgsError(
			fmt.Sprintf("invalid taint value %q: %s", args.Value, strings.Join(errs, ", ")))
	}
	effect := coreV1.TaintEffect(args.Effect)
	switch effect {
	case coreV1.TaintEffectNoSchedule, coreV1.TaintEffectPreferNoSchedule, coreV1.TaintEffectNoExecute:
	default:
		return nil, invalidNodeMutationArgsError(
			fmt.Sprintf("invalid taint effect %q: must be NoSchedule, PreferNoSchedule, or NoExecute", args.Effect))
	}

	clientset, err := a.ClientsetForContext(args.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("couldn't get clientset: %w", err)
	}

	desired := coreV1.Taint{Key: args.Key, Value: args.Value, Effect: effect}
	failures, err := forEachNodeConcurrently(ctx, dedupeNodes(args.Nodes), "tainted",
		func(node string) error {
			return setNodeTaint(ctx, clientset, node, desired)
		},
		func(node string, err error) string {
			return fmt.Sprintf("couldn't add taint %q to node %q: %v", args.Key, node, err)
		})
	if err != nil {
		return nil, err
	}

	return &bulkAddTaintResult{Failures: failures}, nil
}

// forEachNodeConcurrently runs op per node with bounded concurrency, retrying transient
// errors, heartbeating "<verb> N/M nodes", and returning truncated per-node
// failure messages keyed by node name. Callers hand it a duplicate-free node
// list so no two goroutines race a read-change-write on the same node.
//
// failMsg runs only after retries are exhausted: op's error must reach
// retryTransient unwrapped so the kubernetes error matchers in its predicate
// see the real API error, so wrapping happens here, afterwards.
func forEachNodeConcurrently(ctx context.Context, nodes []string, verb string,
	op func(node string) error,
	failMsg func(node string, err error) string,
) (map[string]string, error) {
	var mu sync.Mutex
	failures := make(map[string]string)
	done := 0
	var group errgroup.Group
	group.SetLimit(bulkNodeConcurrency)
	for _, node := range nodes {
		node := node
		group.Go(func() error {
			// A cancelled batch must not report fabricated node failures.
			if ctx.Err() != nil {
				return nil
			}
			err := retryTransient(func() error {
				return op(node)
			})
			mu.Lock()
			if err != nil {
				failures[node] = truncateFailureReason(failMsg(node, err))
			}
			done++
			progress := done
			mu.Unlock()
			// The guard lets unit tests drive the helper with a plain context.
			if activity.IsActivity(ctx) {
				activity.RecordHeartbeat(ctx, fmt.Sprintf("%s %d/%d nodes", verb, progress, len(nodes)))
			}
			return nil
		})
	}
	// Goroutines never return errors; per-node failures carry the reasons.
	_ = group.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return failures, nil
}

// dedupeNodes exists because a repeated name would race two read-change-writes
// on the same node; sorted order is fine since per-node ops are independent.
func dedupeNodes(nodes []string) []string {
	return slices.Compact(slices.Sorted(slices.Values(nodes)))
}

// setNodeTaint makes the node carry exactly the desired taint under its key:
// any existing taint with the same key is replaced regardless of effect (one
// key is one fence), taints under other keys are never touched, and a node
// already matching gets no write. A merge patch would replace the whole taint
// list, hence read-change-write with the GET's resourceVersion.
func setNodeTaint(ctx context.Context, clientset kubernetes.Interface, nodeName string, desired coreV1.Taint) error {
	nodes := clientset.CoreV1().Nodes()
	node, err := nodes.Get(ctx, nodeName, metaV1.GetOptions{})
	if err != nil {
		return err
	}

	kept := make([]coreV1.Taint, 0, len(node.Spec.Taints)+1)
	sameKey := 0
	exact := false
	for _, taint := range node.Spec.Taints {
		if taint.Key != desired.Key {
			kept = append(kept, taint)
			continue
		}
		sameKey++
		exact = exact || (taint.Value == desired.Value && taint.Effect == desired.Effect)
	}
	if sameKey == 1 && exact {
		return nil
	}

	node.Spec.Taints = append(kept, desired)
	_, err = nodes.Update(ctx, node, metaV1.UpdateOptions{})
	return err
}

type (
	bulkRemoveTaintArgs struct {
		ClusterName string   `json:"cluster_name"`
		Nodes       []string `json:"nodes"`
		Key         string   `json:"key"`
	}
	bulkRemoveTaintResult struct {
		// Failures is per node, never a group verdict: the caller retries
		// only the named nodes on its next tick, so a batch-level failure
		// would throw away the successes. Absent nodes succeeded.
		Failures map[string]string `json:"failures"`
	}
)

// bulkRemoveTaint removes the taint with the given key from many nodes,
// fail-forward like bulkAddTaint: per-node failures, no rollback, one
// Temporal attempt. Only the caller's key is removed because taints under
// other keys belong to other owners (NVSentinel, the provider).
func (a *Activities) bulkRemoveTaint(ctx context.Context, args bulkRemoveTaintArgs) (*bulkRemoveTaintResult, error) {
	if err := validateBulkNodes(args.Nodes); err != nil {
		return nil, err
	}
	if args.Key == "" {
		return nil, invalidNodeMutationArgsError("taint key is required")
	}
	// Syntax is checked up front because the API server would otherwise
	// reject a malformed key once per node, burning the whole batch on one
	// typo.
	if errs := utilvalidation.IsQualifiedName(args.Key); len(errs) > 0 {
		return nil, invalidNodeMutationArgsError(
			fmt.Sprintf("invalid taint key %q: %s", args.Key, strings.Join(errs, ", ")))
	}

	clientset, err := a.ClientsetForContext(args.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("couldn't get clientset: %w", err)
	}

	failures, err := forEachNodeConcurrently(ctx, dedupeNodes(args.Nodes), "untainted",
		func(node string) error {
			return removeNodeTaint(ctx, clientset, node, args.Key)
		},
		func(node string, err error) string {
			return fmt.Sprintf("couldn't remove taint %q from node %q: %v", args.Key, node, err)
		})
	if err != nil {
		return nil, err
	}

	return &bulkRemoveTaintResult{Failures: failures}, nil
}

// removeNodeTaint drops every taint with the given key. Taints under other
// keys stay because they belong to other owners (NVSentinel, the provider)
// and removing them would lift fences this caller never set. A merge patch
// would replace the whole taint list, hence read-change-write with the GET's
// resourceVersion, like setNodeTaint.
func removeNodeTaint(ctx context.Context, clientset kubernetes.Interface, nodeName, key string) error {
	nodes := clientset.CoreV1().Nodes()
	node, err := nodes.Get(ctx, nodeName, metaV1.GetOptions{})
	if err != nil {
		return err
	}

	kept := make([]coreV1.Taint, 0, len(node.Spec.Taints))
	for _, taint := range node.Spec.Taints {
		if taint.Key != key {
			kept = append(kept, taint)
		}
	}
	if len(kept) == len(node.Spec.Taints) {
		return nil
	}

	node.Spec.Taints = kept
	_, err = nodes.Update(ctx, node, metaV1.UpdateOptions{})
	return err
}

type (
	bulkRemoveNodeLabelsArgs struct {
		ClusterName string   `json:"cluster_name"`
		Nodes       []string `json:"nodes"`
		Keys        []string `json:"keys"`
	}
	bulkRemoveNodeLabelsResult struct {
		// Failures carries only failed nodes so the payload scales with
		// failures, not batch size; absence from the map means success.
		Failures map[string]string `json:"failures"`
	}
)

// bulkRemoveNodeLabels removes the given label keys from many nodes, fail-forward:
// each node succeeds or fails on its own and failures come back per node,
// never as a group verdict. There is no rollback; a failed node keeps its
// labels and the caller's next tick retries. The per-node patch names only the
// given keys, so a node carrying none of them is an idempotent success and
// other labels are never touched. The whole batch runs in one Temporal
// attempt.
func (a *Activities) bulkRemoveNodeLabels(ctx context.Context, args bulkRemoveNodeLabelsArgs) (*bulkRemoveNodeLabelsResult, error) {
	if err := validateBulkNodes(args.Nodes); err != nil {
		return nil, err
	}
	if len(args.Keys) == 0 {
		return nil, invalidNodeMutationArgsError("label keys are required")
	}
	if len(args.Keys) > maxBulkLabelKeys {
		return nil, invalidNodeMutationArgsError(
			fmt.Sprintf("too many label keys: %d exceeds the max of %d per call", len(args.Keys), maxBulkLabelKeys))
	}
	// A malformed key can never match a label, so the call would report
	// success while removing nothing; reject it instead, naming every
	// violation at once so the caller fixes the batch in one pass.
	violations := make([]string, 0)
	for _, key := range args.Keys {
		if errs := utilvalidation.IsQualifiedName(key); len(errs) > 0 {
			violations = append(violations, fmt.Sprintf("%q: %s", key, strings.Join(errs, ", ")))
		}
	}
	if len(violations) > 0 {
		return nil, invalidNodeMutationArgsError("invalid label keys: " + strings.Join(violations, "; "))
	}

	clientset, err := a.ClientsetForContext(args.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("couldn't get clientset: %w", err)
	}

	failures, err := forEachNodeConcurrently(ctx, dedupeNodes(args.Nodes), "cleared",
		func(node string) error {
			return removeNodeLabelKeys(ctx, clientset, node, args.Keys)
		},
		func(node string, err error) string {
			return fmt.Sprintf("couldn't remove labels %v from node %q: %v", args.Keys, node, err)
		})
	if err != nil {
		return nil, err
	}

	return &bulkRemoveNodeLabelsResult{Failures: failures}, nil
}

// removeNodeLabelKeys deletes the given keys from the node's labels with a
// strategic merge patch naming only those keys, so a concurrent edit to any
// other label can never be clobbered and no prior read is needed. Removing a
// key the node does not carry is a server-side no-op, which keeps reruns
// idempotent. One conflict-free request per node, matching the single-node
// remove_node_label activity.
func removeNodeLabelKeys(ctx context.Context, clientset kubernetes.Interface, nodeName string, keys []string) error {
	nodeLabels := make(map[string]any, len(keys))
	for _, key := range keys {
		nodeLabels[key] = nil
	}
	patch, err := json.Marshal(map[string]any{
		"metadata": map[string]any{"labels": nodeLabels},
	})
	if err != nil {
		return fmt.Errorf("couldn't marshal node label patch: %w", err)
	}
	_, err = clientset.CoreV1().Nodes().Patch(ctx, nodeName, types.StrategicMergePatchType, patch, metaV1.PatchOptions{})
	return err
}

// BulkSetNodeLabelsEntry is one label write delivered to every node in Nodes. A
// call carries several entries so one placement pass can give different
// groups different label values; the Starlark builtin sends one entry, the
// multi-entry form serves module callers. The module names no label keys;
// keys and values are the caller's.
type BulkSetNodeLabelsEntry struct {
	Nodes  []string          `json:"nodes"`
	Labels map[string]string `json:"labels"`
}

type (
	bulkSetNodeLabelsArgs struct {
		ClusterName string                   `json:"cluster_name"`
		Entries     []BulkSetNodeLabelsEntry `json:"entries"`
	}
	bulkSetNodeLabelsResult struct {
		// Failures carries only failed nodes so the payload scales with
		// failures, not batch size; absence from the map means success.
		Failures map[string]string `json:"failures"`
	}
)

// validateBulkSetNodeLabelsArgs rejects a node named in two entries instead of
// deduping: two label maps for one node has no single right answer, so it
// must fail loudly. Every problem is collected so one round trip reports the
// whole shape of a bad call, not just its first flaw.
func validateBulkSetNodeLabelsArgs(args bulkSetNodeLabelsArgs) error {
	if len(args.Entries) == 0 {
		return invalidNodeMutationArgsError("entries are required")
	}
	var problems []string
	seen := make(map[string]bool)
	total := 0
	for i, entry := range args.Entries {
		if err := validateBulkNodes(entry.Nodes); err != nil {
			problems = append(problems, fmt.Sprintf("entry %d: %v", i, err))
		}
		if len(entry.Labels) == 0 {
			problems = append(problems, fmt.Sprintf("entry %d has no labels", i))
		}
		if len(entry.Labels) > maxBulkLabelKeys {
			problems = append(problems,
				fmt.Sprintf("entry %d has %d label keys, max %d per entry", i, len(entry.Labels), maxBulkLabelKeys))
		}
		for key, value := range entry.Labels {
			if errs := utilvalidation.IsQualifiedName(key); len(errs) > 0 {
				problems = append(problems,
					fmt.Sprintf("entry %d has an invalid label key %q: %s", i, key, strings.Join(errs, "; ")))
			}
			if errs := utilvalidation.IsValidLabelValue(value); len(errs) > 0 {
				problems = append(problems,
					fmt.Sprintf("entry %d has an invalid value for label %q: %s", i, key, strings.Join(errs, "; ")))
			}
		}
		for _, node := range entry.Nodes {
			if seen[node] {
				problems = append(problems, fmt.Sprintf("node %q appears more than once", node))
			}
			seen[node] = true
		}
		total += len(entry.Nodes)
	}
	if total > maxBulkNodes {
		problems = append(problems,
			fmt.Sprintf("too many nodes: %d exceeds the max of %d per call", total, maxBulkNodes))
	}
	if len(problems) > 0 {
		return invalidNodeMutationArgsError(strings.Join(problems, "; "))
	}
	return nil
}

// bulkSetNodeLabels writes each entry's labels on each of its nodes. The batch is
// not atomic and can partially succeed: each node succeeds or fails on its
// own and failures come back per node, never as a group verdict. A node
// already carrying the requested values is a success. There is no rollback; a
// failed node keeps its old labels and the caller's next tick retries. The
// whole batch runs in one Temporal attempt.
func (a *Activities) bulkSetNodeLabels(ctx context.Context, args bulkSetNodeLabelsArgs) (*bulkSetNodeLabelsResult, error) {
	if err := validateBulkSetNodeLabelsArgs(args); err != nil {
		return nil, err
	}
	clientset, err := a.ClientsetForContext(args.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("couldn't get clientset: %w", err)
	}

	// Labels are a map, so a strategic merge patch writes only the named keys
	// and cannot conflict; taints are a list, which is why setNodeTaint must
	// read-change-write instead. A patch that changes nothing is a server-side
	// no-op, so a retried tick rewrites nothing. One patch per entry, shared
	// by its nodes; validation rejected duplicates, so each node has one patch.
	patchByNode := make(map[string][]byte)
	nodeNames := make([]string, 0, len(args.Entries))
	failures := make(map[string]string)
	for _, entry := range args.Entries {
		patch, marshalErr := json.Marshal(map[string]any{
			"metadata": map[string]any{"labels": entry.Labels},
		})
		if marshalErr != nil {
			// Fail the entry's nodes forward like any other per-node failure
			// instead of aborting the peers that have a valid patch.
			for _, node := range entry.Nodes {
				failures[node] = truncateFailureReason(
					fmt.Sprintf("couldn't marshal label patch for node %q: %v", node, marshalErr))
			}
			continue
		}
		for _, node := range entry.Nodes {
			patchByNode[node] = patch
			nodeNames = append(nodeNames, node)
		}
	}

	nodes := clientset.CoreV1().Nodes()
	opFailures, err := forEachNodeConcurrently(ctx, nodeNames, "labeled",
		func(node string) error {
			_, patchErr := nodes.Patch(ctx, node, types.StrategicMergePatchType, patchByNode[node], metaV1.PatchOptions{})
			return patchErr
		},
		func(node string, err error) string {
			return fmt.Sprintf("couldn't set labels on node %q: %v", node, err)
		})
	if err != nil {
		return nil, err
	}
	for node, reason := range opFailures {
		failures[node] = reason
	}

	return &bulkSetNodeLabelsResult{Failures: failures}, nil
}
