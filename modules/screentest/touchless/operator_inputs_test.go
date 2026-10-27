// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Tests for the operator-inputs wrapper: the phase/active filter, producer-bug
// refusals, and the consume relay
package touchless

import (
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

func activeOverrideRow(id int64, group string, phase pipeline.PhaseType, minNodes int) pipeline.PipelineDomainThresholdOverride {
	return pipeline.PipelineDomainThresholdOverride{ID: id, DomainName: group, Phase: phase, MinNodes: minNodes}
}

func TestActiveThresholdOverridesBucketsRowsByPhase(t *testing.T) {
	t.Parallel()
	fake := &fakeScreentest{activeThresholdOverrides: []pipeline.PipelineDomainThresholdOverride{
		activeOverrideRow(1, "dom1", "SNST", 12),
		activeOverrideRow(2, "dom2", "MNST", 8),
	}}
	overrides, err := newPipelineOperatorInputs(fake).ActiveThresholdOverrides(nil, liveScope(t))
	if err != nil {
		t.Fatalf("ActiveThresholdOverrides: %v", err)
	}
	if len(overrides) != 2 || overrides["SNST"]["dom1"] != (thresholdOverride{ID: 1, MinNodes: 12}) ||
		overrides["MNST"]["dom2"] != (thresholdOverride{ID: 2, MinNodes: 8}) {
		t.Errorf("overrides = %+v, want each row bucketed under its own phase", overrides)
	}
	if len(fake.thresholdOverrideReadScopes) != 1 || fake.thresholdOverrideReadScopes[0] != liveScope(t).Scope() {
		t.Errorf("read scopes = %v, want the caller's scope relayed", fake.thresholdOverrideReadScopes)
	}
}

// a dangling override — its phase or scope level no longer matches the
// registry — must not still lower today's quorum
func TestActiveThresholdOverridesSkipsDanglingRows(t *testing.T) {
	t.Parallel()
	dangling := activeOverrideRow(1, "dom1", "SNST", 12)
	dangling.Dangling = true
	fake := &fakeScreentest{activeThresholdOverrides: []pipeline.PipelineDomainThresholdOverride{
		dangling,
		activeOverrideRow(2, "dom2", "MNST", 8),
	}}
	overrides, err := newPipelineOperatorInputs(fake).ActiveThresholdOverrides(nil, liveScope(t))
	if err != nil {
		t.Fatalf("ActiveThresholdOverrides: %v", err)
	}
	if _, present := overrides["SNST"]["dom1"]; present {
		t.Errorf("overrides = %+v, want the dangling row dropped", overrides)
	}
	if overrides["MNST"]["dom2"] != (thresholdOverride{ID: 2, MinNodes: 8}) {
		t.Errorf("overrides = %+v, want the non-dangling row kept", overrides)
	}
}

func TestActiveThresholdOverridesRefusesProducerBugs(t *testing.T) {
	t.Parallel()
	used := time.Now()
	consumedRow := activeOverrideRow(3, "dom3", "SNST", 4)
	consumedRow.UsedAt = &used
	tests := []struct {
		name string
		rows []pipeline.PipelineDomainThresholdOverride
		want string
	}{
		// the read's own contract is active-only rows, so an inactive one is
		// a broken seam, never a row to skip
		{"inactive row", []pipeline.PipelineDomainThresholdOverride{consumedRow}, "inactive"},
		{"no group", []pipeline.PipelineDomainThresholdOverride{activeOverrideRow(1, "", "SNST", 2)}, "no group"},
		{"approved zero", []pipeline.PipelineDomainThresholdOverride{activeOverrideRow(1, "dom1", "SNST", 0)}, "approves 0"},
		{"two active for one group", []pipeline.PipelineDomainThresholdOverride{
			activeOverrideRow(1, "dom1", "SNST", 2), activeOverrideRow(2, "dom1", "SNST", 3),
		}, "twice"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeScreentest{activeThresholdOverrides: tt.rows}
			_, err := newPipelineOperatorInputs(fake).ActiveThresholdOverrides(nil, liveScope(t))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to say %q", err, tt.want)
			}
		})
	}
	if _, err := newPipelineOperatorInputs(&fakeScreentest{nilResults: true}).ActiveThresholdOverrides(nil, liveScope(t)); err == nil {
		t.Error("a nil read result was accepted instead of refused")
	}
}

func TestActiveThresholdOverridesWrapsReadErrors(t *testing.T) {
	t.Parallel()
	fake := &fakeScreentest{thresholdOverrideErr: errBoom}
	_, err := newPipelineOperatorInputs(fake).ActiveThresholdOverrides(nil, liveScope(t))
	if err == nil || !strings.Contains(err.Error(), "read threshold overrides") {
		t.Errorf("err = %v, want the read error wrapped", err)
	}
}

func TestConsumeThresholdOverridesWrapsErrors(t *testing.T) {
	t.Parallel()
	fake := &fakeScreentest{markUsedErr: errBoom}
	err := newPipelineOperatorInputs(fake).ConsumeThresholdOverrides(nil, liveScope(t), []int64{7, 9})
	// the wrap's one contribution is the batch size that failed to settle
	if err == nil || !strings.Contains(err.Error(), "2") {
		t.Errorf("err = %v, want the consume error wrapped with the count", err)
	}
}

func TestConsumeThresholdOverridesRelaysAndSkipsEmpty(t *testing.T) {
	t.Parallel()
	fake := &fakeScreentest{}
	wrapper := newPipelineOperatorInputs(fake)
	if err := wrapper.ConsumeThresholdOverrides(nil, liveScope(t), nil); err != nil || len(fake.markedUsed) != 0 {
		t.Errorf("empty consume = (%v, %v), want a no-op", err, fake.markedUsed)
	}
	if err := wrapper.ConsumeThresholdOverrides(nil, liveScope(t), []int64{7, 9}); err != nil {
		t.Fatalf("ConsumeThresholdOverrides: %v", err)
	}
	if len(fake.markedUsed) != 1 || len(fake.markedUsed[0]) != 2 {
		t.Errorf("marked used = %v, want one batch of two ids", fake.markedUsed)
	}
}

func TestDynamicLaunchTagsRelaysReadErrors(t *testing.T) {
	t.Parallel()
	fake := &fakeScreentest{dynamicTags: []string{"hw_config:x"}}
	tags, err := newPipelineOperatorInputs(fake).DynamicLaunchTags(nil)
	if err != nil || len(tags) != 1 {
		t.Errorf("tags = (%v, %v), want the stored stamp", tags, err)
	}
	fake.dynamicTagsErr = errBoom
	if _, err := newPipelineOperatorInputs(fake).DynamicLaunchTags(nil); err == nil {
		t.Error("a read error was swallowed")
	}
}
