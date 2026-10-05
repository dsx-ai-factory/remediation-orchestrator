// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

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
