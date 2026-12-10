// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package policy_test runs the tests of the cdc-ops policy rules where the Go
// tests run. The rules are not compiled into the binary: a deployment loads
// this directory through the agent module's policy_rules_dir, with
// policy_query = "data.maestro.cdc.decision" and its own data document as
// policy_data_file. The tests here cover both halves: the rules' own unit tests
// (cdc_test.rego), and the engine loading the directory with those settings.
package policy_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-policy-agent/opa/v1/ast"
	"github.com/open-policy-agent/opa/v1/storage/inmem"
	"github.com/open-policy-agent/opa/v1/tester"

	"github.com/dsx-ai-factory/remediation-orchestrator/agentpolicy"
)

const (
	// query is the decision the rules give: the value of policy_query.
	query = "data.maestro.cdc.decision"
	// rulesDir is this directory, as policy_rules_dir names it. The engine reads
	// the .rego files directly in it and skips cdc_test.rego and everything that
	// is not a .rego file, so the directory is loaded as it is checked in.
	rulesDir = "."
	// dataFile is the example data document, as policy_data_file names it.
	dataFile = "data.json"
)

// TestRegoRuleTests runs the rules' own unit tests (cdc_test.rego) in process,
// against cdc.rego and the example data document as the data root, so they run
// wherever the Go tests run and need no opa binary. It is what `opa test` does
// on this directory.
func TestRegoRuleTests(t *testing.T) {
	modules := map[string]*ast.Module{}
	for _, name := range []string{"cdc.rego", "cdc_test.rego"} {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		module, err := ast.ParseModule(name, string(src))
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		modules[name] = module
	}
	raw, err := os.ReadFile(dataFile)
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]any
	if err = json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("parse %s: %v", dataFile, err)
	}
	ctx := context.Background()
	store := inmem.NewFromObject(data)
	txn, err := store.NewTransaction(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Abort(ctx, txn)
	results, err := tester.NewRunner().SetStore(store).SetModules(modules).RunTests(ctx, txn)
	if err != nil {
		t.Fatalf("run the rule tests: %v", err)
	}
	passed := 0
	for result := range results {
		switch {
		case result.Error != nil:
			t.Errorf("%s: %v", result.Name, result.Error)
		case result.Fail:
			t.Errorf("%s failed", result.Name)
		case !result.Skip:
			passed++
		}
	}
	// A parse or load mistake must not read as a pass with tests missing. The
	// runner reports one result for every rule it runs as a test (a test with
	// several clauses is one result per clause), so the passed results must be
	// as many as the test rules the parsed modules declare.
	declared := 0
	for _, module := range modules {
		for _, rule := range module.Rules {
			if isTestRule(rule) {
				declared++
			}
		}
	}
	if declared == 0 || passed != declared {
		t.Errorf("%d rule tests passed; the parsed modules declare %d", passed, declared)
	}
	t.Logf("%d of %d rule tests passed", passed, declared)
}

// isTestRule reports whether the OPA test runner runs a rule as a test. The
// first part of the rule's reference that starts with test_ or todo_test_
// decides: the runner runs a test_ rule and skips a todo_test_ rule.
func isTestRule(rule *ast.Rule) bool {
	for _, term := range rule.Head.Ref().GroundPrefix() {
		var part string
		switch v := term.Value.(type) {
		case ast.Var:
			part = string(v)
		case ast.String:
			part = string(v)
		}
		if strings.HasPrefix(part, tester.SkipTestPrefix) {
			return false
		}
		if strings.HasPrefix(part, tester.TestPrefix) {
			return true
		}
	}
	return false
}

// firstInput is the input the agent module builds when it asks the policy
// before any person (policy_first): the call and the run it belongs to, no
// approval. The call is the approval smoke's marker tool on the test rig of
// the example document.
func firstInput(now time.Time) map[string]any {
	return map[string]any{
		"tenant":    "default",
		"tool":      "mark",
		"code_hash": "sha256:feed",
		"params":    map[string]any{"env": "test-rig"},
		"now":       now.Format(time.RFC3339),
		"workflow":  "cdc_probe.star/cdc_probe_gate",
		"run_scope": map[string]any{"workflow_id": "wf-1", "run_id": "run-1"},
	}
}

// approvedInput is the input the agent module builds after a person approved
// the call: the same document with the recorded approval, by a permitted
// approver, for this code, not yet expired.
func approvedInput(now time.Time) map[string]any {
	in := firstInput(now)
	in["approval"] = map[string]any{
		"approver":    "anonymous",
		"approved_at": now.Add(-time.Minute).Format(time.RFC3339),
		"code_hash":   "sha256:feed",
		"expires_at":  now.Add(10 * time.Minute).Format(time.RFC3339),
	}
	return in
}

// TestEngineLoadsTheRuleSet loads the rules the way a deployment does: the
// engine of the agent module, this directory as its rules directory, the
// decision of package maestro.cdc as its query and the example document as its
// data file. It then puts both of the module's consults to it: the one after
// an approval (allow, and two refusals) and the one before any person (ask, a
// remembered approval, and a refusal nobody is asked about).
func TestEngineLoadsTheRuleSet(t *testing.T) {
	ctx := context.Background()
	e, err := agentpolicy.NewEngine(query, dataFile, agentpolicy.WithRulesDir(rulesDir))
	if err != nil {
		t.Fatal(err)
	}
	rev, err := e.Check(ctx)
	if err != nil || !strings.HasPrefix(rev, "policy:") || !strings.Contains(rev, " data:") {
		t.Fatalf("Check: %q, %v", rev, err)
	}
	// The directory replaces the compiled-in default as a whole, so the revision
	// names other sources than the default's.
	if strings.HasPrefix(rev, "policy:"+agentpolicy.SourceRevision()+" ") {
		t.Fatalf("the revision %q names the compiled-in rules, not the directory's", rev)
	}

	d, err := e.Decide(ctx, map[string]any{})
	if err != nil || d.Allow || !slices.Contains(d.DenyReasons, "required field missing: tool") {
		t.Fatalf("an empty input must be refused with reasons, got %+v, %v", d, err)
	}

	now := time.Now().UTC()

	// After the approval.
	d, err = e.Decide(ctx, approvedInput(now))
	if err != nil || !d.Allow || d.Answer != "allow" || len(d.DenyReasons) != 0 {
		t.Fatalf("the approved marker call on the test rig must be allowed, got %+v, %v", d, err)
	}
	if d.DecisionID == "" || d.Revision != rev {
		t.Fatalf("the decision must carry an id and the revision %q, got %+v", rev, d)
	}

	expired := approvedInput(now)
	approval, _ := expired["approval"].(map[string]any)
	approval["expires_at"] = now.Add(-time.Second).Format(time.RFC3339)
	d, err = e.Decide(ctx, expired)
	if err != nil || d.Allow || d.Answer != "refuse" || !slices.Contains(d.DenyReasons, "approval expired") {
		t.Fatalf("an expired approval must be refused, got %+v, %v", d, err)
	}

	other := approvedInput(now)
	other["tool"] = "drop_everything"
	d, err = e.Decide(ctx, other)
	if err != nil || d.Allow || d.Answer != "refuse" || !slices.Contains(d.DenyReasons, "tool is not a reviewed cdc operation") {
		t.Fatalf("a tool outside the reviewed list must be refused, got %+v, %v", d, err)
	}

	// Before any person: the test rig of the example document remembers
	// approvals, so the question offers every choice, and the marker tool's
	// remembered approval lives one hour.
	d, err = e.Decide(ctx, firstInput(now))
	if err != nil || d.Allow || d.Answer != "ask" {
		t.Fatalf("a call nobody approved yet must be put to a person, got %+v, %v", d, err)
	}
	if !slices.Equal(d.Offer, []string{"once", "run", "workflow", "cluster"}) || d.Cluster != "test-rig" || d.MaxTTLHours != 1 {
		t.Fatalf("the question must offer every choice for the test rig with a life of one hour, got %+v", d)
	}

	remembered := firstInput(now)
	remembered["grants"] = []any{map[string]any{
		"id":              "7",
		"scope":           "workflow",
		"tool":            "mark",
		"cluster":         "test-rig",
		"workflow":        "cdc_probe.star/cdc_probe_gate",
		"run_workflow_id": "wf-0",
		"run_run_id":      "run-0",
		"code_hash":       "sha256:feed",
		"granted_by":      "operator",
		"granted_at":      now.Add(-time.Minute).Format(time.RFC3339),
		"expires_at":      now.Add(30 * time.Minute).Format(time.RFC3339),
	}}
	d, err = e.Decide(ctx, remembered)
	if err != nil || !d.Allow || d.Answer != "allow" {
		t.Fatalf("a call a remembered approval covers must be allowed, got %+v, %v", d, err)
	}
	if d.GrantLayer != "remembered" || d.GrantID != "7" || d.GrantScope != "workflow" || d.GrantedBy != "operator" {
		t.Fatalf("the decision must name the remembered approval it ran on, got %+v", d)
	}

	// A repair without a repairable record in the run's facts is refused
	// whatever a person says, so nobody is asked: the reasons are the hard
	// refusals alone.
	repair := firstInput(now)
	repair["tool"] = "start_repair"
	d, err = e.Decide(ctx, repair)
	if err != nil || d.Allow || d.Answer != "refuse" || slices.Contains(d.DenyReasons, "no approval") {
		t.Fatalf("a repair without a repairable record must be refused before anybody is asked, got %+v, %v", d, err)
	}
	if !slices.Contains(d.DenyReasons, "start_repair without a repairable record in the facts (stopped_run_present or repair_pending)") {
		t.Fatalf("the refusal must name the missing fact, got %+v", d)
	}
}

// TestEngineLoadsARuleADeploymentAdds covers a rule a deployment adds to the
// rule set: a second file in package maestro.cdc beside its copy of cdc.rego.
// A rule that file adds to hard_deny refuses the call the example document
// otherwise allows, asked first and after an approval.
func TestEngineLoadsARuleADeploymentAdds(t *testing.T) {
	ctx := context.Background()
	rules := t.TempDir()
	src, err := os.ReadFile("cdc.rego")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(rules, "cdc.rego"), src, 0o600); err != nil {
		t.Fatal(err)
	}
	extra := "package maestro.cdc\n\nimport rego.v1\n\nhard_deny contains \"mark is refused on this deployment\" if input.tool == \"mark\"\n"
	if err = os.WriteFile(filepath.Join(rules, "extra.rego"), []byte(extra), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := agentpolicy.NewEngine(query, dataFile, agentpolicy.WithRulesDir(rules))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for name, input := range map[string]map[string]any{"asked first": firstInput(now), "after the approval": approvedInput(now)} {
		d, derr := e.Decide(ctx, input)
		if derr != nil || d.Allow || d.Answer != "refuse" || !slices.Contains(d.DenyReasons, "mark is refused on this deployment") {
			t.Fatalf("%s: the added rule must refuse the call, got %+v, %v", name, d, derr)
		}
	}
}
