// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import breakfixui "github.com/dsx-ai-factory/remediation-orchestrator/modules/breakfix/ui"

// TicketURLResolver preserves ticket-link configuration for existing callers.
type TicketURLResolver = breakfixui.TicketURLResolver

func NewTicketURLResolver(ticketMap map[string]TicketSettings) TicketURLResolver {
	return breakfixui.NewTicketURLResolver(ticketMap)
}
