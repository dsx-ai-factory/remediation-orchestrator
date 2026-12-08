// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package integration

import "testing"

func TestMessagingRevisionContentContracts(t *testing.T) {
	t.Parallel()
	env := NewTestEnvironment(t,
		WithMockDB(),
		WithModuleConfig("messaging", ""),
		WithModuleConfig("testing", ""),
		WithScript("messaging_contract.star", `
def check_revisions():
    e = messaging.elements
    elements = [
        [messaging.comment("x"), e.COMMENT], [messaging.status("x"), e.STATUS],
        [messaging.assignment("x"), e.ASSIGNMENT], [messaging.attachment("x"), e.ATTACHMENT],
        [messaging.link("x"), e.LINK], [messaging.mention("x"), e.MENTION],
        [messaging.message("x"), e.MESSAGE], [messaging.tags(["x"]), e.TAGS],
        [messaging.field("f", "x"), e.FIELD], [messaging.metadata("m", "x"), e.METADATA],
    ]
    for revision, constant in elements:
        testing.assert(str(constant), str(revision.element))
    comment = messaging.comment("hello", headers={"key": "value"})
    testing.assert("hello", comment.content["text/plain"])
    testing.assert("value", comment.headers["key"])
    revision = messaging.revision(headers={"h": "1"}, content={"text/plain": "x"})
    testing.assert({"text/plain": "x"}, revision.content)
    testing.assert("1", revision.headers["h"])
    strings = messaging.tags(["a", "b"]).content
    testing.assert(["a", "b"], strings["application/json"])
    testing.assert(False, "text/x-token-list" in strings)
    alternatives = messaging.field("f", {"text/html": "<b>x</b>", "text/plain": "x"})
    testing.assert("<b>x</b>", alternatives.content["text/html"])
    testing.assert("x", alternatives.content["text/plain"])

register_workflow(check_revisions)
`),
	)
	run := env.RunWorkflow("messaging_contract.star", "check_revisions", nil)
	if err := run.Get(t.Context(), nil); err != nil {
		t.Fatalf("messaging revision workflow failed: %v", err)
	}
}
