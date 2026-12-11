# Approval for agent tool calls: script tests

End-to-end script tests of the approval choices for agent tool calls (see `modules/agent/README.md`,
"Approval Required", and `agentpolicy/README.md`). They need only the agent, kv and llm modules; the model is
an HTTP fake that answers each step with the next call.

| File | What |
|---|---|
| `tests/approval_choices.star` | a stand-in program: one tool marked `approval_required` and two workflows that call it |
| `tests/approval_choices_test.star` | the tests: the four choices of an approval with no policy setting, a remembered approval that is revoked, a permission in the policy data, and a rules directory in place of the default rules |

Run them from this directory:

```sh
maestroctl scripts test
```

The tests start a real test environment, so the first run downloads the pinned PostgreSQL (see
`cmd/maestroctl/SCRIPT_TESTS.md`).
