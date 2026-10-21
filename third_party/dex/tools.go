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

// The dex image builds @com_github_dexidp_dex//cmd/dex, which no Go code imports.
// These imports keep dex, the dependencies of its server and storage backends,
// and the command's own dependencies in go.mod.
package tools

import (
	_ "github.com/dexidp/dex/server"
	_ "github.com/dexidp/dex/storage/ent"
	_ "github.com/dexidp/dex/storage/etcd"
	_ "github.com/dexidp/dex/storage/kubernetes"
	_ "github.com/dexidp/dex/storage/memory"
	_ "github.com/dexidp/dex/storage/sql"
	_ "github.com/fsnotify/fsnotify"
	_ "github.com/grpc-ecosystem/go-grpc-prometheus"
	_ "github.com/spf13/cobra"
)
