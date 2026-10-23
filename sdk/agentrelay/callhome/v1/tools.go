// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build tools
// +build tools

// The go_grpc compiler for this proto runs protoc-gen-go-grpc, which no Go code
// imports. This import keeps the generator's version in go.mod.
package v1

import (
	_ "google.golang.org/grpc/cmd/protoc-gen-go-grpc"
)
