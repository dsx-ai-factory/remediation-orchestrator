// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package atlassian

import (
	"errors"
	"fmt"

	"github.com/ctreminiom/go-atlassian/v2/service/common"

	"github.com/dsx-ai-factory/remediation-orchestrator/moduleloader/secret_loader"
)

type BasicAuthentication struct {
	Username string `json:"username,omitempty"  yaml:"username,omitempty"  toml:"username,omitempty"`
	Password string `json:"password,omitempty"  yaml:"password,omitempty"  toml:"password,omitempty"`
}

type BearerAuthentication struct {
	Token string `json:"token,omitempty"  yaml:"token,omitempty"  toml:"token,omitempty"`
}

type Authentication struct {
	Basic  *BasicAuthentication  `json:"basic,omitempty"  yaml:"basic,omitempty"  toml:"basic,omitempty"`
	Bearer *BearerAuthentication `json:"bearer,omitempty"  yaml:"bearer,omitempty"  toml:"bearer,omitempty"`
}

func (a Authentication) Configure(auth common.Authentication) error {
	if a.Bearer != nil {
		resolvedToken, err := secret_loader.ResolveSecret(a.Bearer.Token)
		if err != nil {
			return fmt.Errorf("failed to resolve bearer token: %w", err)
		}
		auth.SetBearerToken(resolvedToken)
		return nil
	}
	if a.Basic != nil {
		resolvedPassword, err := secret_loader.ResolveSecret(a.Basic.Password)
		if err != nil {
			return fmt.Errorf("failed to resolve basic password: %w", err)
		}
		auth.SetBasicAuth(a.Basic.Username, resolvedPassword)
		return nil
	}
	return errors.New("no authentication specified")
}

func (a Authentication) Validate() error {
	if a.Basic == nil && a.Bearer == nil {
		return errors.New("an authentication method must be specified")
	}
	return nil
}
