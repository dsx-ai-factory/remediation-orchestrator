// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jirasm

import (
	"time"

	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

type Comment models.RequestCommentScheme

type User models.RequestAuthorScheme

func (c *Comment) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":   scriptrt.MakeStarValue("The id of the comment.", c.ID),
		"body": scriptrt.MakeStarValue("The content of the comment.", c.Body),
		"created": scriptrt.MakeStarValue("The id of the comment.", func() time.Time {
			if c.Created != nil {
				return time.Time(c.Created.ISO8601)
			}
			return time.Time{}
		}()),
		"public": scriptrt.MakeStarValue("Indicates the comment may be read by anyone.", c.Public),
		"author": scriptrt.MakeStarValue("Information about the author of the comment.", (*User)(c.Author)),
	}
}

func (a *User) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"email": scriptrt.MakeStarValue("the email address of the author.", a.EmailAddress),
		"name":  scriptrt.MakeStarValue("the name of the author.", a.DisplayName),
		"id":    scriptrt.MakeStarValue("the account id of the author.", a.AccountID),
	}
}
