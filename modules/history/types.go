// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

// TicketSettings represents configuration for a specific ticket type
type TicketSettings struct {
	Prefix     string
	BaseURL    string
	IsProvider bool
}
