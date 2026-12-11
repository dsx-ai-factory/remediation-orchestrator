// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/workflow"
)

// ModuleConfig configures the agent workflows.
//
//moduleforms:title Agent
//moduleforms:summary LLM agent workflows that pick and run tools to resolve a node
type ModuleConfig struct {
	// DefaultCapability is the llm capability agent requests use. The
	// default is standard.
	DefaultCapability string `toml:"default_capability"`
	// DefaultModel is the model agent requests try first. Leave it blank to
	// use the capability's model ladder.
	DefaultModel string `toml:"default_model"`

	// MaxIterations caps the reasoning iterations of one agent run. The
	// default is 20 and the most is 50.
	MaxIterations int `toml:"max_iterations"`

	// RequireApproval makes an agent wait for an operator to approve a tool
	// call. A registered tool still runs without approval unless it is marked
	// approval_required, which is off by default.
	RequireApproval bool `toml:"require_approval"`

	// WorkflowTimeout is how long one agent run may take, as a duration such
	// as 4h. The default is 4h.
	WorkflowTimeout time.Duration `toml:"workflow_timeout"`

	// ApprovalTimeout bounds how long a tool call waits for a person, as a
	// duration such as 30m. Zero keeps the wait open until the workflow itself
	// times out.
	ApprovalTimeout time.Duration `toml:"approval_timeout"`

	// PolicyDataFile is the path of the policy engine's data document: a JSON
	// object loaded as OPA's data root (for example
	// /etc/config/agent-policy/data.json; the default rules read the operator's
	// permissions under "agent"). The default policy is compiled into the binary
	// (package agentpolicy) and needs no document: empty means the rules run on
	// an empty one. The file is re-read whenever it changes.
	//
	// The policy is consulted when this file or PolicyRulesDir is set, or when
	// PolicyFirst is on (policyOn). A tool call is then put to the policy before
	// it executes and runs only on an explicit allow, in two cases: a call that
	// required approval is evaluated after the approval, and, with
	// RequireApproval off, a call of a tool marked approval_required is
	// evaluated with no approval in its input, which the default rules refuse
	// unless a permission covers the call. With none of the three there is no
	// policy consult.
	//
	// The policy settings (this one, PolicyRulesDir, PolicyTimeout, PolicyQuery
	// and PolicyFirst) are not on the onboarding form: they name files that the
	// deployment mounts, or change who is asked about a call, so whoever runs
	// the deployment sets them in the configuration file.
	PolicyDataFile string `toml:"policy_data_file" form:"-"`

	// PolicyRulesDir, when set, is a directory of .rego files the policy engine
	// loads instead of the rules compiled into the binary (for example a
	// ConfigMap mounted at /etc/config/agent-policy/rules). The directory
	// replaces the embedded rules as a whole and is re-read whenever a file in
	// it changes; a directory without rules, or rules that do not compile,
	// refuses every reviewed call until fixed. Empty keeps the embedded rules.
	PolicyRulesDir string `toml:"policy_rules_dir" form:"-"`

	// PolicyTimeout bounds one policy call; the default is five seconds. The
	// most is 20 seconds, the time one attempt of the policy activity may run: a
	// larger value could not take effect and is rejected at start.
	PolicyTimeout time.Duration `toml:"policy_timeout" form:"-"`

	// PolicyQuery names the decision document the engine evaluates, for a
	// deployment whose own rules (PolicyRulesDir) decide in another package.
	// Empty means the default policy's decision, "data.maestro.agent.decision".
	PolicyQuery string `toml:"policy_query" form:"-"`

	// PolicyFirst asks the policy about a marked tool call before any person is
	// asked. A policy that answers allow lets the call run without a question, a
	// refusal ends it without one, and every other answer goes on to the approval
	// wait as before. It needs a policy whose decision carries an answer; with
	// the switch off, or with rules that give no answer, the order is unchanged.
	//
	// It is also the switch for remembered approvals, and it needs no other
	// policy setting: with the default rules and no data document a question
	// offers the person the one call, the rest of the run, the workflow on the
	// call's cluster, or the cluster, and a remembered approval covers the next
	// matching call. One item in the data document (PolicyDataFile) lets a tool
	// run without a question at all.
	//
	// Unset, it follows RequireApproval (WithDefaults): a deployment that asks a
	// person about marked calls offers the choices with no second switch, and a
	// deployment that leaves approval off makes no policy call. Set it to false
	// to keep approval per call without the policy and without remembered
	// approvals. Set it to true to put marked calls to the policy with
	// RequireApproval off, where only a permission lets one run.
	PolicyFirst *bool `toml:"policy_first" form:"-"`

	// ApprovalNotify is a Slack channel or user id that receives a message when
	// a tool call starts waiting for approval, when that wait ends, when the
	// policy engine refuses the call, and when the run ends. It needs the slack
	// module; empty disables notifications. A failed post never fails the run.
	ApprovalNotify string `toml:"approval_notify"`
}

// Dependencies lets onboarding reject an agent table without llm, which
// every agent run calls. metrics, which it also needs, loads on its own.
func (ModuleConfig) Dependencies() []string {
	return []string{"llm"}
}

const (
	defaultMaxIterations = 20
	maxIterationsLimit   = 50

	// policyActivityStartToClose is how long one attempt of the evaluate_policy
	// activity may run. The policy call inside it is bounded by PolicyTimeout,
	// which therefore cannot be longer.
	policyActivityStartToClose = 20 * time.Second
)

// Validate rejects settings that cannot work as written, so that a deployment
// learns of them at start and not at the first refused call.
func (c ModuleConfig) Validate() error {
	if c.PolicyTimeout > policyActivityStartToClose {
		return fmt.Errorf("policy_timeout is %s; the most is %s, the time one attempt of the policy activity may run", c.PolicyTimeout, policyActivityStartToClose)
	}
	return nil
}

func (c ModuleConfig) WithDefaults() ModuleConfig {
	if c.DefaultCapability == "" {
		c.DefaultCapability = "standard"
	}

	if c.MaxIterations <= 0 {
		c.MaxIterations = defaultMaxIterations
	}

	if c.MaxIterations > maxIterationsLimit {
		c.MaxIterations = maxIterationsLimit
	}

	if c.WorkflowTimeout <= 0 {
		c.WorkflowTimeout = 4 * time.Hour
	}

	if c.PolicyTimeout <= 0 {
		c.PolicyTimeout = 5 * time.Second
	}

	if c.PolicyFirst == nil {
		first := c.RequireApproval
		c.PolicyFirst = &first
	}

	return c
}

// policyFirst reports whether the policy is asked before any person. The
// switch is a pointer so that an unset one can follow RequireApproval, which
// WithDefaults does; a configuration that did not pass through it reads an
// unset switch as off.
func (c ModuleConfig) policyFirst() bool {
	return c.PolicyFirst != nil && *c.PolicyFirst
}

func (c *ModuleConfig) GetMaxIterations(ctx workflow.Context) (int, error) {
	var maxIterations int
	encoded := workflow.SideEffect(ctx, func(ctx workflow.Context) interface{} {
		return c.MaxIterations
	})
	err := encoded.Get(&maxIterations)
	if err != nil {
		return 0, fmt.Errorf("failed to get maxIterations from SideEffect: %w", err)
	}

	return maxIterations, nil
}

func (c *ModuleConfig) GetRequireApproval(ctx workflow.Context) (bool, error) {
	var requireApproval bool
	encoded := workflow.SideEffect(ctx, func(ctx workflow.Context) interface{} {
		return c.RequireApproval
	})
	err := encoded.Get(&requireApproval)
	if err != nil {
		return false, fmt.Errorf("failed to get requireApproval from SideEffect: %w", err)
	}

	return requireApproval, nil
}

func (c *ModuleConfig) GetWorkflowTimeout(ctx workflow.Context) time.Duration {
	var workflowTimeout time.Duration
	encoded := workflow.SideEffect(ctx, func(ctx workflow.Context) any {
		return c.WorkflowTimeout
	})
	_ = encoded.Get(&workflowTimeout)
	return workflowTimeout
}

// approvalPolicySettings is the subset of the configuration the workflow reads
// through one side effect, so a configuration change cannot split a replay.
type approvalPolicySettings struct {
	ApprovalTimeout time.Duration `json:"approval_timeout"`
	PolicyDataFile  string        `json:"policy_data_file"`
	PolicyRulesDir  string        `json:"policy_rules_dir,omitempty"`
	PolicyTimeout   time.Duration `json:"policy_timeout"`
	ApprovalNotify  string        `json:"approval_notify"`
	PolicyQuery     string        `json:"policy_query,omitempty"`
	PolicyFirst     bool          `json:"policy_first,omitempty"`
}

// policyOn reports whether tool calls are put to the policy engine: when any
// of the settings that name a policy is present. The data document is optional
// (the default rules run on an empty one), so PolicyFirst alone, or a rules
// directory alone, turns the policy on. With none of the three the run makes
// no policy call at all.
func (s approvalPolicySettings) policyOn() bool {
	return s.PolicyFirst || s.PolicyDataFile != "" || s.PolicyRulesDir != ""
}

func (c *ModuleConfig) GetApprovalPolicySettings(ctx workflow.Context) (approvalPolicySettings, error) {
	var settings approvalPolicySettings
	encoded := workflow.SideEffect(ctx, func(ctx workflow.Context) any {
		return approvalPolicySettings{ApprovalTimeout: c.ApprovalTimeout, PolicyDataFile: c.PolicyDataFile, PolicyRulesDir: c.PolicyRulesDir, PolicyTimeout: c.PolicyTimeout, ApprovalNotify: c.ApprovalNotify, PolicyQuery: c.PolicyQuery, PolicyFirst: c.policyFirst()}
	})
	if err := encoded.Get(&settings); err != nil {
		return settings, fmt.Errorf("failed to get approval and policy settings from SideEffect: %w", err)
	}
	return settings, nil
}
