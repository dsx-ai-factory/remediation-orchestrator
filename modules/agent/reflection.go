// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package agent

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"
)

// Reflection runs after the agent has already chosen and never affects the
// decision. reflect_gaps produces platform-facing capability gaps; reflect_handoff
// produces operator-facing next steps. Both are best-effort: any error yields nil.

// GapReport is what the agent wished it had. Consumer is the platform; the weekly
// review roll-up dedups across runs.
type GapReport struct {
	Confidence string `json:"confidence,omitempty"`
	Gaps       []Gap  `json:"gaps"`
}

type Gap struct {
	// Kind is one of: new_tool, bash_command, enrich_output, missing_signal,
	// ambiguous_instruction, other.
	Kind   string `json:"kind"`
	What   string `json:"what"`
	Where  string `json:"where,omitempty"`
	Payoff string `json:"payoff,omitempty"`
}

// HandoffPlan is concrete next steps for a human, emitted only when they would
// advance resolution. The commands are printed for a human and never executed.
type HandoffPlan struct {
	Hypothesis string        `json:"hypothesis"`
	Steps      []HandoffStep `json:"steps"`
}

type HandoffStep struct {
	Intent         string `json:"intent"`
	Command        string `json:"command"`
	Risk           string `json:"risk,omitempty"`
	Reversible     string `json:"reversible,omitempty"`
	ExpectedOutput string `json:"expected_output"`
	Why            string `json:"why,omitempty"`
}

// Reflection kinds persisted for a run (see the agent_run_reflections table)
const (
	ReflectionKindGaps    = "gaps"
	ReflectionKindHandoff = "handoff"
)

// reflectionRows turns the reflection outputs into persistable rows, skipping any
// that are nil.
func reflectionRows(gaps *GapReport, handoff *HandoffPlan) []ReflectionRow {
	var rows []ReflectionRow
	if b := marshalOrNil(gaps); b != nil {
		rows = append(rows, ReflectionRow{Kind: ReflectionKindGaps, Payload: b})
	}
	if b := marshalOrNil(handoff); b != nil {
		rows = append(rows, ReflectionRow{Kind: ReflectionKindHandoff, Payload: b})
	}
	return rows
}

func (mod *Module) runReflection(ctx workflow.Context, transcript []llm.Message, choice, description string, wantGaps, wantHandoff bool) (*GapReport, *HandoffPlan) {
	var gaps *GapReport
	var handoff *HandoffPlan
	if wantGaps {
		gaps = mod.reflectGaps(ctx, transcript, choice, description)
	}
	if wantHandoff {
		handoff = mod.reflectHandoff(ctx, transcript, choice, description)
	}
	return gaps, handoff
}

func (mod *Module) reflectGaps(ctx workflow.Context, transcript []llm.Message, choice, description string) *GapReport {
	resp, err := mod.reflectionChat(ctx, transcript, "agent.reflect.gaps", gapPrompt(choice, description))
	if err != nil {
		workflow.GetLogger(ctx).Warn("reflection gaps failed", "error", err)
		return nil
	}
	var gr GapReport
	if err := unmarshalJSONObject(resp, &gr); err != nil {
		workflow.GetLogger(ctx).Warn("reflection gaps parse failed", "error", err)
		return nil
	}
	gr.Gaps = filterGaps(gr.Gaps)
	if len(gr.Gaps) == 0 {
		return nil
	}
	return &gr
}

func (mod *Module) reflectHandoff(ctx workflow.Context, transcript []llm.Message, choice, description string) *HandoffPlan {
	resp, err := mod.reflectionChat(ctx, transcript, "agent.reflect.handoff", handoffPrompt(choice, description))
	if err != nil {
		workflow.GetLogger(ctx).Warn("reflection handoff failed", "error", err)
		return nil
	}
	var hp HandoffPlan
	if err := unmarshalJSONObject(resp, &hp); err != nil {
		workflow.GetLogger(ctx).Warn("reflection handoff parse failed", "error", err)
		return nil
	}
	hp.Steps = filterHandoffSteps(hp.Steps)
	if len(hp.Steps) == 0 {
		return nil
	}
	return &hp
}

func (mod *Module) reflectionChat(ctx workflow.Context, transcript []llm.Message, caller, instruction string) (string, error) {
	msgs := make([]llm.Message, len(transcript), len(transcript)+1)
	copy(msgs, transcript)
	msgs = append(msgs, llm.Message{Role: "user", Content: instruction})
	resp, err := mod.llm.ChatFromWorkflow(ctx, llm.ChatArgs{
		Messages:   msgs,
		CallerName: caller,
		Capability: mod.config.DefaultCapability,
	})
	if err != nil {
		return "", err
	}
	return resp.Response, nil
}

// filterGaps drops gaps with no stated capability.
func filterGaps(gaps []Gap) []Gap {
	out := gaps[:0]
	for _, g := range gaps {
		if strings.TrimSpace(g.What) == "" {
			continue
		}
		out = append(out, g)
	}
	return out
}

// filterHandoffSteps drops steps without a command, an intent, or a falsifiable
// expected output; a step the human cannot verify is noise.
func filterHandoffSteps(steps []HandoffStep) []HandoffStep {
	out := steps[:0]
	for _, s := range steps {
		if strings.TrimSpace(s.Command) == "" || strings.TrimSpace(s.Intent) == "" || strings.TrimSpace(s.ExpectedOutput) == "" {
			continue
		}
		out = append(out, s)
	}
	return out
}

// unmarshalJSONObject decodes the first {...} span in an LLM response, tolerating
// prose or code fences around it.
func unmarshalJSONObject(resp string, v any) error {
	start := strings.IndexByte(resp, '{')
	end := strings.LastIndexByte(resp, '}')
	if start < 0 || end <= start {
		return fmt.Errorf("no json object found in response")
	}
	return json.Unmarshal([]byte(resp[start:end+1]), v)
}

// toStarData turns a typed reflection struct into the map/list shape the script
// runtime converts to native Starlark; a nil pointer yields None.
func toStarData(v any) any {
	rv := reflect.ValueOf(v)
	if !rv.IsValid() || (rv.Kind() == reflect.Ptr && rv.IsNil()) {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil
	}
	return out
}

// marshalOrNil marshals a reflection struct for persistence; a nil pointer yields
// a nil RawMessage, which stores as SQL NULL.
func marshalOrNil(v any) json.RawMessage {
	rv := reflect.ValueOf(v)
	if !rv.IsValid() || (rv.Kind() == reflect.Ptr && rv.IsNil()) {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

func gapPrompt(choice, description string) string {
	return fmt.Sprintf(`The run is complete. Your final decision was %s: %s.

Report only the gaps that actually blocked YOU on THIS run: a specific point where you were stuck, had to guess, could not verify something you needed to reach or trust this decision, or could not complete an action you were asked to take (for example, remediating a fault you found). Cite the concrete step where it bit and what it changed about what you could conclude or do. Collapse related gaps into the underlying impediment and report only the few that genuinely mattered.

Do NOT list nice-to-have tooling, generic best-practice checks you did not actually need, or an ideal toolkit for this kind of node. If nothing actually blocked you, return an empty gaps list — that is a fine, common answer.

Return ONLY a JSON object, no prose:
{"confidence":"high|medium|low","gaps":[{"kind":"new_tool|bash_command|enrich_output|missing_signal|ambiguous_instruction|other","what":"the specific thing you lacked","where":"the concrete step where it blocked you","payoff":"what it would have changed about THIS decision or outcome"}]}`, choice, description)
}

func handoffPrompt(choice, description string) string {
	return fmt.Sprintf(`The run is complete. Your final decision was %s: %s.

A hand-off is only for an UNRESOLVED problem: a specific hypothesis about what is wrong that you could not confirm or fix on this run and that a human should pursue next. Ground it in what you actually observed this run. Each step must advance THAT hypothesis with a falsifiable expected_output — what the human would see that confirms or refutes it. Do not re-list commands you already ran or add generic extra validation.

If your decision means the node is healthy, fixed, or being returned to production, return an empty steps list. Do NOT hedge a confident decision with speculative checks.
Return ONLY a JSON object, no prose:
{"hypothesis":"the unresolved problem you suspect","steps":[{"intent":"what this does in plain English","command":"the exact shell","risk":"read|mutating|destructive","reversible":"reversible|irreversible|unknown","expected_output":"what confirms or refutes the hypothesis","why":"the evidence from this run"}]}`, choice, description)
}
