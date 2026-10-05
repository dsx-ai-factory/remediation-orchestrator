// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package causalgraph

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

func agentTimeline(run agentRunRecord) []agentTimelineItem {
	items := make([]agentTimelineItem, 0, len(run.ToolCalls))
	for i := range run.ToolCalls {
		toolCall := &run.ToolCalls[i]
		items = append(items, agentTimelineItem{
			seq:       toolCall.SequenceID,
			createdAt: toolCall.CreatedAt,
			iteration: toolCall.Iteration,
			toolCall:  toolCall,
			messages:  agentMessagesForToolCall(*toolCall, run.Messages),
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].createdAt.Equal(items[j].createdAt) {
			return items[i].createdAt.Before(items[j].createdAt)
		}
		if items[i].iteration != items[j].iteration {
			return items[i].iteration < items[j].iteration
		}
		return items[i].seq < items[j].seq
	})
	return items
}

func agentMessagesForToolCall(toolCall agentToolCallRecord, messages []agentMessageRecord) agentToolCallMessages {
	var out agentToolCallMessages
	for i := range messages {
		message := &messages[i]
		if message.Iteration != toolCall.Iteration {
			continue
		}
		switch strings.ToLower(message.Role) {
		case "assistant":
			if messageAfterToolCall(*message, toolCall) {
				continue
			}
			if out.Assistant == nil || out.Assistant.CreatedAt.Before(message.CreatedAt) {
				out.Assistant = message
			}
		case "user":
			if messageBeforeToolCall(*message, toolCall) {
				continue
			}
			if out.User == nil || message.CreatedAt.Before(out.User.CreatedAt) {
				out.User = message
			}
		}
	}
	return out
}

func messageBeforeToolCall(message agentMessageRecord, toolCall agentToolCallRecord) bool {
	return !message.CreatedAt.IsZero() && !toolCall.CreatedAt.IsZero() && message.CreatedAt.Before(toolCall.CreatedAt)
}

func messageAfterToolCall(message agentMessageRecord, toolCall agentToolCallRecord) bool {
	return !message.CreatedAt.IsZero() && !toolCall.CreatedAt.IsZero() && message.CreatedAt.After(toolCall.CreatedAt)
}

func agentFunctionCallDetails(run agentRunRecord) map[int]CausalGraphNode {
	out := map[int]CausalGraphNode{}
	for _, item := range agentTimeline(run) {
		out[item.seq] = CausalGraphNode{
			SeqID:        item.seq,
			ArgsDetail:   agentJSONDetail(agentToolCallArgsDetail(*item.toolCall, item.messages)),
			ReturnDetail: agentJSONDetail(agentToolCallReturnDetail(*item.toolCall, run, item.messages)),
		}
	}
	return out
}

func agentToolCallArgsDetail(toolCall agentToolCallRecord, messages agentToolCallMessages) map[string]any {
	detail := map[string]any{
		"sequence_id": toolCall.SequenceID,
		"iteration":   toolCall.Iteration,
		"tool_name":   toolCall.ToolName,
		"tool_input":  toolCall.ToolInput,
	}
	if messages.Assistant != nil {
		detail["assistant_message"] = agentMessageDetail(*messages.Assistant)
	}
	return detail
}

func agentToolCallReturnDetail(toolCall agentToolCallRecord, run agentRunRecord, messages agentToolCallMessages) map[string]any {
	detail := map[string]any{
		"tool_output": toolCall.ToolOutput,
		"error":       toolCall.Error,
		"duration_ms": toolCall.DurationMs,
	}
	if messages.User != nil {
		detail["user_message"] = agentMessageDetail(*messages.User)
	}
	if strings.EqualFold(toolCall.ToolName, "choose") {
		detail["success"] = agentRunInferredOutcome(run) == InferredOutcomeSuccess
		detail["final_choice"] = run.FinalChoice
		detail["final_description"] = run.FinalDescription
	}
	return detail
}

func agentMessageDetail(message agentMessageRecord) map[string]any {
	return map[string]any{
		"sequence_id": message.SequenceID,
		"iteration":   message.Iteration,
		"role":        message.Role,
		"content":     message.Content,
		"created_at":  message.CreatedAt,
	}
}

func agentJSONArgsEnvelope(value any) json.RawMessage {
	raw, err := json.Marshal(map[string]any{"details": map[string]any{"args": []any{value}}})
	if err != nil {
		return nil
	}
	return raw
}

func agentJSONResultEnvelope(value any) json.RawMessage {
	raw, err := json.Marshal(map[string]any{"details": map[string]any{"result": value}})
	if err != nil {
		return nil
	}
	return raw
}

func agentJSONErrorEnvelope(message string) json.RawMessage {
	raw, err := json.Marshal(map[string]any{"details": map[string]any{"error": message}})
	if err != nil {
		return nil
	}
	return raw
}

func agentJSONDetail(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return truncMiddleStr(string(raw), maxFunctionCallDetailBytes)
}

func agentRunInferredOutcome(run agentRunRecord) string {
	status := strings.ToUpper(run.Status)
	switch status {
	case "COMPLETED":
		if run.FinalChoice != nil {
			choice := strings.ToUpper(*run.FinalChoice)
			if choice == "ERROR" || choice == "TIMEOUT" || choice == "FAILED" {
				return InferredOutcomeFail
			}
		}
		return InferredOutcomeSuccess
	case "FAILED", "TIMED_OUT", "TIMEOUT", "ERROR":
		return InferredOutcomeFail
	default:
		return InferredOutcomeNotInferred
	}
}

func isTerminalAgentStatus(status string) bool {
	switch strings.ToUpper(status) {
	case "COMPLETED", "FAILED", "TIMED_OUT", "TIMEOUT", "ERROR", "TERMINATED", "CANCELLED", "CANCELED":
		return true
	default:
		return false
	}
}

func summarizeAgentRun(run agentRunRecord) string {
	parts := []string{fmt.Sprintf("Agent %q %s", run.Label, strings.ToLower(run.Status))}
	if run.FinalChoice != nil && *run.FinalChoice != "" {
		parts = append(parts, "choice "+*run.FinalChoice)
	}
	if run.FinalDescription != nil && *run.FinalDescription != "" {
		parts = append(parts, *run.FinalDescription)
	} else if run.LastError != nil && *run.LastError != "" {
		parts = append(parts, *run.LastError)
	}
	return truncMiddleStr(strings.Join(parts, ": "), 512)
}
