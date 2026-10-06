// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package ocicompute

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
)

const (
	ComputeHostSignalKind               = "ocicompute.compute_host"
	compartmentOCIDSignalKey            = "compartment_ocid"
	computeGpuMemoryFabricOCIDSignalKey = "compute_gpu_memory_fabric_ocid"
)

func (m *Module) createComputeHostPoller(w worker.Worker, sig *signalstore.Module, pollInterval time.Duration, pollerModuleName string) {
	reg := sig.RegisterPollerWorkflow(w, pollerModuleName, ComputeHostSignalKind, m.computeHostSignalFilter, pollInterval, nil)
	m.computeHostPollerReg = reg
	m.createComputeHostSignalFn = reg.CreateSignalFn
	m.removeComputeHostSignalFn = reg.RemoveSignalFn
}

// computeHostSignalFilter filters out which signals of the ocicompute.compute_host kind to send to workflows
// that are waiting for a compute host to be available. It queries for available and healthy compute hosts
// and then assigns them to waiting workflows in order of signal creation time.
func (m *Module) computeHostSignalFilter(ctx workflow.Context, args signalstore.SignalFilterArgs) (*signalstore.SignalFilterResult, error) {
	l := workflow.GetLogger(ctx)
	gmfMap := make(map[string][]signalstore.Signal)

	for _, signal := range args.Signals {
		compartment, ok := signal.Metadata[compartmentOCIDSignalKey]
		if !ok {
			continue
		}
		gmf, ok := signal.Metadata[computeGpuMemoryFabricOCIDSignalKey]
		if !ok {
			continue
		}
		// group by compartment and gpu memory fabric
		key := fmt.Sprintf("%s/%s", compartment, gmf)
		gmfMap[key] = append(gmfMap[key], signal)
	}

	filtered := make([]signalstore.Signal, 0)

	for _, key := range workflow.DeterministicKeys(gmfMap) {
		signals := gmfMap[key]
		compartment := strings.Split(key, "/")[0]
		gmf := strings.Split(key, "/")[1]

		hosts, err := m.getAvailableComputeHostsFn(ctx, getAvailableComputeHostsArgs{
			CompartmentOCID:            compartment,
			ComputeGpuMemoryFabricOCID: gmf,
		}).Get(ctx)
		if err != nil {
			l.Error("failed to get available compute hosts", "error", err, "compartment", compartment, "gmf", gmf)
			continue
		}

		// sort by creation time
		slices.SortFunc(signals, func(a, b signalstore.Signal) int {
			if a.CreatedAt.Before(b.CreatedAt) {
				return -1
			} else if a.CreatedAt.After(b.CreatedAt) {
				return 1
			}
			return 0
		})

		// only return up to the number of available hosts
		size := len(hosts.ComputeHostIDs)
		if len(signals) < size {
			size = len(signals)
		}
		filtered = append(filtered, signals[:size]...)
	}

	return &signalstore.SignalFilterResult{
		Filtered: filtered,
	}, nil
}
