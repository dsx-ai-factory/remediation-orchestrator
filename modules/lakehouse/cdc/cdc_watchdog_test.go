// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package cdc

import (
	"testing"
	"time"
)

// TestWDDecide covers the escalation ladder: warn/error thresholds, the
// never-kill-while-draining rule, the sustained-breach drop, lost-slot drop,
// and the idle notification.
func TestWDDecide(t *testing.T) {
	const budget = int64(1000)
	maxIdle := 10 * time.Minute
	t0 := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)

	obs := func(retained int64, confirmed uint64, active bool, walStatus string) slotObs {
		return slotObs{exists: true, active: active, walStatus: walStatus, retained: retained, confirmed: confirmed}
	}

	t.Run("absent slot resets state", func(t *testing.T) {
		st, act, _ := wdDecide(wdState{Breach: 2}, slotObs{}, budget, maxIdle, 3, t0)
		if act != wdNone || st.Breach != 0 {
			t.Fatalf("act=%v breach=%d, want none/0", act, st.Breach)
		}
	})

	t.Run("thresholds: none, warn at 50%, error at 80%", func(t *testing.T) {
		var st wdState
		st, act, _ := wdDecide(st, obs(100, 1, true, "reserved"), budget, maxIdle, 3, t0)
		if act != wdNone {
			t.Fatalf("under 50%%: act=%v, want none", act)
		}
		st, act, _ = wdDecide(st, obs(600, 2, true, "reserved"), budget, maxIdle, 3, t0.Add(time.Minute))
		if act != wdWarn {
			t.Fatalf("50-80%%: act=%v, want warn", act)
		}
		_, act, _ = wdDecide(st, obs(900, 3, true, "reserved"), budget, maxIdle, 3, t0.Add(2*time.Minute))
		if act != wdError {
			t.Fatalf("80%%+: act=%v, want error", act)
		}
	})

	t.Run("over budget but draining is never killed", func(t *testing.T) {
		var st wdState
		var act wdAction
		for i := range [5]int{} {
			// confirmed advances every poll → draining, breach must stay 0
			st, act, _ = wdDecide(st, obs(5000, uint64(10+i), true, "reserved"), budget, maxIdle, 3, t0.Add(time.Duration(i)*time.Minute))
			if act == wdDropBreach || act == wdDropLost {
				t.Fatalf("poll %d: dropped a draining slot", i)
			}
		}
		if st.Breach != 0 {
			t.Fatalf("breach=%d, want 0 while draining", st.Breach)
		}
	})

	t.Run("sustained over budget and stalled drops on Nth poll", func(t *testing.T) {
		// establish a confirmed high-water first
		st, _, _ := wdDecide(wdState{}, obs(100, 50, true, "reserved"), budget, maxIdle, 3, t0)
		for i := 1; i <= 2; i++ {
			var act wdAction
			st, act, _ = wdDecide(st, obs(5000, 50, false, "reserved"), budget, maxIdle, 3, t0.Add(time.Duration(i)*time.Minute))
			if act != wdError {
				t.Fatalf("poll %d: act=%v, want error (pre-drop)", i, act)
			}
		}
		_, act, _ := wdDecide(st, obs(5000, 50, false, "reserved"), budget, maxIdle, 3, t0.Add(3*time.Minute))
		if act != wdDropBreach {
			t.Fatalf("3rd stalled poll: act=%v, want dropBreach", act)
		}
	})

	t.Run("advance mid-breach resets the counter", func(t *testing.T) {
		st, _, _ := wdDecide(wdState{}, obs(100, 50, true, "reserved"), budget, maxIdle, 3, t0)
		st, _, _ = wdDecide(st, obs(5000, 50, false, "reserved"), budget, maxIdle, 3, t0.Add(time.Minute))
		st, _, _ = wdDecide(st, obs(5000, 51, true, "reserved"), budget, maxIdle, 3, t0.Add(2*time.Minute)) // advanced
		if st.Breach != 0 {
			t.Fatalf("breach=%d after advance, want 0", st.Breach)
		}
	})

	t.Run("lost slot drops immediately", func(t *testing.T) {
		_, act, _ := wdDecide(wdState{}, obs(100, 1, false, "lost"), budget, maxIdle, 3, t0)
		if act != wdDropLost {
			t.Fatalf("act=%v, want dropLost", act)
		}
	})

	t.Run("unreserved is an error", func(t *testing.T) {
		_, act, _ := wdDecide(wdState{}, obs(100, 1, true, "unreserved"), budget, maxIdle, 3, t0)
		if act != wdError {
			t.Fatalf("act=%v, want error", act)
		}
	})

	t.Run("idle slot holding WAL notifies but does not drop", func(t *testing.T) {
		st, _, _ := wdDecide(wdState{}, obs(100, 50, true, "reserved"), budget, maxIdle, 3, t0)
		_, act, _ := wdDecide(st, obs(100, 50, false, "reserved"), budget, maxIdle, 3, t0.Add(maxIdle+time.Minute))
		if act != wdError {
			t.Fatalf("act=%v, want error (idle notify)", act)
		}
	})

	t.Run("negative budget disables size ladder but keeps lost/idle", func(t *testing.T) {
		// -1 is the reachable "disabled" config: InitDefaults rewrites 0 to 2 GiB.
		st, act, _ := wdDecide(wdState{}, obs(1<<40, 1, true, "reserved"), -1, maxIdle, 3, t0)
		if act != wdNone {
			t.Fatalf("act=%v, want none with budget=-1", act)
		}
		_, act, _ = wdDecide(st, obs(1<<40, 1, false, "lost"), -1, maxIdle, 3, t0.Add(time.Minute))
		if act != wdDropLost {
			t.Fatalf("act=%v, want dropLost with budget=-1", act)
		}
	})

	t.Run("confirmed regression re-baselines instead of counting breach", func(t *testing.T) {
		// Establish a high-water, then the cluster is recreated: confirmed
		// restarts far below. Movement in EITHER direction is a live consumer.
		st, _, _ := wdDecide(wdState{}, obs(100, 50, true, "reserved"), budget, maxIdle, 3, t0)
		st, act, _ := wdDecide(st, obs(5000, 5, true, "reserved"), budget, maxIdle, 3, t0.Add(time.Minute))
		if act == wdDropBreach || st.Breach != 0 {
			t.Fatalf("act=%v breach=%d after regression, want no breach", act, st.Breach)
		}
		if st.LastConfirmed != 5 {
			t.Fatalf("lastConfirmed=%d, want re-baselined to 5", st.LastConfirmed)
		}
		// Still draining on the new timeline → still no breach.
		st, act, _ = wdDecide(st, obs(5000, 6, true, "reserved"), budget, maxIdle, 3, t0.Add(2*time.Minute))
		if act == wdDropBreach || st.Breach != 0 {
			t.Fatalf("act=%v breach=%d while draining post-regression", act, st.Breach)
		}
	})
}
