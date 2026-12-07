// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package render

import "github.com/dsx-ai-factory/remediation-orchestrator/rocs"

func RegisterDefaults(cluster *rocs.ClusterState) {
	cluster.RegisterRenderer(rocs.ActionHealthcheck, healthcheckJSON)
	cluster.RegisterRenderer(rocs.ActionScontrolShow, scontrolShow)
	cluster.RegisterRenderer(rocs.ActionNvidiaSMI, nvidiaSMI)
	cluster.RegisterRenderer(rocs.ActionSinfo, sinfo)
	cluster.RegisterRenderer(rocs.ActionScontrolPing, scontrolPing)
	cluster.RegisterRenderer(rocs.ActionServiceRestart, serviceCommand)
	cluster.RegisterRenderer(rocs.ActionServiceStatus, serviceCommand)
	cluster.RegisterRenderer(rocs.ActionSlurmReservation, slurmUpdate)
	cluster.RegisterRenderer(rocs.ActionSlurmDrain, slurmUpdate)
	cluster.RegisterRenderer(rocs.ActionSlurmResume, slurmUpdate)
	cluster.RegisterRenderer(rocs.ActionSlurmReasonUpdate, slurmUpdate)
	cluster.RegisterRenderer(rocs.ActionDCGMIDiag, dcgmiDiag)
	cluster.RegisterRenderer(rocs.ActionGPUReset, gpuReset)
	cluster.RegisterFallbackRenderer(passthrough)
}
