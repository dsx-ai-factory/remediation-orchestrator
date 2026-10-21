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
	"regexp"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
)

// Rule is regular expression that runs over the Slurm properties of a node to produce a determination.
type Rule struct {
	raw              string
	property         string
	operator         string
	re               *regexp.Regexp
	subdetermination string
}

// ParseRule parses the string representation of a rule. Examples:
//
//	partition !~ interactive => NOT_GPU
//	reservation =~ demo_provider_.+ => CSPU
//	reason !~ [A] => FAILED
//	state =~ ALLOCATED|MIXED => FAILED
//	hostname =~ cpu-.+ => NOT_GPU
//
// The expression supports these properties: partition, reservation, reason, state, hostname.
// The operator is either =~ to check for a regular expression, or !~ to check nagation of a regular expression.
// The determination is the result of a rule that evaluates to true.
// If the Slurm data is an array with multiple values, they are evaluated separately against the rule.
// For the =~ operator, at least one value must match. For the !~ operator, none should match.
func ParseRule(raw string) (*Rule, error) {
	re := regexp.MustCompile(`^(partition|reservation|reason|state|hostname)\s*(=~|!~)\s*(.+[^\s])\s*=>\s*([A-Z_]*)\s*$`)
	matches := re.FindStringSubmatch(raw)
	if len(matches) != 5 {
		return nil, fmt.Errorf("invalid rule: %s", raw)
	}
	exp, err := regexp.Compile(matches[3])
	if err != nil {
		return nil, fmt.Errorf("invalid regexp in rule: %s", raw)
	}
	return &Rule{
		property:         matches[1],
		operator:         matches[2],
		re:               exp,
		subdetermination: matches[4],
	}, nil
}

// Evaluate the rule against the node, returning the subdetermination if it evaluated to true.
func (r *Rule) Evaluate(node *slurm.Node) (string, bool) {
	var vals []string
	switch r.property {
	case "partition":
		vals = node.Partitions
	case "reservation":
		vals = node.ActiveReservations
	case "state":
		vals = node.ScontrolState
	case "reason":
		vals = []string{node.Reason}
	case "hostname":
		vals = []string{node.NodeID}
	}
	if len(vals) == 0 {
		// If the node has no reservations, we want to be able to match against the empty string
		vals = []string{""}
	}
	if r.operator == "=~" {
		// At least one should match
		for _, val := range vals {
			if r.re.MatchString(val) {
				return r.subdetermination, true
			}
		}
		return "", false
	}
	if r.operator == "!~" {
		// None should match
		for _, val := range vals {
			if r.re.MatchString(val) {
				return "", false
			}
		}
		return r.subdetermination, true
	}
	return "", false
}

// Ruleset is an ordered list of rules.
type Ruleset []*Rule

// Evaluate the ruleset against the node. The first rule that applies is returned.
func (rr Ruleset) Evaluate(node *slurm.Node) (string, bool) {
	for _, r := range rr {
		if d, ok := r.Evaluate(node); ok {
			return d, true
		}
	}
	return "", false
}

// ParseRuleset interprets each line of the raw input as a rule and parses it to return a set of rules.
func ParseRuleset(raw []string) (Ruleset, error) {
	result := []*Rule{}
	for i := range raw {
		raw[i] = strings.TrimSpace(raw[i])
		if raw[i] == "" {
			continue
		}
		r, err := ParseRule(raw[i])
		if err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return Ruleset(result), nil
}
