// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

//go:build tools
// +build tools

// The go_grpc compiler for this proto runs protoc-gen-go-grpc, which no Go code
// imports. This import keeps the generator's version in go.mod.
package v1

import (
	_ "google.golang.org/grpc/cmd/protoc-gen-go-grpc"
)
