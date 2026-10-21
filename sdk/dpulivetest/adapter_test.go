// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package dpulivetest

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSiteAdapterProtocol(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"valid", "missing-counters", "null-counter", "trailing", "invalid", "too-large", "exit"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("DPU_ADAPTER_FIXTURE", mode)
			l := &Live{cfg: Config{Adapter: []string{executable, "-test.run=^TestSiteAdapterFixtureProcess$"}}}
			snapshot, err := l.Adapter(t.Context(), AdapterRequest{Operation: "observe"})
			if (err == nil) != (mode == "valid") {
				t.Fatalf("mode=%s error=%v", mode, err)
			}
			if mode == "valid" && snapshot.Revision != "fixture-revision" {
				t.Fatal("valid snapshot lost revision")
			}
			if err != nil && strings.Contains(err.Error(), "fixture-secret") {
				t.Fatal("adapter stderr leaked into evidence")
			}
		})
	}
}

func TestSiteAdapterFixtureProcess(t *testing.T) {
	mode := os.Getenv("DPU_ADAPTER_FIXTURE")
	if mode == "" {
		return
	}
	s := Snapshot{Revision: "fixture-revision", DataHall: "test-hall", SiteID: "site", HostID: "host", DpuIDs: []string{"dpu"}, ObservedAt: time.Now()}
	raw, err := json.Marshal(s)
	if err != nil {
		os.Exit(2)
	}
	switch mode {
	case "missing-counters":
		var object map[string]any
		if json.Unmarshal(raw, &object) != nil {
			os.Exit(2)
		}
		delete(object, "power_submissions")
		raw, err = json.Marshal(object)
	case "null-counter":
		raw = []byte(strings.Replace(string(raw), `"power_submissions":0`, `"power_submissions":null`, 1))
	case "trailing":
		raw = append(raw, []byte(` {"extra":true}`)...)
	case "invalid":
		raw = []byte("invalid JSON")
	case "too-large":
		raw = []byte(strings.Repeat("x", 1024*1024+1))
	case "exit":
		fmt.Fprint(os.Stderr, "fixture-secret")
		os.Exit(3)
	}
	if err != nil {
		os.Exit(2)
	}
	if _, err := os.Stdout.Write(raw); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}
