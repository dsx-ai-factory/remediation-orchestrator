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

import (
	"regexp"
	"strings"
)

type Event struct {
	Kind       ActionKind
	NodeID     string
	Command    string
	Service    string
	Attributes map[string]string
	// Control marks a command run on the Slurm control node. It reaches only
	// the scenarios of the nodes a Slurm update names or a chassis power
	// command targets with -H.
	Control bool
}

// CommandLine reconstructs the MCS command string from a command.execute cmd
// and args pair. Capture and replay share this representation so classification
// and sample matching see identical input; substring matching needs no shell
// quoting.
func CommandLine(cmd string, args []string) string {
	if len(args) == 0 {
		return cmd
	}
	return cmd + " " + strings.Join(args, " ")
}

func ClassifySSHCommand(nodeID, command string) Event {
	// Blank the reason so words in it, such as "healthcheck", do not pick the kind.
	lower := strings.ToLower(reasonRE.ReplaceAllString(command, "reason="))
	event := Event{
		Kind:       ActionSSHCommand,
		NodeID:     nodeID,
		Command:    command,
		Attributes: make(map[string]string),
	}
	switch {
	case strings.Contains(lower, "ipmitool") && strings.Contains(lower, "chassis power off"):
		event.Kind = ActionPowerOff
	case strings.Contains(lower, "ipmitool") && strings.Contains(lower, "chassis power on"):
		event.Kind = ActionPowerOn
	case strings.Contains(lower, "nvidia-smi") && (strings.Contains(lower, " -r") || strings.Contains(lower, "--gpu-reset")):
		event.Kind = ActionGPUReset
	case strings.Contains(lower, "nvidia-smi"):
		event.Kind = ActionNvidiaSMI
	case strings.Contains(lower, "healthcheck"):
		event.Kind = ActionHealthcheck
	case strings.Contains(lower, "dcgmi diag"):
		event.Kind = ActionDCGMIDiag
	case strings.Contains(lower, "sinfo"):
		event.Kind = ActionSinfo
	case strings.Contains(lower, "scontrol") && scontrolPingRE.MatchString(lower):
		event.Kind = ActionScontrolPing
	case strings.Contains(lower, "scontrol") && strings.Contains(lower, "show"):
		event.Kind = ActionScontrolShow
	case strings.Contains(lower, "scontrol") && strings.Contains(lower, "update") && strings.Contains(lower, "state=drain"):
		event.Kind = ActionSlurmDrain
	case strings.Contains(lower, "scontrol") && strings.Contains(lower, "update") && strings.Contains(lower, "state=down"):
		event.Kind = ActionSlurmDrain
	case strings.Contains(lower, "scontrol") && strings.Contains(lower, "update") &&
		(strings.Contains(lower, "state=alloc") || strings.Contains(lower, "state=allocated")):
		event.Kind = ActionSlurmDrain
	case strings.Contains(lower, "scontrol") && strings.Contains(lower, "update") &&
		(strings.Contains(lower, "state=resume") || strings.Contains(lower, "state=idle") || strings.Contains(lower, "state=undrain")):
		event.Kind = ActionSlurmResume
	case strings.Contains(lower, "scontrol") && strings.Contains(lower, "update") &&
		strings.Contains(lower, "nodename=") && strings.Contains(lower, "reason="):
		event.Kind = ActionSlurmReasonUpdate
	case strings.Contains(lower, "scontrol") && (strings.Contains(lower, "reservation=") || strings.Contains(lower, "reservationname=")) &&
		(strings.Contains(lower, " create ") || strings.Contains(lower, " update ") || strings.Contains(lower, " delete ")):
		event.Kind = ActionSlurmReservation
	case strings.Contains(lower, "systemctl") && (strings.Contains(lower, "status") || strings.Contains(lower, "is-active")):
		event.Kind = ActionServiceStatus
		event.Service = extractSystemctlService(lower)
	case strings.Contains(lower, "systemctl") && serviceCommandRE.MatchString(lower):
		event.Kind = ActionServiceRestart
		event.Service = extractSystemctlService(lower)
	default:
		event.Kind = ActionObservation
	}
	return event
}

// scontrolPingRE matches the ping subcommand only: a bare word match would also
// catch a name such as reservation=ping, and the invocation may carry flags
// before the verb
var scontrolPingRE = regexp.MustCompile(`\bscontrol\b[^;&|]*\sping(?:[\s>]|$)`)

var serviceCommandRE = regexp.MustCompile(`\bsystemctl\s+(restart|stop|start|status|is-active)\s+([a-z0-9_.@-]+)`)

func extractSystemctlService(command string) string {
	matches := serviceCommandRE.FindStringSubmatch(command)
	if len(matches) < 3 {
		return ""
	}
	return matches[2]
}
