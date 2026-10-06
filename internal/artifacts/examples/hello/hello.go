// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package hello

import (
	"fmt"
	"os"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/artifacts/runner"
)

type hello struct{}

func NewBinary() runner.BinaryRunner {
	return &hello{}
}

func (h *hello) Run() error {
	if len(os.Args) > 1 {
		fmt.Printf("Hello %s!\n", strings.Join(os.Args[1:], " "))
	} else {
		fmt.Println("Hello world!")
	}
	return nil
}
