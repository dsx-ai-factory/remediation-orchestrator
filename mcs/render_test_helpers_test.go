// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcs_test

import (
	"encoding/json"
	"strings"
	"testing"

	. "github.com/dsx-ai-factory/remediation-orchestrator/mcs"
)

func assertResponse(t *testing.T, response CommandResponse, wantStdout string, wantExit int) {
	t.Helper()
	if response.ExitCode != wantExit {
		t.Fatalf("ExitCode = %d, want %d; response=%+v", response.ExitCode, wantExit, response)
	}
	if wantStdout != "" && !strings.Contains(response.Stdout, wantStdout) {
		t.Fatalf("Stdout = %q, want substring %q", response.Stdout, wantStdout)
	}
	if wantStdout == "" && response.Stdout != "" {
		t.Fatalf("Stdout = %q, want empty", response.Stdout)
	}
}

func gpuTableLine(stdout string, gpuLabel string) string {
	for _, line := range strings.Split(stdout, "\n") {
		if strings.Contains(line, gpuLabel) {
			return line
		}
	}
	return ""
}

func assertHealthcheckSchema(t *testing.T, stdout string, wantChecksCount int, wantFailCount int, wantFailedCheck string) {
	t.Helper()
	var payload struct {
		ChecksCount  int      `json:"checks_count"`
		FailCount    int      `json:"fail_count"`
		Summary      string   `json:"summary"`
		PassedChecks []string `json:"passed_checks"`
		FailedDetail []struct {
			Name   string `json:"name"`
			Error  any    `json:"error"`
			Action string `json:"action"`
		} `json:"failed_detail"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("healthcheck JSON = %q: %v", stdout, err)
	}
	if payload.ChecksCount != wantChecksCount {
		t.Fatalf("checks_count = %d, want %d", payload.ChecksCount, wantChecksCount)
	}
	if payload.FailCount != wantFailCount {
		t.Fatalf("fail_count = %d, want %d", payload.FailCount, wantFailCount)
	}
	if payload.Summary == "" {
		t.Fatalf("summary should be populated: %q", stdout)
	}
	if payload.ChecksCount > payload.FailCount && len(payload.PassedChecks) == 0 {
		t.Fatalf("passed_checks should be populated when checks_count > fail_count: %q", stdout)
	}
	if wantFailedCheck == "" {
		if len(payload.FailedDetail) != 0 {
			t.Fatalf("failed_detail = %#v, want empty", payload.FailedDetail)
		}
		return
	}
	if len(payload.FailedDetail) != wantFailCount {
		t.Fatalf("failed_detail length = %d, want %d", len(payload.FailedDetail), wantFailCount)
	}
	if payload.FailedDetail[0].Name != wantFailedCheck {
		t.Fatalf("failed_detail[0].name = %q, want %q", payload.FailedDetail[0].Name, wantFailedCheck)
	}
	if payload.FailedDetail[0].Error == nil {
		t.Fatalf("failed_detail[0].error should be populated: %#v", payload.FailedDetail[0])
	}
}
