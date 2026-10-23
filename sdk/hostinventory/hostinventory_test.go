// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package hostinventory

import (
	"slices"
	"testing"
)

func TestRegisterProvider(t *testing.T) {
	t.Cleanup(func() { providers = map[string]bool{} })
	providers = map[string]bool{}

	RegisterProvider("b-inventory")
	RegisterProvider("a-inventory")
	if got, want := Providers(), []string{"a-inventory", "b-inventory"}; !slices.Equal(got, want) {
		t.Fatalf("Providers() = %v, want %v", got, want)
	}

	defer func() {
		if recover() == nil {
			t.Fatal("a second registration for the same name did not panic")
		}
	}()
	RegisterProvider("a-inventory")
}
