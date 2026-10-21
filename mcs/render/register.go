// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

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
