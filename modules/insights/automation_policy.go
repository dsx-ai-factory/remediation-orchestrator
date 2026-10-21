// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package insights

import (
	"fmt"
	"maps"
	"regexp"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
)

const automationMarkerMessage = "In automation"

// allowedReasonTags is the single tag list shared by irregular-host checks and get_allowed_tags.
func (mod *Module) allowedReasonTags() []string {
	if mod.cfg == nil {
		return nil
	}
	return mod.cfg.AllowedSlurmReasonTags
}

func (mod *Module) reasonEligible(reason string) bool {
	if tags := mod.allowedReasonTags(); len(tags) > 0 {
		return slurm.ParseDrainReason(reason).HasOnlyTagsFrom(tags)
	}
	if mod.cfg == nil {
		return true
	}
	for _, prefix := range mod.cfg.AutomationPolicy.ExcludedReasonPrefixes {
		if strings.HasPrefix(reason, prefix) {
			return false
		}
	}
	return true
}

func (mod *Module) hasReasonMarkers() bool {
	return mod.cfg != nil && len(mod.cfg.AutomationPolicy.ReasonMarkers) > 0
}

func (mod *Module) hasReasonMarker(reason string) bool {
	if mod.cfg == nil {
		return false
	}
	for _, marker := range mod.cfg.AutomationPolicy.ReasonMarkers {
		if strings.Contains(reason, marker) {
			return true
		}
	}
	return false
}

// markerTagPattern matches one drain-reason tag, the only form add_tag_to_drain_reason
// can write and slurm.ParseDrainReason recognizes.
var markerTagPattern = regexp.MustCompile(`^\[([A-Z0-9_]+)\]$`)

// markerTag returns the tag name of the first reason marker when that marker is a
// single drain-reason tag.
func (mod *Module) markerTag() (string, bool) {
	if !mod.hasReasonMarkers() {
		return "", false
	}
	match := markerTagPattern.FindStringSubmatch(mod.cfg.AutomationPolicy.ReasonMarkers[0])
	if match == nil {
		return "", false
	}
	return match[1], true
}

// irregularityDetails returns IrregularityDetails with a REPL step that restores
// this deployment's automation marker on NO_REASON_TAG nodes.
func (mod *Module) irregularityDetails() map[string]IrregularityInfo {
	details := maps.Clone(IrregularityDetails)
	tag, ok := mod.markerTag()
	if !ok {
		return details
	}
	info := details[IrregularityNoReasonTag]
	info.RemediationSteps = []RemediationStep{{
		Label:    "Add automation tag",
		Template: fmt.Sprintf(`slurm.add_tag_to_drain_reason("{{.Hostname}}", %q, %q)`, tag, automationMarkerMessage),
	}}
	details[IrregularityNoReasonTag] = info
	return details
}
