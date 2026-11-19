// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package breakfix

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/bcmsim"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/bcm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"
)

type llmTurn struct {
	code           string
	previousTool   string
	outputContains []string
}

type exampleLLM struct {
	mu       sync.Mutex
	turns    []llmTurn
	calls    int
	problems []string
}

func (s *exampleLLM) AdditionalModuleConfig(address string) (string, string) {
	return "llm", fmt.Sprintf("base_url = %q\napi_key = 'local-test'\ndefault_model = 'test-model'\n", "http://"+address)
}

func repairTurns(success bool) []llmTurn {
	choice, message, result := "RETURN_TO_SERVICE", "Repair succeeded; validate the node.", "success: True"
	if !success {
		choice, message, result = "ESCALATE", "BCM did not power on the node", "success: False"
	}
	return []llmTurn{
		{code: "agent_inspect_node()"},
		{code: "agent_power_on_node()", previousTool: "agent_inspect_node()", outputContains: []string{"success: True", "hostname: worker-1"}},
		{code: fmt.Sprintf("choose(%q, %q)", choice, message), previousTool: "agent_power_on_node()", outputContains: []string{result, map[bool]string{true: "ensured node power is on through BCM", false: "BCM did not power on the node"}[success]}},
	}
}

func (s *exampleLLM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var request struct {
		Model    string        `json:"model"`
		Messages []llm.Message `json:"messages"`
	}
	problem := ""
	if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
		problem = "unexpected LLM route"
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&request); err != nil {
		problem = err.Error()
	}
	index := s.calls
	s.calls++
	if request.Model != "test-model" {
		problem = fmt.Sprintf("model = %q, want test-model", request.Model)
	}
	if index >= len(s.turns) {
		problem = fmt.Sprintf("unexpected LLM request %d", index+1)
	}
	if problem == "" {
		turn := s.turns[index]
		if turn.previousTool != "" {
			if len(request.Messages) < 2 {
				problem = "missing preceding tool transcript"
			} else {
				previous := request.Messages[len(request.Messages)-2]
				output := request.Messages[len(request.Messages)-1]
				if previous.Role != "assistant" || !strings.Contains(previous.Content, turn.previousTool) || output.Role != "user" || !strings.Contains(output.Content, "**Execution Output**") {
					problem = "latest transcript is not the expected tool result"
				}
				for _, want := range turn.outputContains {
					if !strings.Contains(output.Content, want) {
						problem = fmt.Sprintf("tool output %q missing %q", output.Content, want)
					}
				}
			}
		}
	}
	if problem != "" {
		s.problems = append(s.problems, problem)
		http.Error(w, problem, http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	response := map[string]any{"model": "test-model", "choices": []any{map[string]any{"index": 0, "finish_reason": "stop", "message": llm.Message{Role: "assistant", Content: "```starlark\n" + s.turns[index].code + "\n```"}}}}
	if err := json.NewEncoder(w).Encode(response); err != nil {
		s.problems = append(s.problems, err.Error())
	}
}

func (s *exampleLLM) callCount() int { s.mu.Lock(); defer s.mu.Unlock(); return s.calls }

func (s *exampleLLM) assertConsumed(t *testing.T) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.problems) != 0 || s.calls != len(s.turns) {
		t.Errorf("LLM calls = %d, want %d; transcript errors: %v", s.calls, len(s.turns), s.problems)
	}
}

type powerCall struct {
	Devices   []string
	Operation string
	Status    int
}

type bcmObserver struct {
	*bcmsim.BCMSimulator
	mu     sync.Mutex
	target string
	reject bool
	calls  []powerCall
}

func (s *bcmObserver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/json" {
		s.BCMSimulator.ServeHTTP(w, r)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	var rpc struct {
		Service string          `json:"service"`
		Call    string          `json:"call"`
		Args    json.RawMessage `json:"args"`
	}
	if err := json.Unmarshal(body, &rpc); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if rpc.Service != "cmdevice" || rpc.Call != "powerOperation" {
		s.BCMSimulator.ServeHTTP(w, r)
		return
	}
	var operations []bcm.PowerOperation
	if err := json.Unmarshal(rpc.Args, &operations); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	response := httptest.NewRecorder()
	if s.reject && len(operations) == 1 && strings.EqualFold(operations[0].Operation, "ON") && slices.Equal(operations[0].Devices, []string{s.target}) {
		http.Error(response, "injected power-on rejection", http.StatusBadRequest)
	} else {
		s.BCMSimulator.ServeHTTP(response, r)
	}
	s.mu.Lock()
	for _, operation := range operations {
		s.calls = append(s.calls, powerCall{Devices: slices.Clone(operation.Devices), Operation: operation.Operation, Status: response.Code})
	}
	s.mu.Unlock()
	for key, values := range response.Header() {
		w.Header()[key] = values
	}
	w.WriteHeader(response.Code)
	_, _ = w.Write(response.Body.Bytes())
}

func (s *bcmObserver) powerCalls() []powerCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	calls := slices.Clone(s.calls)
	for i := range calls {
		calls[i].Devices = slices.Clone(calls[i].Devices)
	}
	return calls
}
