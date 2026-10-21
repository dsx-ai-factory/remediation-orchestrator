// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package firebird

import (
	"testing"
	"time"

	v1 "github.com/firebird-dc/firebird-proto-contracts/gen/go"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestDomainTimestampsPreserveMissingAndPresentValues(t *testing.T) {
	t.Parallel()
	if createdAt := bmFromProto(&v1.BM{}).CreatedAt; !createdAt.IsZero() {
		t.Fatalf("missing timestamp = %s, want zero time", createdAt)
	}

	want := time.Unix(123, 456).UTC()
	if createdAt := bmFromProto(&v1.BM{CreatedAt: timestamppb.New(want)}).CreatedAt; !createdAt.Equal(want) {
		t.Fatalf("created timestamp = %s, want %s", createdAt, want)
	}
}

func TestMaintenanceEventFromProtoPreservesTicketURL(t *testing.T) {
	t.Parallel()
	want := "https://example.test/share/tickets/test-token"

	event := maintenanceEventFromProto(&v1.MaintenanceEvent{TicketUrl: &want})
	if event.TicketURL != want {
		t.Fatalf("ticket URL = %q, want %q", event.TicketURL, want)
	}
	ticketURL, ok := event.Attrs()["ticket_url"]
	if !ok {
		t.Fatal("MaintenanceEvent.Attrs() is missing ticket_url")
	}
	encoded, err := ticketURL.MarshalJSON()
	if err != nil {
		t.Fatalf("marshal ticket_url: %v", err)
	}
	if got := string(encoded); got != `"`+want+`"` {
		t.Fatalf("Starlark ticket_url = %s, want %q", got, want)
	}
}
