// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package causalgraph

import (
	"strings"
	"testing"
)

func TestFunctionCallDetailsExtractAndTruncate(t *testing.T) {
	if got := detailFromEventField([]byte(`{"details":{"args":["node-a","sudo systemctl stop slurmd"]}}`), "args"); got != `["node-a","sudo systemctl stop slurmd"]` {
		t.Fatalf("detailFromEventField() = %q", got)
	}
	if got := detailFromReturnEvent([]byte(`{"details":{"result":{"passed":false},"error":"boom"}}`)); got != `{"passed":false}` {
		t.Fatalf("detailFromReturnEvent() = %q", got)
	}

	got := detailFromEventField([]byte(`{"details":{"args":["`+strings.Repeat("a", 5000)+`"]}}`), "args")
	if !strings.Contains(got, "... omitted ...") {
		t.Fatalf("detailFromEventField() did not middle truncate: len=%d", len(got))
	}
	if len(got) > maxFunctionCallDetailBytes {
		t.Fatalf("detailFromEventField() len=%d, want <= %d", len(got), maxFunctionCallDetailBytes)
	}
}
