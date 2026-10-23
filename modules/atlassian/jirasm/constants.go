// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package jirasm

const (
	requestTypeName = "*jirasm.Request"
	propertyNameKey = "key"
)

const (
	methodNameCreateRequest            = "create_request"
	methodNameGetRequest               = "get_request"
	methodNameQueryRequests            = "query_requests"
	methodNameStartWorkflowWhen        = "start_workflow_when"
	methodNameRequestTransition        = "transition"
	methodNameRequestWaitForChange     = "wait_for_change"
	methodNameRequestAttach            = "attach"
	methodNameRequestComment           = "comment"
	methodNameRequestUpdateCustomField = "update_custom_field"
	methodNameRequestAttachments       = "attachments"
	methodNameRequestStatus            = "status"
	methodNameRequestTransform         = "transform"
	methodNameRequestFields            = "fields"
	methodNameRequestComments          = "comments"
)

var requestExpandProperties = []string{
	"serviceDesk",
	"requestType",
	"participant",
	"sla",
	"status",
	"attachment",
	"action",
	"comment",
	"comment.attachment",
	"comment.renderedBody",
}
