// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package mcs

var defaultActions = []Action{
	{
		Name:                    "restart slurmd re-registers node",
		Kind:                    ActionServiceRestart,
		From:                    []StateID{"*"},
		Service:                 "slurmd",
		CommandsAny:             []string{"systemctl restart slurmd"},
		RequireSlurmState:       SlurmDown,
		RequireSlurmFlagsAbsent: []SlurmFlag{SlurmFlagDrain},
		OnSuccess: Effects{
			SetSlurmState:    SlurmIdle,
			ClearDrainReason: true,
			RecordAttempt:    "slurmd_restart",
		},
	},
}

func (c *ClusterState) applyDefaultActionLocked(node *NodeState, event Event) (ActionResult, bool, error) {
	for i := range defaultActions {
		action := &defaultActions[i]
		if !stateMatches(action.From, node.State) {
			continue
		}
		if !actionMatchesEvent(node, action, event) {
			continue
		}
		if !actionGuardMatches(node, action) {
			continue
		}

		from := node.State
		to, err := applyEffects(node, actionSuccessEffects(action), from)
		if err != nil {
			return ActionResult{}, false, err
		}
		c.reconcileReservationsLocked()
		return ActionResult{
			Matched:   true,
			Succeeded: true,
			Outcome:   ActionOutcomeSuccess,
			Name:      action.Name,
			Kind:      action.Kind,
			From:      from,
			To:        to,
		}, true, nil
	}
	return ActionResult{}, false, nil
}
