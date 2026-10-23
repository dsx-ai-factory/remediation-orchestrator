// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package render

import "github.com/dsx-ai-factory/remediation-orchestrator/mcs"

func RegisterDefaults(cluster *mcs.ClusterState) {
	cluster.RegisterRenderer(mcs.ActionHealthcheck, healthcheckJSON)
	cluster.RegisterRenderer(mcs.ActionScontrolShow, scontrolShow)
	cluster.RegisterRenderer(mcs.ActionNvidiaSMI, nvidiaSMI)
	cluster.RegisterRenderer(mcs.ActionSinfo, sinfo)
	cluster.RegisterRenderer(mcs.ActionScontrolPing, scontrolPing)
	cluster.RegisterRenderer(mcs.ActionServiceRestart, serviceCommand)
	cluster.RegisterRenderer(mcs.ActionServiceStatus, serviceCommand)
	cluster.RegisterRenderer(mcs.ActionSlurmReservation, slurmUpdate)
	cluster.RegisterRenderer(mcs.ActionSlurmDrain, slurmUpdate)
	cluster.RegisterRenderer(mcs.ActionSlurmResume, slurmUpdate)
	cluster.RegisterRenderer(mcs.ActionSlurmReasonUpdate, slurmUpdate)
	cluster.RegisterRenderer(mcs.ActionDCGMIDiag, dcgmiDiag)
	cluster.RegisterRenderer(mcs.ActionGPUReset, gpuReset)
	cluster.RegisterFallbackRenderer(veracity)
	cluster.RegisterFallbackRenderer(passthrough)
}
