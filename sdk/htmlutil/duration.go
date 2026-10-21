// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package htmlutil

import (
	"fmt"
	"time"
)

// FormatDuration formats a duration in a human-readable way with appropriate units
func FormatDuration(d time.Duration) string {
	if d < 0 {
		return "0s" // Handle negative durations as zero
	}

	switch {
	case d < time.Second:
		// For very small durations, show milliseconds
		return fmt.Sprintf("%dms", d.Milliseconds())
	case d < time.Minute:
		// For durations under a minute, show seconds with 1 decimal place if needed
		s := d.Seconds()
		if s == float64(int(s)) {
			return fmt.Sprintf("%ds", int(s))
		}
		return fmt.Sprintf("%.1fs", s)
	case d < time.Hour:
		// For durations under an hour, show minutes and seconds
		m := int(d.Minutes())
		s := int(d.Seconds()) % 60
		if s == 0 {
			return fmt.Sprintf("%dm", m)
		}
		return fmt.Sprintf("%dm %ds", m, s)
	case d < 24*time.Hour:
		// For durations under a day, show hours and minutes
		h := int(d.Hours())
		m := int(d.Minutes()) % 60
		if m == 0 {
			return fmt.Sprintf("%dh", h)
		}
		return fmt.Sprintf("%dh %dm", h, m)
	case d < 7*24*time.Hour:
		// For durations under a week, show days and hours
		days := int(d.Hours()) / 24
		h := int(d.Hours()) % 24
		if h == 0 {
			return fmt.Sprintf("%dd", days)
		}
		return fmt.Sprintf("%dd %dh", days, h)
	default:
		// For longer durations, show weeks and days
		weeks := int(d.Hours()) / (24 * 7)
		days := int(d.Hours()) / 24 % 7
		if days == 0 {
			return fmt.Sprintf("%dw", weeks)
		}
		return fmt.Sprintf("%dw %dd", weeks, days)
	}
}
