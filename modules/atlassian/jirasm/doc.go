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
