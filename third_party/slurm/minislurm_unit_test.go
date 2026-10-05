// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurm

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestValidateImage(t *testing.T) {
	for _, tt := range []struct {
		image   string
		wantErr bool
	}{
		{image: "", wantErr: true},
		{image: "default", wantErr: true},
		{image: "minislurm:local"},
	} {
		t.Run(tt.image, func(t *testing.T) {
			err := ValidateImage(tt.image)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateImage(%q) = %v, want error %v", tt.image, err, tt.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), "-image=minislurm:local") {
				t.Fatalf("error should explain how to supply an image: %v", err)
			}
		})
	}
}

func TestWorkersReady(t *testing.T) {
	for _, tt := range []struct {
		name    string
		output  string
		workers int
		ready   bool
	}{
		{name: "one worker with unused configured nodes", output: "worker-1 idle\nworker-2 unknown\n", workers: 1, ready: true},
		{name: "all requested workers", output: "worker-1 idle\nworker-2 idle\nworker-2 idle\n", workers: 2, ready: true},
		{name: "missing requested worker", output: "worker-1 idle\nworker-3 idle\n", workers: 2},
		{name: "drained worker", output: "worker-1 idle\nworker-2 drained\n", workers: 2},
		{name: "empty output", workers: 1},
		{name: "malformed output", output: "worker-1\n", workers: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, msg := workersReady(tt.output, tt.workers)
			if got != tt.ready {
				t.Fatalf("workersReady = %v (%s), want %v", got, msg, tt.ready)
			}
		})
	}
}

func TestValidateEmbeddedImage(t *testing.T) {
	original := minislurmOciTarball
	t.Cleanup(func() { minislurmOciTarball = original })
	minislurmOciTarball = "test-embedded-image.tar"
	for _, image := range []string{"", "default"} {
		if err := ValidateImage(image); err != nil {
			t.Fatalf("existing embedded-image selection %q rejected: %v", image, err)
		}
	}
}

func TestHostIP(t *testing.T) {
	ms := NewMiniSlurm("test", 1, "minislurm:local", 0)
	if got := ms.hostIP().String(); got != "0.0.0.0" {
		t.Fatalf("library binding = %s, want existing wildcard default", got)
	}
	ms.LoopbackOnly = true
	if got := ms.hostIP().String(); got != "127.0.0.1" {
		t.Fatalf("local binding = %s, want loopback", got)
	}
}

func TestReadinessCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ms := NewMiniSlurm("test", 1, "minislurm:local", 0)
	ms.ctx = ctx
	if err := ms.WaitForReady(time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("WaitForReady on canceled context = %v", err)
	}
	if err := ms.waitForControllerReady(time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("waitForControllerReady on canceled context = %v", err)
	}
}
