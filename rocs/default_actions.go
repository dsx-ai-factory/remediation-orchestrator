// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package rocs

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
