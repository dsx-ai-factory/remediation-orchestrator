// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import "testing"

func TestValidateAnyReturnType(t *testing.T) {
	for _, value := range []any{nil, "result", 42, []any{true, "text"}, &struct{ Success bool }{true}} {
		if err := ValidateType(value, "any"); err != nil {
			t.Errorf("ValidateType(%T, any): %v", value, err)
		}
	}
	if err := ValidateType("result", "int"); err == nil {
		t.Fatal("explicit return types must still be checked")
	}
}
