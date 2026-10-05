// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurm

import (
	"strings"
	"time"
)

func countMultipleReservationNodes(rowContents SlurmDBRowsContent, asOf time.Time, config MultipleReservationMetricConfig) int64 {
	activeReservations := activeReservationNames(rowContents.ReservationRows, asOf)
	var count int64
	for _, node := range rowContents.NodeRows {
		reservationCount := 0
		hasAutomationReservation := false
		for _, reservation := range node.Reservations {
			if _, active := activeReservations[reservation]; !active {
				continue
			}
			if reservationAllowedToOverlap(reservation, config) {
				continue
			}
			if reservationInList(reservation, config.AutomationReservations) {
				hasAutomationReservation = true
			}
			reservationCount++
		}
		if hasAutomationReservation && reservationCount > 1 {
			count++
		}
	}
	return count
}

func activeReservationNames(reservations []ReservationRowContent, asOf time.Time) map[string]struct{} {
	active := make(map[string]struct{}, len(reservations))
	for _, reservation := range reservations {
		if !asOf.Before(reservation.StartTime) && asOf.Before(reservation.EndTime) {
			active[reservation.Name] = struct{}{}
		}
	}
	return active
}

func reservationAllowedToOverlap(reservation string, config MultipleReservationMetricConfig) bool {
	if reservationInList(reservation, config.AllowedOverlapReservations) {
		return true
	}
	for _, prefix := range config.AllowedOverlapReservationPrefixes {
		if strings.HasPrefix(reservation, prefix) {
			return true
		}
	}
	return false
}

func reservationInList(reservation string, reservations []string) bool {
	for _, candidate := range reservations {
		if reservation == candidate {
			return true
		}
	}
	return false
}
