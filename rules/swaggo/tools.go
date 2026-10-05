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

/*
For go modules that are only used as tools see the following guide for this pattern:
https://github.com/golang/go/issues/25922#issuecomment-1038394599
*/

package tools

import (
	_ "github.com/swaggo/swag"
	_ "github.com/urfave/cli/v2"
	_ "sigs.k8s.io/yaml"
)
