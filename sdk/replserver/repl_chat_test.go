// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package replserver

import (
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestNewChat(t *testing.T) {
	userID := "test-user-123"
	chat := NewChat(userID)

	if chat.ID == "" {
		t.Error("Expected chat ID to be set, got empty string")
	}

	if !chat.IsActive {
		t.Error("Expected new chat to be active")
	}

	if chat.UserID != userID {
		t.Errorf("Expected chat UserID to be %s, got %s", userID, chat.UserID)
	}

	if len(chat.Messages) != 0 {
		t.Errorf("Expected 0 messages, got %d messages", len(chat.Messages))
	}
}

func TestChat_AddUserMessage(t *testing.T) {
	userID := "test-user-123"
	chat := NewChat(userID)
	initialCount := len(chat.Messages)

	msgID := chat.AddUserMessage("test message", userID, time.Now())

	if msgID == "" {
		t.Error("Expected message ID to be returned, got empty string")
	}

	if len(chat.Messages) != initialCount+1 {
		t.Errorf("Expected %d messages, got %d", initialCount+1, len(chat.Messages))
	}

	lastMsg := chat.Messages[len(chat.Messages)-1]
	if lastMsg.Kind != MessageKindUser {
		t.Errorf("Expected message kind to be %s, got %s", MessageKindUser, lastMsg.Kind)
	}

	if lastMsg.Content != "test message" {
		t.Errorf("Expected message content to be 'test message', got '%s'", lastMsg.Content)
	}

	if lastMsg.UserID != userID {
		t.Errorf("Expected message UserID to be %s, got %s", userID, lastMsg.UserID)
	}
}

func TestChat_AddUserMessage_DifferentSender(t *testing.T) {
	ownerID := "session-owner"
	senderID := "different-sender"
	chat := NewChat(ownerID)

	chat.AddUserMessage("hello from sender", senderID, time.Now())

	lastMsg := chat.Messages[len(chat.Messages)-1]
	if lastMsg.UserID != senderID {
		t.Errorf("Expected message UserID to be %s, got %s", senderID, lastMsg.UserID)
	}
	if lastMsg.UserID == ownerID {
		t.Error("Message should not be attributed to session owner")
	}
}

func TestChat_AddExecutingMessage(t *testing.T) {
	userID := "test-user-123"
	chat := NewChat(userID)
	initialCount := len(chat.Messages)

	s := testsuite.WorkflowTestSuite{}
	env := s.NewTestWorkflowEnvironment()

	code := "print('hello')"
	var msgID string
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		msgID = chat.AddExecutingMessage(ctx, code, workflow.Now(ctx))
		return nil
	})

	if msgID == "" {
		t.Error("Expected message ID to be returned, got empty string")
	}

	if len(chat.Messages) != initialCount+1 {
		t.Errorf("Expected %d messages, got %d", initialCount+1, len(chat.Messages))
	}

	lastMsg := chat.Messages[len(chat.Messages)-1]
	if lastMsg.Kind != MessageKindExecutionOutput {
		t.Errorf("Expected message kind to be %s, got %s", MessageKindExecutionOutput, lastMsg.Kind)
	}

	if lastMsg.ExecutionStatus != ExecutionStatusPending {
		t.Errorf("Expected execution status to be %s, got %s", ExecutionStatusPending, lastMsg.ExecutionStatus)
	}

	if lastMsg.Code != code {
		t.Errorf("Expected code to be '%s', got '%s'", code, lastMsg.Code)
	}

	if lastMsg.UserID != "" {
		t.Errorf("Expected execution message to have no UserID, got %s", lastMsg.UserID)
	}
}

func TestChat_UpdateExecutionResult(t *testing.T) {
	tests := []struct {
		name    string
		success bool
		want    ExecutionStatus
	}{
		{
			name:    "successful execution",
			success: true,
			want:    ExecutionStatusExecuted,
		},
		{
			name:    "failed execution",
			success: false,
			want:    ExecutionStatusFailed,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			userID := "test-user-123"
			chat := NewChat(userID)
			s := testsuite.WorkflowTestSuite{}
			env := s.NewTestWorkflowEnvironment()
			var msgID string
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				msgID = chat.AddExecutingMessage(ctx, "test code", workflow.Now(ctx))
				return nil
			})

			chat.UpdateExecutionResult(msgID, "execution output", tt.success, time.Now(), nil)

			var found bool
			for _, msg := range chat.Messages {
				if msg.ID == msgID {
					found = true
					if msg.ExecutionStatus != tt.want {
						t.Errorf("Expected execution status to be %s, got %s", tt.want, msg.ExecutionStatus)
					}
					if msg.Content != "execution output" {
						t.Errorf("Expected content to be 'execution output', got '%s'", msg.Content)
					}
					if msg.UserID != "" {
						t.Errorf("Expected execution message to have no UserID, got %s", msg.UserID)
					}
				}
			}

			if !found {
				t.Errorf("Message with ID %s not found after update", msgID)
			}
		})
	}
}

func TestChat_AddREPLMessage(t *testing.T) {
	userID := "test-user-123"
	chat := NewChat(userID)
	initialCount := len(chat.Messages)

	msgID := chat.AddREPLMessage("repl response", time.Now())

	if msgID == "" {
		t.Error("Expected message ID to be returned, got empty string")
	}

	if len(chat.Messages) != initialCount+1 {
		t.Errorf("Expected %d messages, got %d", initialCount+1, len(chat.Messages))
	}

	lastMsg := chat.Messages[len(chat.Messages)-1]
	if lastMsg.Kind != MessageKindREPL {
		t.Errorf("Expected message kind to be %s, got %s", MessageKindREPL, lastMsg.Kind)
	}

	if lastMsg.Content != "repl response" {
		t.Errorf("Expected message content to be 'repl response', got '%s'", lastMsg.Content)
	}

	if lastMsg.UserID != "" {
		t.Errorf("Expected REPL message to have no UserID, got %s", lastMsg.UserID)
	}
}

func TestChat_GetMessages(t *testing.T) {
	userID := "test-user-123"
	chat := NewChat(userID)
	chat.AddUserMessage("user message", userID, time.Now())
	chat.AddREPLMessage("repl message", time.Now())

	messages := chat.GetMessages()

	if len(messages) != 2 { // User message + REPL response
		t.Errorf("Expected 2 messages, got %d", len(messages))
	}

	for _, msg := range messages {
		if msg.Kind == MessageKindSystem {
			t.Error("System message should be filtered out")
		}
		if msg.Kind == MessageKindUser {
			if msg.UserID != userID {
				t.Errorf("Expected user message UserID to be %s, got %s", userID, msg.UserID)
			}
		} else {
			if msg.UserID != "" {
				t.Errorf("Expected non-user message to have no UserID, got %s", msg.UserID)
			}
		}
	}
}
