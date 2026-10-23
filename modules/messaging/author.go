// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"net/mail"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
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
