// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"fmt"

	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kv"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// Tenant-scoped cluster config, kept in the screentest package to tag screentest runs.
// Stored as one row in the shared kv_stores table.
const (
	e2eDynamicThresholdTagsCollection = "e2e_dynamic_threshold_tags"
	e2eDynamicThresholdTagsKey        = "current"
	hwConfigTagPrefix                 = "hw_config:"
	swConfigTagPrefix                 = "sw_config:"
)

type getE2EDynamicThresholdTagsArgs struct{}

type setE2EDynamicThresholdTagsArgs struct {
	Hw     string
	Sw     string
	Reason string
}

type e2eDynamicThresholdTags struct {
	Hw     string
	Sw     string
	Reason string
	SetBy  string
}

// tags returns the run tags formed from the config, empties omitted. Building them Go-side keeps
// the hw_config:/sw_config: prefixes in one place (used both here and by set-time validation).
func (t e2eDynamicThresholdTags) tags() []string {
	tags := []string{}
	if t.Hw != "" {
		tags = append(tags, hwConfigTagPrefix+t.Hw)
	}
	if t.Sw != "" {
		tags = append(tags, swConfigTagPrefix+t.Sw)
	}
	return tags
}

func (sta *screentestActivities) getE2EDynamicThresholdTags(ctx context.Context, _ getE2EDynamicThresholdTagsArgs) (*e2eDynamicThresholdTags, error) {
	res, err := kv.NewActivities(sta.module.pool).Get(ctx, kv.GetArgs{
		Collection: e2eDynamicThresholdTagsCollection,
		Key:        e2eDynamicThresholdTagsKey,
	})
	if err != nil {
		return nil, fmt.Errorf("get e2e dynamic threshold tags: %w", err)
	}
	out := &e2eDynamicThresholdTags{}
	if !res.Found {
		return out, nil
	}
	m, ok := res.Value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("get e2e dynamic threshold tags: unexpected stored shape %T", res.Value)
	}
	out.Hw, _ = m["hw"].(string)
	out.Sw, _ = m["sw"].(string)
	out.Reason, _ = m["reason"].(string)
	out.SetBy, _ = m["set_by"].(string)
	return out, nil
}

func (sta *screentestActivities) setE2EDynamicThresholdTags(ctx context.Context, args setE2EDynamicThresholdTagsArgs) (*e2eDynamicThresholdTags, error) {
	// Reject at set-time any value that would form a run tag the screentest_tags CHECK constraint
	// rejects. Otherwise the bad value stores fine here and then fails insertTags on every later E2E
	// launch (whole run-insert rolls back), a latent break. Empty values inject no tag, so skip them.
	if args.Hw != "" && !pipeline.IsValidRunTag(hwConfigTagPrefix+args.Hw) {
		err := fmt.Errorf("set e2e dynamic threshold tags: hw %q would form an invalid run tag (allowed: letters, digits, . _ - :)", args.Hw)
		return nil, temporal.NewNonRetryableApplicationError(err.Error(), "InvalidArgument", err)
	}
	if args.Sw != "" && !pipeline.IsValidRunTag(swConfigTagPrefix+args.Sw) {
		err := fmt.Errorf("set e2e dynamic threshold tags: sw %q would form an invalid run tag (allowed: letters, digits, . _ - :)", args.Sw)
		return nil, temporal.NewNonRetryableApplicationError(err.Error(), "InvalidArgument", err)
	}
	// Best-effort actor for traceability; empty when the caller has no identity (e.g. local dev).
	setBy := identity.FromContext(ctx).ActorID
	payload, err := json.Marshal(map[string]string{
		"hw":     args.Hw,
		"sw":     args.Sw,
		"reason": args.Reason,
		"set_by": setBy,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal e2e dynamic threshold tags: %w", err)
	}
	if _, err := kv.NewActivities(sta.module.pool).Set(ctx, kv.SetArgs{
		Collection: e2eDynamicThresholdTagsCollection,
		Key:        e2eDynamicThresholdTagsKey,
		Value:      payload,
	}); err != nil {
		return nil, fmt.Errorf("set e2e dynamic threshold tags: %w", err)
	}
	return &e2eDynamicThresholdTags{Hw: args.Hw, Sw: args.Sw, Reason: args.Reason, SetBy: setBy}, nil
}

type e2eDynamicThresholdTagsResult struct {
	*e2eDynamicThresholdTags
}

func (r *e2eDynamicThresholdTagsResult) Attrs() scriptrt.StarDict {
	var v e2eDynamicThresholdTags
	if r != nil && r.e2eDynamicThresholdTags != nil {
		v = *r.e2eDynamicThresholdTags
	}
	return scriptrt.StarDict{
		"hw":     scriptrt.MakeStarValue("hardware config value; empty when unset", v.Hw),
		"sw":     scriptrt.MakeStarValue("software config value; empty when unset", v.Sw),
		"tags":   scriptrt.MakeStarValue("fully-formed run tags (hw_config:/sw_config:), empties omitted", v.tags()),
		"reason": scriptrt.MakeStarValue("operator-supplied reason for the last set", v.Reason),
		"set_by": scriptrt.MakeStarValue("actor that last set this config; empty when unknown", v.SetBy),
	}
}
