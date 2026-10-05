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
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/workflow"
)

// MessageKind represents the type of message in the chat
type MessageKind string

const (
	MessageKindSystem          MessageKind = "system"
	MessageKindUser            MessageKind = "user"
	MessageKindREPL            MessageKind = "repl"
	MessageKindExecutionOutput MessageKind = "output"
)

// ExecutionStatus represents the status of code execution
type ExecutionStatus string

const (
	ExecutionStatusPending   ExecutionStatus = "pending"
	ExecutionStatusExecuted  ExecutionStatus = "executed"
	ExecutionStatusFailed    ExecutionStatus = "failed"
	ExecutionStatusCancelled ExecutionStatus = "cancelled"
)

type MessageSeverity string

const (
	MessageSeverityInfo    MessageSeverity = "info"
	MessageSeverityWarning MessageSeverity = "warning"
)

// ChatMessage represents a single message in the chat, with all metadata included
type ChatMessage struct {
	ID              string          `json:"id"`
	Kind            MessageKind     `json:"kind"`
	Severity        MessageSeverity `json:"severity,omitempty"`
	Content         string          `json:"content"`
	Code            string          `json:"code,omitempty"`
	HasCode         bool            `json:"has_code,omitempty"`
	ExecutionStatus ExecutionStatus `json:"execution_status,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UserID          string          `json:"user_id,omitempty"` // ID of the user who sent the message
	// TimelineEvents holds serialized []scriptworkflow.CellEvent for the inline REPL timeline.
	// Populated only on completed/failed execution output messages.
	TimelineEvents json.RawMessage `json:"timeline_events,omitempty"`
}

// Chat represents a REPL chat session
type Chat struct {
	ID          string        `json:"id"`
	Messages    []ChatMessage `json:"messages"`
	CreatedAt   time.Time     `json:"created_at"`
	LastUpdated time.Time     `json:"last_updated"`
	IsActive    bool          `json:"is_active"`
	UserID      string        `json:"user_id"` // ID of the user who owns this session
}

// NewChat creates a new REPL chat session
func NewChat(userID string) *Chat {
	now := time.Now()
	id := uuid.New().String()

	return &Chat{
		ID:          id,
		UserID:      userID,
		CreatedAt:   now,
		LastUpdated: now,
		IsActive:    true,
		Messages:    []ChatMessage{},
	}
}

// AddUserMessage adds a user message to the chat
func (c *Chat) AddUserMessage(content string, senderID string, time time.Time) string {
	msgID := uuid.New().String()
	c.Messages = append(c.Messages, ChatMessage{
		ID:        msgID,
		Kind:      MessageKindUser,
		Content:   content,
		CreatedAt: time,
		UserID:    senderID,
	})
	c.LastUpdated = time
	return msgID
}

// AddExecutingMessage adds a message indicating code is currently executing
func (c *Chat) AddExecutingMessage(ctx workflow.Context, code string, time time.Time) string {
	var msgID string
	workflow.SideEffect(ctx, func(ctx workflow.Context) interface{} {
		return uuid.New().String()
	}).Get(&msgID)

	c.Messages = append(c.Messages, ChatMessage{
		ID:              msgID,
		Kind:            MessageKindExecutionOutput,
		ExecutionStatus: ExecutionStatusPending,
		Content:         "Executing...",
		Code:            code,
		CreatedAt:       time,
	})

	c.LastUpdated = time
	return msgID
}

// UpdateExecutionResult updates the execution message with results and optional timeline events.
// timelineEvents should be a serialized []scriptworkflow.CellEvent (pass nil to omit).
func (c *Chat) UpdateExecutionResult(msgID string, output string, success bool, time time.Time, timelineEvents json.RawMessage) {
	for i, msg := range c.Messages {
		if msg.ID == msgID {
			c.Messages[i].Content = strings.TrimSpace(output)
			c.Messages[i].CreatedAt = time
			if success {
				c.Messages[i].ExecutionStatus = ExecutionStatusExecuted
			} else {
				c.Messages[i].ExecutionStatus = ExecutionStatusFailed
			}
			if len(timelineEvents) > 0 {
				c.Messages[i].TimelineEvents = timelineEvents
			}
			break
		}
	}
	c.LastUpdated = time
}

// UpdateExecutionCancelled updates the execution message as cancelled
func (c *Chat) UpdateExecutionCancelled(msgID string, output string, time time.Time) {
	for i, msg := range c.Messages {
		if msg.ID == msgID {
			c.Messages[i].Content = strings.TrimSpace(output)
			c.Messages[i].CreatedAt = time
			c.Messages[i].ExecutionStatus = ExecutionStatusCancelled
			break
		}
	}
	c.LastUpdated = time
}

// AddREPLMessage adds a REPL response message to the chat
func (c *Chat) AddREPLMessage(content string, time time.Time) string {
	// Safe because message IDs are not used in workflow decisions
	msgID := uuid.New().String()
	c.Messages = append(c.Messages, ChatMessage{
		ID:        msgID,
		Kind:      MessageKindREPL,
		Content:   content,
		CreatedAt: time,
	})
	c.LastUpdated = time
	return msgID
}

// GetMessages returns all messages except system messages
func (c *Chat) GetMessages() []ChatMessage {
	messages := make([]ChatMessage, 0, len(c.Messages))
	for _, msg := range c.Messages {
		if msg.Kind != MessageKindSystem {
			messages = append(messages, msg)
		}
	}
	return messages
}

// GetAllMessages returns all messages including system messages
func (c *Chat) GetAllMessages() []ChatMessage {
	messages := make([]ChatMessage, len(c.Messages))
	copy(messages, c.Messages)
	return messages
}
