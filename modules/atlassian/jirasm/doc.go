// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package jirasm

// package jirasm contains a module that uses Jira Software Management APIs to create and retrieve Jira Service Desk Customer Requests.
//
// request = jirasm.create_request("summary", field1="value1", field2="value2")
// request = jirasm.get_request("REQID-1234")
// requests = jirasm.query_requests(jql = "text ~ stuff")
// request.wait_for_change(status=["closed"], timeout=10)
// request.transition_state("closed")
// request.attach("REQ-1234", scriptrtFile)
// request.comment("REQ-1234", comment)

// jirasm needs to be a FileSource, so we can
//   attachments = request.attachments()
//   for each scriptrtFile in attachments:
