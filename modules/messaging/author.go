// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package messaging

import (
	"net/mail"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

// Author is the value type for the comment-rev "author" header.
type Author mail.Address

func (a *Author) String() string {
	if a == nil {
		return ""
	}
	return (*mail.Address)(a).String()
}

func (a *Author) Attrs() scriptrt.StarDict {
	var name, address string
	if a != nil {
		name, address = a.Name, a.Address
	}
	return scriptrt.StarDict{
		"name":    scriptrt.MakeStarValue("The author's display name.", name),
		"address": scriptrt.MakeStarValue("The author's email address.", address),
	}
}
