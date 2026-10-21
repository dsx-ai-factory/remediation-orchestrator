// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package insights

// Irregularity type constants
const (
	IrregularityNoWorkflow                   = "NO_WORKFLOW"
	IrregularityUnattended                   = "UNATTENDED"
	IrregularityHealthy                      = "HEALTHY"
	IrregularityProtracted                   = "PROTRACTED"
	IrregularityNotPickedUp                  = "NOT_PICKED_UP"
	IrregularityNoReasonTag                  = "NO_REASON_TAG"
	IrregularityResidualReasonTag            = "RESIDUAL_REASON_TAG"
	IrregularityResidualWorkflow             = "RESIDUAL_WORKFLOW"
	IrregularityMaintenanceOwnershipConflict = "MAINTENANCE_OWNERSHIP_CONFLICT"

	// Deprecated
	IrregularityAllocated      = "ALLOCATED"       // deprecated
	IrregularityClosedWorkflow = "CLOSED_WORKFLOW" // deprecated
)

// RemediationStep is a templatable command shown in irregularity dialogs.
// Template placeholders like {{.Hostname}} are resolved per-host via JavaScript.
type RemediationStep struct {
	Label    string
	Template string
}

// IrregularityInfo contains detailed information about an irregularity type
type IrregularityInfo struct {
	Name             string
	Description      string
	PossibleCauses   []string
	Remediation      string
	RemediationSteps []RemediationStep
}

// AllIrregularityTypes contains all active irregularity types
var AllIrregularityTypes = []string{
	IrregularityNoWorkflow,
	IrregularityUnattended,
	IrregularityHealthy,
	IrregularityProtracted,
	IrregularityNotPickedUp,
	IrregularityNoReasonTag,
	IrregularityResidualReasonTag,
	IrregularityResidualWorkflow,
	IrregularityMaintenanceOwnershipConflict,
}

// IrregularityDetails provides comprehensive information for each irregularity type
var IrregularityDetails = map[string]IrregularityInfo{
	IrregularityNoWorkflow: {
		Name:        "NO_WORKFLOW",
		Description: "History records indicate that the node is undergoing a workflow, but a Temporal workflow was not found or is closed.",
		PossibleCauses: []string{
			"The history records are incorrect - an EXITED_BREAKFIX was not recorded",
			"The Temporal workflow was canceled or terminated and has not restarted to pick up the node again",
		},
		Remediation: "If the node is broken, figure out why the workflow has not restarted. It could be due to a Slurm reservation or drain reason that excludes the node. Note that an automation marker should not be a reason for exclusion. If the node is healthy, close the breakfix history with history.close_breakfix(<breakfix ID>).",
	},
	IrregularityUnattended: {
		Name:        "UNATTENDED",
		Description: "An unattended node (NOT managed by automation) is undergoing a breakfix workflow.",
		PossibleCauses: []string{
			"The attendance ruleset in the config of the insights module is incorrect",
			"The node was moved into another reservation or its drain reason was changed manually, after it had entered the breakfix cycle",
		},
		Remediation: "Review the attendance rules configuration and ensure the node's reservation/drain reason aligns with automation policies.",
	},
	IrregularityHealthy: {
		Name:        "HEALTHY",
		Description: "A healthy node (ALLOCATED/MIXED/IDLE) is undergoing a breakfix workflow.",
		PossibleCauses: []string{
			"The workflow errored out after RESUME-ing the node in Slurm and a ticket was created",
			"The workflow got stuck after RESUME-ing the node in Slurm",
		},
		Remediation: "Check the node's history and workflow. If a ticket is pending, just close it by moving the node to production. If the workflow is stuck, close the breakfix history via REPL by using history.close_breakfix(<breakfix ID>) and terminate the workflow.",
	},
	IrregularityProtracted: {
		Name:        "PROTRACTED",
		Description: "A node is assigned to AUTOMATION for more than 12 hours.",
		PossibleCauses: []string{
			"The workflow is timing out on an operation",
			"The workflow is stuck in a loop, repeating an operation",
			"Validation takes longer than expected",
		},
		Remediation: "Investigate the workflow execution to identify stuck operations or loops. Consider terminating and restarting the workflow if necessary.",
	},
	IrregularityNotPickedUp: {
		Name:        "NOT_PICKED_UP",
		Description: "A DOWN node hasn't been picked up for more than 3 hours since the last busy time.",
		PossibleCauses: []string{
			"The node has a [TAG] in its Slurm drain reason",
			"The node is in fact picked up and there is a workflow running on it, but an ENTERED_BREAKFIX was not recorded",
			"The node has been IDLE for a while before it got drained, and so crossed the 3 hour mark",
		},
		Remediation: "Check if the node has exclusion tags or if history events are missing. Verify workflow status.",
	},
	IrregularityNoReasonTag: {
		Name:        "NO_REASON_TAG",
		Description: "A node is undergoing a breakfix workflow but is missing the configured automation marker in the Slurm drain reason. This is not a serious issue. The workflow is not going to fail because of this.",
		PossibleCauses: []string{
			"The drain reason was tampered with by some other tool or person and the automation marker was removed",
			"The workflow errored out after removing the automation marker and is stuck",
		},
		Remediation: "Double check that the node is in an active Temporal workflow. If so, use the REPL UI to run the command below.",
	},
	IrregularityResidualReasonTag: {
		Name:        "RESIDUAL_REASON_TAG",
		Description: "A node has the configured automation marker in its drain reason, but it is not undergoing a breakfix workflow.",
		PossibleCauses: []string{
			"The drain reason was tampered with by some other tool or person and the automation marker was added",
			"The workflow failed to clear the automation marker, did not detect an error, and quit",
		},
		Remediation: "Look at the last Temporal workflow of this node and see why the node was left in this state. Did it error out somewhere? File a ticket with whatever evidence you find. Then, assuming that ops did not take special interest in this node, you can remove the automation marker from the drain reason using scontrol and let the node recycle. You will likely see the node shift temporarily to NOT_PICKED_UP. Check an hour later to see that it was picked up.",
	},
	IrregularityResidualWorkflow: {
		Name:        "RESIDUAL_WORKFLOW",
		Description: "A Temporal workflow is running on the node, but the history records do not reflect that.",
		PossibleCauses: []string{
			"A new workflow errored out before recording the ENTERED_BREAKFIX event",
		},
		Remediation: "Create an ENTERED_BREAKFIX event manually with an occurred time of a few seconds before the orphaned history events. Then, update the breakfix IDs of all orphaned events to the breakfix ID generated for the new ENTERED_BREAKFIX event.",
	},
	IrregularityMaintenanceOwnershipConflict: {
		Name:        "MAINTENANCE_OWNERSHIP_CONFLICT",
		Description: "GCP reports ONGOING maintenance while another owner controls the node through its Slurm drain tags.",
		PossibleCauses: []string{
			"GCP started maintenance while an engineer or operator was already working on the node",
			"A prior maintenance workflow did not finish before another owner changed the drain reason",
		},
		Remediation: "Confirm the active GCP maintenance and coordinate with the owner represented by the existing Slurm tag. Do not replace that tag or reservation; close the breakfix history after the ownership conflict is resolved.",
	},
	IrregularityAllocated: {
		Name:        "ALLOCATED",
		Description: "Deprecated irregularity type. This should no longer appear in new data.",
	},
	IrregularityClosedWorkflow: {
		Name:        "CLOSED_WORKFLOW",
		Description: "Deprecated irregularity type. This should no longer appear in new data.",
	},
}
