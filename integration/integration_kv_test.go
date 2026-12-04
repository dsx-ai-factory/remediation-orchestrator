// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"strings"
	"testing"
)

func TestKVValueAndBoundaryContracts(t *testing.T) {
	t.Parallel()
	env := NewTestEnvironment(t,
		WithModuleConfig("kv", ""),
		WithModuleConfig("testing", ""),
		WithScript("kv_contract.star", `
def check_values():
    values = {"str": "text", "int": 7, "float": 1.5, "bool": True, "list": [1, "two"], "dict": {"k": "v"}, "null": None}
    for key, value in values.items():
        testing.assert(True, kv.set("value_contract", key, value).success)
        read = kv.get("value_contract", key)
        testing.assert(True, read.found)
        testing.assert(True, bool(read.updated_at))
        testing.assert(True, kv.exists("value_contract", key).exists)
        testing.assert(True, value == read.value)
    testing.assert("float", type(kv.get("value_contract", "int").value))
    kv.set("value_contract", "big", 9007199254740993)
    testing.assert(9007199254740992.0, kv.get("value_contract", "big").value)
    missing = kv.get("value_contract", "missing")
    testing.assert(None, missing.value)
    testing.assert(False, bool(missing.updated_at))
    before = kv.get("value_contract", "str").updated_at
    kv.set("value_contract", "str", "next")
    testing.assert(True, kv.get("value_contract", "str").updated_at > before)

def check_cursors():
    for key in ["k1", "k2", "k3", "k4"]:
        kv.set("cursor_contract", key, key)
    between = kv.list("cursor_contract", after="k15")
    testing.assert(["k2", "k3", "k4"], [item["key"] for item in between.items])
    testing.assert([], kv.list("cursor_contract", after="z").items)
    testing.assert(["k3"], [item["key"] for item in kv.list("cursor_contract", prefix="k3", after="a").items])
    testing.assert([], kv.list("unused_contract").items)

def write_value(collection, key):
    """Write one value.

    Args:
        collection: string, collection name
        key: string, key

    Returns:
        bool: write accepted
    """
    kv.set(collection, key, "boundary")
    return True

def validate_empty(op, collection, key):
    """Apply one operation to rejected empty inputs.

    Args:
        op: string, operation
        collection: string, collection name
        key: string, key
    """
    if op == "get":
        kv.get(collection, key)
    elif op == "set":
        kv.set(collection, key, "value")
    elif op == "exists":
        kv.exists(collection, key)
    elif op == "delete":
        kv.delete(collection, key)
    elif op == "list":
        kv.list(collection)

register_workflow(write_value)
register_workflow(validate_empty)
register_workflow(check_values)
register_workflow(check_cursors)
`),
	)
	for _, name := range []string{"check_values", "check_cursors"} {
		t.Run(name, func(t *testing.T) {
			run := env.RunWorkflow("kv_contract.star", name, nil)
			if err := run.Get(t.Context(), nil); err != nil {
				t.Fatalf("%s failed: %v", name, err)
			}
		})
	}
	t.Run("byte boundaries", func(t *testing.T) {
		longest := env.RunWorkflow("kv_contract.star", "write_value", map[string]any{
			"collection": strings.Repeat("c", 256), "key": strings.Repeat("k", 512),
		})
		if err := longest.Get(t.Context(), nil); err != nil {
			t.Fatalf("documented maxima refused: %v", err)
		}
		for _, tc := range []struct{ name, collection, key, message string }{
			{"collection", strings.Repeat("c", 257), "key", "collection is too long (257 bytes, max 256)"},
			{"key", "limits", strings.Repeat("k", 513), "key is too long (513 bytes, max 512)"},
			{"utf8 key", "limits", strings.Repeat("€", 171), "key is too long (513 bytes, max 512)"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				run := env.RunWorkflow("kv_contract.star", "write_value", map[string]any{"collection": tc.collection, "key": tc.key})
				if err := run.Get(t.Context(), nil); err == nil || !strings.Contains(err.Error(), tc.message) {
					t.Fatalf("wrong byte boundary rejection: %v", err)
				}
			})
		}
	})
	for _, op := range []string{"get", "set", "exists", "delete", "list"} {
		for _, field := range []string{"collection", "key"} {
			if op == "list" && field == "key" {
				continue
			}
			t.Run(op+" empty "+field, func(t *testing.T) {
				args := map[string]any{"op": op, "collection": "empty_contract", "key": "key"}
				args[field] = ""
				run := env.RunWorkflow("kv_contract.star", "validate_empty", args)
				if err := run.Get(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "kv: "+field+" is required") {
					t.Fatalf("wrong empty-input rejection: %v", err)
				}
			})
		}
	}
}
