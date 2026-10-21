// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jirasim

import (
	"io/fs"
	"slices"
	"strings"
	"testing"
)

func TestRegisteredConnectionIsAvailable(t *testing.T) {
	fixtures, err := fs.Sub(staticFS, "static/test")
	if err != nil {
		t.Fatal(err)
	}
	RegisterConnection("registered", fixtures)
	t.Cleanup(func() { delete(registeredConnections, "registered") })

	if got := AvailableConnections(); !slices.Equal(got, []ConnectionName{ConnectionTest, "registered"}) {
		t.Fatalf("AvailableConnections() = %v, want the test connection then the registered one", got)
	}
	if _, err = NewJiraSimulator("registered"); err != nil {
		t.Fatalf("NewJiraSimulator(registered) error = %v", err)
	}
	_, err = NewJiraSimulator("unregistered")
	if err == nil || !strings.Contains(err.Error(), "unknown connection") {
		t.Fatalf("NewJiraSimulator(unregistered) error = %v, want an unknown-connection error", err)
	}
}
