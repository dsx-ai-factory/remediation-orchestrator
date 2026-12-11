// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agentpolicy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const query = "data.maestro.agent.decision"

// permitMark is a data document with one permission: every workflow may call
// mark on every cluster without a question.
const permitMark = `{"agent":{"permissions":[{"tool":"mark","workflow":"*","cluster":"*"}]}}`

// approvedInput is a complete input for a call that waited: a marked tool,
// approved by a person for this code, not yet expired.
func approvedInput(now time.Time) map[string]any {
	in := firstInput(now)
	in["approval"] = map[string]any{
		"approver":    "operator",
		"approved_at": now.Add(-time.Minute).Format(time.RFC3339),
		"code_hash":   "sha256:feed",
		"expires_at":  now.Add(10 * time.Minute).Format(time.RFC3339),
	}
	return in
}

// firstInput is the same call before any person was asked: no approval.
func firstInput(now time.Time) map[string]any {
	return map[string]any{
		"tenant":    "default",
		"tool":      "mark",
		"code_hash": "sha256:feed",
		"params":    map[string]any{"cluster": "test-rig"},
		"workflow":  "marks",
		"now":       now.Format(time.RFC3339),
	}
}

// writeData writes a data document into a new directory and returns its path.
func writeData(t *testing.T, doc string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "data.json")
	if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestEmbeddedSources(t *testing.T) {
	mods := Modules()
	if _, ok := mods["agent/agent.rego"]; !ok || len(mods) != 1 {
		t.Fatalf("expected exactly agent/agent.rego to be embedded, got %v", mods)
	}
	for name := range mods {
		if strings.HasSuffix(name, "_test.rego") {
			t.Fatalf("test file %s must not ship in the binary", name)
		}
	}
	rev := SourceRevision()
	if len(rev) != 12 || rev != SourceRevision() {
		t.Fatalf("source revision must be a stable 12-character hash, got %q", rev)
	}
}

// The embedded default needs no data document: with no file at all it allows an
// approved call, refuses an empty input, and asks about a call nobody approved,
// through the real compiled policy.
func TestEngineWithoutADataFile(t *testing.T) {
	ctx := context.Background()
	e, err := NewEngine(query, "")
	if err != nil || e.DataFile() != "" {
		t.Fatalf("an engine needs no data file: %v", err)
	}
	rev, err := e.Check(ctx)
	if err != nil || !strings.HasPrefix(rev, "policy:"+SourceRevision()+" data:") {
		t.Fatalf("Check: %q, %v", rev, err)
	}

	d, err := e.Decide(ctx, map[string]any{})
	if err != nil || d.Allow || !slices.Contains(d.DenyReasons, "required field missing: tool") {
		t.Fatalf("empty input must be denied with reasons, got %+v, %v", d, err)
	}

	now := time.Now().UTC()
	d, err = e.Decide(ctx, approvedInput(now))
	if err != nil || !d.Allow || len(d.DenyReasons) != 0 {
		t.Fatalf("the approved call must be allowed, got %+v, %v", d, err)
	}
	if d.DecisionID == "" || d.Revision != rev {
		t.Fatalf("decision must carry an id and the revision %q, got %+v", rev, d)
	}

	expired := approvedInput(now)
	expired["approval"].(map[string]any)["expires_at"] = now.Add(-time.Second).Format(time.RFC3339)
	d, err = e.Decide(ctx, expired)
	if err != nil || d.Allow || !slices.Contains(d.DenyReasons, "approval expired") {
		t.Fatalf("an expired approval must be denied, got %+v, %v", d, err)
	}

	// The default names no tool: any approved call is allowed.
	other := approvedInput(now)
	other["tool"] = "anything_else"
	d, err = e.Decide(ctx, other)
	if err != nil || !d.Allow {
		t.Fatalf("the default knows no tool by name, got %+v, %v", d, err)
	}

	// Asked before any person, it asks, and offers every choice for a call
	// that names its cluster.
	d, err = e.Decide(ctx, firstInput(now))
	if err != nil || d.Allow || d.Answer != "ask" || !slices.Equal(d.Offer, []string{"once", "run", "workflow", "cluster"}) || d.Cluster != "test-rig" || d.MaxTTLHours != 24 {
		t.Fatalf("a call nobody approved is a question with every choice, got %+v, %v", d, err)
	}
}

// One item in the data document lets a call run without a question, and the
// decision names the item.
func TestEnginePermission(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	e, err := NewEngine(query, writeData(t, permitMark))
	if err != nil {
		t.Fatal(err)
	}
	d, err := e.Decide(ctx, firstInput(now))
	if err != nil || !d.Allow || d.Answer != "allow" || d.GrantLayer != "permission" || d.GrantID != "0" || d.GrantScope != "tool mark, workflow *, cluster *" {
		t.Fatalf("the permission must let the call run and be named, got %+v, %v", d, err)
	}
	other := firstInput(now)
	other["tool"] = "anything_else"
	d, err = e.Decide(ctx, other)
	if err != nil || d.Allow || d.Answer != "ask" {
		t.Fatalf("a permission names its tool: another tool is a question, got %+v, %v", d, err)
	}
}

func TestEngineFailsClosed(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	if _, err := NewEngine("", "x.json"); err == nil {
		t.Fatal("an empty query must be an error")
	}
	missing, err := NewEngine(query, filepath.Join(dir, "missing.json"))
	if err != nil {
		t.Fatalf("a missing file is allowed at construction: %v", err)
	}
	if _, err = missing.Check(ctx); err == nil {
		t.Fatal("Check must report the missing file")
	}
	if _, err = missing.Decide(ctx, approvedInput(time.Now())); err == nil {
		t.Fatal("a missing data file must be an error at decision time")
	}

	bad := filepath.Join(dir, "bad.json")
	if err = os.WriteFile(bad, []byte(`["not", "an", "object"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	e, _ := NewEngine(query, bad)
	if _, err = e.Decide(ctx, approvedInput(time.Now())); err == nil {
		t.Fatal("a document that is not an object must be an error")
	}

	// JSON null decodes without an error; it must be reported, not passed on to the store.
	null := filepath.Join(dir, "null.json")
	if err = os.WriteFile(null, []byte("null\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e, _ = NewEngine(query, null)
	if _, err = e.Check(ctx); err == nil || !strings.Contains(err.Error(), "is not a JSON object") {
		t.Fatalf("Check must report a document that is null, got %v", err)
	}
	if _, err = e.Decide(ctx, approvedInput(time.Now())); err == nil {
		t.Fatal("a document that is null must be an error")
	}

	empty := filepath.Join(dir, "empty.json")
	if err = os.WriteFile(empty, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	e, _ = NewEngine(query, empty)
	d, err := e.Decide(ctx, firstInput(time.Now()))
	if err != nil || d.Allow || d.Answer != "ask" {
		t.Fatalf("an empty document is the default, and the default asks, got %+v, %v", d, err)
	}

	// A document whose part for the policy has the wrong shape refuses every
	// call, an approved one included: it must never read as nothing to say.
	for _, doc := range []string{`{"agent":[]}`, `{"agent":{"permissions":{"tool":"mark"}}}`, `{"agent":{"permissions":[{"tool":"mark"}]}}`} {
		e, _ = NewEngine(query, writeData(t, doc))
		for _, in := range []map[string]any{firstInput(time.Now()), approvedInput(time.Now())} {
			d, err = e.Decide(ctx, in)
			if err != nil || d.Allow || d.Answer != "refuse" || len(d.DenyReasons) != 1 || !strings.HasPrefix(d.DenyReasons[0], "policy data malformed: ") {
				t.Fatalf("the malformed document %s must refuse, got %+v, %v", doc, d, err)
			}
		}
	}

	nothing, err := NewEngine("data.maestro.nothing.decision", empty)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = nothing.Decide(ctx, approvedInput(time.Now())); !errors.Is(err, ErrNoDecision) {
		t.Fatalf("an undefined query must be ErrNoDecision, got %v", err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	e, _ = NewEngine(query, "")
	if _, err = e.Decide(cancelled, approvedInput(time.Now())); err == nil {
		t.Fatal("a cancelled context must be an error")
	}
}

// expiringContext reports no error the first time it is asked and a passed
// deadline from then on, and its Done channel never closes, so the evaluator's
// watcher never sees the end: the context of a caller whose deadline passes
// while a decision is being made.
type expiringContext struct {
	context.Context
	asked atomic.Int32
}

func (c *expiringContext) Err() error {
	if c.asked.Add(1) == 1 {
		return nil
	}
	return context.DeadlineExceeded
}

func TestDecideReturnsNoDecisionOnceTheContextEnded(t *testing.T) {
	e, err := NewEngine(query, "")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	d, err := e.Decide(context.Background(), approvedInput(now))
	if err != nil || !d.Allow {
		t.Fatalf("within its context the call is allowed, got %+v, %v", d, err)
	}
	d, err = e.Decide(&expiringContext{Context: context.Background()}, approvedInput(now))
	if d != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a context that ended during the evaluation must be an error and no decision, got %+v, %v", d, err)
	}
}

// A decision whose answer and allow field disagree is no decision: a rules
// directory that answers allow without allowing must not let a caller that reads
// the answer run a call, on a remembered approval or otherwise.
func TestDecideRefusesADecisionThatContradictsItself(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name     string
		decision string
		wantErr  bool
		allow    bool
	}{
		{name: "answer allow without allow", decision: `{"allow": false, "answer": "allow", "grant": {"layer": "remembered", "id": "7"}}`, wantErr: true},
		{name: "answer allow with no allow field", decision: `{"answer": "allow"}`, wantErr: true},
		{name: "allow with the answer ask", decision: `{"allow": true, "answer": "ask"}`, wantErr: true},
		{name: "allow with the answer refuse", decision: `{"allow": true, "answer": "refuse"}`, wantErr: true},
		{name: "answer allow and allow", decision: `{"allow": true, "answer": "allow", "grant": {"layer": "remembered", "id": "7"}}`, allow: true},
		{name: "answer ask without allow", decision: `{"allow": false, "answer": "ask"}`},
		{name: "allow and no answer", decision: `{"allow": true}`, allow: true},
		{name: "deny and no answer", decision: `{"allow": false}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rules := t.TempDir()
			src := "package maestro.agent\n\ndecision := " + tc.decision + "\n"
			if err := os.WriteFile(filepath.Join(rules, "agent.rego"), []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}
			e, err := NewEngine(query, "", WithRulesDir(rules))
			if err != nil {
				t.Fatal(err)
			}
			d, err := e.Decide(ctx, map[string]any{})
			if tc.wantErr {
				if d != nil || !errors.Is(err, ErrNoDecision) {
					t.Fatalf("a contradictory decision must be ErrNoDecision and no decision, got %+v, %v", d, err)
				}
				return
			}
			if err != nil || d.Allow != tc.allow {
				t.Fatalf("a consistent decision is returned as it is, got %+v, %v; want allow=%t", d, err, tc.allow)
			}
		})
	}
}

// A replaced data file is read at the next decision without a restart.
func TestEngineReloadsChangedData(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "data.json")
	before := `{"agent":{"permissions":[]}}`
	after := permitMark
	if err := os.WriteFile(file, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := NewEngine(query, file)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	d, err := e.Decide(ctx, firstInput(now))
	if err != nil || d.Allow {
		t.Fatalf("before the change no permission covers the tool, got %+v, %v", d, err)
	}
	first := d.Revision
	if err = os.WriteFile(file, []byte(after), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err = e.Decide(ctx, firstInput(now))
	if err != nil || !d.Allow {
		t.Fatalf("after the change the permission covers the tool, got %+v, %v", d, err)
	}
	if d.Revision == first {
		t.Fatal("the data revision must change with the document")
	}
}

// rewriteKeepingStamp replaces a file's content and puts its modification time
// back. It fails the test unless the file then has the size and the
// modification time it had before, so only the content shows the rewrite.
func rewriteKeepingStamp(t *testing.T, file, content string) {
	t.Helper()
	before, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chtimes(file, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("the rewrite of %s must keep size and modification time: %d bytes at %s before, %d bytes at %s after",
			file, before.Size(), before.ModTime(), after.Size(), after.ModTime())
	}
}

// A rewrite that keeps a file's size and modification time is in force at the
// next decision all the same: the engine compares content.
func TestEngineReloadsRewriteOfSameSizeAndTime(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	t.Run("data file", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "data.json")
		before := strings.Replace(permitMark, `"mark"`, `"marc"`, 1)
		after := permitMark
		if err := os.WriteFile(file, []byte(before), 0o600); err != nil {
			t.Fatal(err)
		}
		e, err := NewEngine(query, file)
		if err != nil {
			t.Fatal(err)
		}
		d, err := e.Decide(ctx, firstInput(now))
		if err != nil || d.Allow {
			t.Fatalf("before the rewrite the permission names another tool, got %+v, %v", d, err)
		}
		first := d.Revision
		rewriteKeepingStamp(t, file, after)
		d, err = e.Decide(ctx, firstInput(now))
		if err != nil || !d.Allow {
			t.Fatalf("after the rewrite the permission names the tool, got %+v, %v", d, err)
		}
		if d.Revision == first {
			t.Fatal("the data revision must change with the document")
		}
	})

	t.Run("rule file", func(t *testing.T) {
		rules := t.TempDir()
		for name, src := range Modules() {
			if err := os.WriteFile(filepath.Join(rules, filepath.Base(name)), []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		override := filepath.Join(rules, "override.rego")
		before := "package maestro.agent\n\ndeny_reason contains \"override: mark is refused here\" if input.tool == \"mark\"\n"
		after := strings.Replace(before, `input.tool == "mark"`, `input.tool == "marc"`, 1)
		if err := os.WriteFile(override, []byte(before), 0o600); err != nil {
			t.Fatal(err)
		}
		e, err := NewEngine(query, "", WithRulesDir(rules))
		if err != nil {
			t.Fatal(err)
		}
		d, err := e.Decide(ctx, approvedInput(now))
		if err != nil || d.Allow || !slices.Contains(d.DenyReasons, "override: mark is refused here") {
			t.Fatalf("before the rewrite the override refuses the tool, got %+v, %v", d, err)
		}
		first := d.Revision
		rewriteKeepingStamp(t, override, after)
		d, err = e.Decide(ctx, approvedInput(now))
		if err != nil || !d.Allow {
			t.Fatalf("after the rewrite the override names another tool, got %+v, %v", d, err)
		}
		if d.Revision == first {
			t.Fatal("the policy revision must change with the rule file")
		}
	})
}

func TestEngineRulesDirectory(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	dir := t.TempDir()
	rules := filepath.Join(dir, "rules")
	if err := os.MkdirAll(rules, 0o700); err != nil {
		t.Fatal(err)
	}

	embedded, err := NewEngine(query, "")
	if err != nil {
		t.Fatal(err)
	}
	want, err := embedded.Decide(ctx, approvedInput(now))
	if err != nil || !want.Allow {
		t.Fatalf("embedded: %+v, %v", want, err)
	}

	// An empty directory is a misconfiguration, not an empty policy.
	e, err := NewEngine(query, "", WithRulesDir(rules))
	if err != nil || e.RulesDir() != rules || e.RulesSource() != rules {
		t.Fatalf("NewEngine with a rules directory: %v", err)
	}
	if _, err = e.Check(ctx); err == nil {
		t.Fatal("a directory without .rego files must be an error")
	}
	if err = os.WriteFile(filepath.Join(rules, "only_test.rego"), []byte("package maestro.agent\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Decide(ctx, approvedInput(now)); err == nil {
		t.Fatal("test files do not count as rules")
	}

	// The embedded files copied into the directory decide the same way and
	// carry the same policy hash: the revision names the content, not the place.
	for name, src := range Modules() {
		if err = os.WriteFile(filepath.Join(rules, filepath.Base(name)), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := e.Decide(ctx, approvedInput(now))
	if err != nil || !got.Allow || got.Revision != want.Revision {
		t.Fatalf("directory copy of the embedded rules: got %+v, %v; want revision %s", got, err, want.Revision)
	}

	// A file added to the directory is in force at the next decision, and the
	// revision changes with it; taken away again, the previous answer returns.
	extra := filepath.Join(rules, "override.rego")
	if err = os.WriteFile(extra, []byte("package maestro.agent\n\ndeny_reason contains \"override: mark is refused here\" if input.tool == \"mark\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = e.Decide(ctx, approvedInput(now))
	if err != nil || got.Allow || !slices.Contains(got.DenyReasons, "override: mark is refused here") || got.Revision == want.Revision {
		t.Fatalf("override rule: got %+v, %v", got, err)
	}
	if err = os.Rename(extra, filepath.Join(dir, "override.rego.aside")); err != nil {
		t.Fatal(err)
	}
	got, err = e.Decide(ctx, approvedInput(now))
	if err != nil || !got.Allow || got.Revision != want.Revision {
		t.Fatalf("after the override is removed: got %+v, %v", got, err)
	}

	// Rules that do not compile, or that leave the query undefined, fail closed.
	if err = os.WriteFile(extra, []byte("package maestro.agent\n\nthis is not rego\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Decide(ctx, approvedInput(now)); err == nil {
		t.Fatal("a directory that does not compile must be an error")
	}
	if err = os.Rename(extra, filepath.Join(dir, "broken.rego.aside")); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other")
	if err = os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(other, "elsewhere.rego"), []byte("package maestro.elsewhere\n\nallow := true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e2, _ := NewEngine(query, "", WithRulesDir(other))
	if _, err = e2.Decide(ctx, approvedInput(now)); !errors.Is(err, ErrNoDecision) {
		t.Fatalf("a directory without the queried package is no decision, got %v", err)
	}

	// A directory replaces the embedded rules as a whole: one small file of a
	// deployment's own decides alone. The default allows this approved call;
	// these rules refuse it. Nothing of the default is loaded beside them, or
	// the package would hold two decisions and the query would fail.
	own := filepath.Join(dir, "own")
	if err = os.MkdirAll(own, 0o700); err != nil {
		t.Fatal(err)
	}
	src := "package maestro.agent\n\ndecision := {\"allow\": false, \"answer\": \"refuse\", \"deny_reasons\": [\"own rules: nothing runs here\"]}\n"
	if err = os.WriteFile(filepath.Join(own, "own.rego"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	e3, _ := NewEngine(query, "", WithRulesDir(own))
	got, err = e3.Decide(ctx, approvedInput(now))
	if err != nil || got.Allow || got.Answer != "refuse" || !slices.Equal(got.DenyReasons, []string{"own rules: nothing runs here"}) || got.Revision == want.Revision {
		t.Fatalf("a directory's own rules must decide alone: got %+v, %v", got, err)
	}
}
