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

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
)

func nvidiaSMI(ctx mcs.RenderContext) (mcs.CommandResponse, bool, error) {
	lower := strings.ToLower(ctx.Event.Command)
	switch {
	case strings.Contains(lower, "-l") && strings.Contains(lower, "wc -l"):
		return mcs.CommandResponse{Stdout: fmt.Sprintf("%d\n", ctx.Node.GPUCount)}, true, nil
	case strings.Contains(lower, "-l"):
		var lines []string
		for gpu := 0; gpu < ctx.Node.GPUCount; gpu++ {
			lines = append(lines, fmt.Sprintf("GPU %d: %s (UUID: GPU-SIM-%s-%d)", gpu, gpuModel(ctx.Node), ctx.Node.ID, gpu))
		}
		return mcs.CommandResponse{Stdout: strings.Join(lines, "\n") + "\n"}, true, nil
	case strings.Contains(lower, "--query-gpu=count"):
		return mcs.CommandResponse{Stdout: fmt.Sprintf("%d\n", ctx.Node.GPUCount)}, true, nil
	case strings.Contains(lower, "--query-gpu=name,driver_version"):
		var lines []string
		for gpu := 0; gpu < ctx.Node.GPUCount; gpu++ {
			lines = append(lines, fmt.Sprintf("%s, 555.00.00", gpuModel(ctx.Node)))
		}
		return mcs.CommandResponse{Stdout: strings.Join(lines, "\n") + "\n"}, true, nil
	case strings.Contains(lower, "--query-gpu=name"):
		var lines []string
		for gpu := 0; gpu < ctx.Node.GPUCount; gpu++ {
			lines = append(lines, gpuModel(ctx.Node))
		}
		return mcs.CommandResponse{Stdout: strings.Join(lines, "\n") + "\n"}, true, nil
	case strings.Contains(lower, "nvlink") && strings.Contains(lower, "-s"):
		return mcs.CommandResponse{Stdout: renderNVLinkStatus(ctx.Node)}, true, nil
	case strings.Contains(lower, "-q"):
		return mcs.CommandResponse{Stdout: renderNvidiaSMIQuery(ctx.Node)}, true, nil
	default:
		return mcs.CommandResponse{Stdout: renderNvidiaSMITable(ctx.Node)}, true, nil
	}
}

func gpuReset(ctx mcs.RenderContext) (mcs.CommandResponse, bool, error) {
	var lines []string
	for gpu := 0; gpu < ctx.Node.GPUCount; gpu++ {
		lines = append(lines, fmt.Sprintf("GPU %d was successfully reset.", gpu))
	}
	return mcs.CommandResponse{Stdout: strings.Join(lines, "\n") + "\n"}, true, nil
}

func dcgmiDiag(ctx mcs.RenderContext) (mcs.CommandResponse, bool, error) {
	scope := gpuFailureScopeForNode(ctx.Node)
	if scope.hasAny() {
		detail := "simulated GPU fault"
		if len(scope.affected) > 0 {
			detail = fmt.Sprintf("simulated GPU fault on %s", renderGPUList(scope.affected))
		}
		return mcs.CommandResponse{
			Stdout:   fmt.Sprintf("DCGM Diagnostic: Fail (%s)\n", detail),
			ExitCode: 1,
		}, true, nil
	}
	return mcs.CommandResponse{Stdout: "DCGM Diagnostic: Pass\n"}, true, nil
}

func renderNvidiaSMITable(node mcs.NodeState) string {
	scope := gpuFailureScopeForNode(node)
	var b strings.Builder
	fmt.Fprintf(&b, "+-----------------------------------------------------------------------------+\n")
	fmt.Fprintf(&b, "| NVIDIA-SMI 555.00.00              Driver Version: 555.00.00                 |\n")
	fmt.Fprintf(&b, "+-----------------------------------------------------------------------------+\n")
	for gpu := 0; gpu < node.GPUCount; gpu++ {
		status := "OK"
		temp := "35C"
		mem := "0MiB"
		if scope.isGPUAffected(gpu) {
			status = "ERR"
			temp = "95C"
			mem = "0MiB"
		}
		fmt.Fprintf(&b, "| GPU %d  %-24s  %s  %s  %s |\n", gpu, gpuModel(node), status, temp, mem)
	}
	fmt.Fprintf(&b, "+-----------------------------------------------------------------------------+\n")
	return b.String()
}

func renderNvidiaSMIQuery(node mcs.NodeState) string {
	return fmt.Sprintf("==============NVSMI LOG==============\nAttached GPUs                       : %d\nProduct Name                        : %s\nGPU Recovery Action                 : %s\n", node.GPUCount, gpuModel(node), gpuRecoveryAction(node))
}

func renderNVLinkStatus(node mcs.NodeState) string {
	scope := gpuFailureScopeForNode(node)
	var b strings.Builder
	for gpu := 0; gpu < node.GPUCount; gpu++ {
		state := "Active"
		if scope.isGPUAffected(gpu) {
			state = "Inactive"
		}
		fmt.Fprintf(&b, "GPU %d NVLink 0: %s\n", gpu, state)
	}
	return b.String()
}

func gpuModel(node mcs.NodeState) string {
	if node.GPUModel == "" {
		return "NVIDIA H100"
	}
	return node.GPUModel
}

func gpuRecoveryAction(node mcs.NodeState) string {
	if gpuFailureScopeForNode(node).hasAny() {
		return "Reset"
	}
	return "None"
}

func hasGPUFailure(node mcs.NodeState) bool {
	return gpuFailureScopeForNode(node).hasAny()
}

func checkContains(node mcs.NodeState, needle string) bool {
	for check := range node.FailingChecks {
		if strings.Contains(check, needle) {
			return true
		}
	}
	return false
}

type gpuFailureScope struct {
	affected map[int]bool
	global   bool
}

func (s gpuFailureScope) hasAny() bool {
	return s.global || len(s.affected) > 0
}

func (s gpuFailureScope) isGlobalOnly() bool {
	return s.global && len(s.affected) == 0
}

func (s gpuFailureScope) isGPUAffected(gpu int) bool {
	return s.affected[gpu] || s.isGlobalOnly()
}

func gpuFailureScopeForNode(node mcs.NodeState) gpuFailureScope {
	scope := gpuFailureScope{affected: make(map[int]bool)}
	for gpu := range node.FaultedGPUs {
		addGPUIndex(scope.affected, node, gpu)
	}
	for _, fault := range node.Faults {
		if !isGPUFault(fault) {
			continue
		}
		before := len(scope.affected)
		addGPUIndexesFromText(scope.affected, node, fault.ID)
		addGPUIndexesFromText(scope.affected, node, fault.Component)
		for key, value := range fault.Metadata {
			switch strings.ToLower(key) {
			case "gpu", "gpu_index", "gpu_id", "index":
				addGPUIndexesFromText(scope.affected, node, value)
			}
		}
		if len(scope.affected) == before {
			scope.global = true
		}
	}
	for check := range node.FailingChecks {
		if !isGPUCheck(check) {
			continue
		}
		before := len(scope.affected)
		addGPUIndexesFromText(scope.affected, node, check)
		if detail, ok := node.FailedDetails[check]; ok {
			addGPUIndexesFromText(scope.affected, node, detail.Name)
			addGPUIndexesFromText(scope.affected, node, detail.Error)
			for _, err := range detail.Errors {
				addGPUIndexesFromText(scope.affected, node, err)
			}
		}
		if len(scope.affected) == before {
			scope.global = true
		}
	}
	return scope
}

func isGPUFault(fault mcs.Fault) bool {
	return mcs.IsGPUFault(fault)
}

func isGPUCheck(check string) bool {
	return isGPUText(check)
}

func isGPUText(value string) bool {
	lower := strings.ToLower(value)
	return strings.Contains(lower, "gpu") || strings.Contains(lower, "nvlink") || strings.Contains(lower, "xid")
}

var gpuIndexRE = regexp.MustCompile(`(?i)\bgpu\s*([0-9]+)\b`)

func addGPUIndexesFromText(indexes map[int]bool, node mcs.NodeState, value string) {
	value = strings.TrimSpace(value)
	if value == "" {
		return
	}
	if gpu, err := strconv.Atoi(value); err == nil {
		addGPUIndex(indexes, node, gpu)
		return
	}
	for _, match := range gpuIndexRE.FindAllStringSubmatch(value, -1) {
		if len(match) < 2 {
			continue
		}
		gpu, err := strconv.Atoi(match[1])
		if err == nil {
			addGPUIndex(indexes, node, gpu)
		}
	}
}

func addGPUIndex(indexes map[int]bool, node mcs.NodeState, gpu int) {
	if gpu < 0 {
		return
	}
	if node.GPUCount > 0 && gpu >= node.GPUCount {
		return
	}
	indexes[gpu] = true
}

func renderGPUList(indexes map[int]bool) string {
	gpus := make([]int, 0, len(indexes))
	for gpu := range indexes {
		gpus = append(gpus, gpu)
	}
	sort.Ints(gpus)
	parts := make([]string, 0, len(gpus))
	for _, gpu := range gpus {
		parts = append(parts, fmt.Sprintf("GPU%d", gpu))
	}
	return strings.Join(parts, ", ")
}
