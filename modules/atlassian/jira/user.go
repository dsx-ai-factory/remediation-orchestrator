// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package jira

import (
	"fmt"
	"strings"

	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// User is a Jira user found by email address. User fields accept the account
// ID on Jira Cloud and the username on Server and Data Center; an email address
// in a user field is ignored.
type User struct {
	AccountID   string
	Name        string
	DisplayName string
}

func (u *User) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"account_id":   scriptrt.MakeStarValue("The account ID that identifies the user on Jira Cloud. Empty on Server and Data Center.", u.AccountID),
		"name":         scriptrt.MakeStarValue("The username that identifies the user on Jira Server and Data Center. Empty on Cloud.", u.Name),
		"display_name": scriptrt.MakeStarValue("The user's display name.", u.DisplayName),
	}
}

// FindUser returns the active user whose email address is email.
func (conn *Connection) FindUser(ctx workflow.Context, email string) (*User, error) {
	result, err := executeFindUserByEmail(ctx, conn, email)
	if err != nil {
		return nil, err
	}
	return &User{AccountID: result.AccountID, Name: result.Name, DisplayName: result.DisplayName}, nil
}

// matchUserByEmail picks the active user whose email address is email from a
// user search. Jira matches the query as a prefix of display names and email
// addresses, so other users can appear in the results. Jira leaves out the
// address of a user whose profile hides it, while the full address still
// matches, so a lone result without an address is taken as that user. If that
// user is inactive, Jira leaves it out, and a lone active user whose hidden
// address only starts with email is returned instead; a hidden address cannot
// be read to rule this out.
func matchUserByEmail(users []*models.UserScheme, email string) (*models.UserScheme, error) {
	var matches []*models.UserScheme
	for _, user := range users {
		if user != nil && user.Active && strings.EqualFold(user.EmailAddress, email) {
			matches = append(matches, user)
		}
	}
	if len(matches) == 0 && len(users) == 1 && users[0] != nil && users[0].Active && users[0].EmailAddress == "" {
		matches = users
	}

	switch len(matches) {
	case 0:
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("no active Jira user with email address %q", email), "not found", nil)
	case 1:
		return matches[0], nil
	default:
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("%d active Jira users have email address %q", len(matches), email), "ambiguous", nil)
	}
}
