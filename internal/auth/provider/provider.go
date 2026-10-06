// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package provider

import (
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
)

// Provider resolves identity from an HTTP request. A handled result with no
// authentication explicitly represents a recognized but rejected credential.
type Provider interface {
	Authenticate(r *http.Request) (auth *token.Authentication, handled bool)
}

// Chain evaluates providers in order until one handles the request.
type Chain []Provider

// Authenticate returns the authentication from the first provider that handles
// the request. A rejected credential and no matching credential both return nil.
func (c Chain) Authenticate(r *http.Request) *token.Authentication {
	for _, p := range c {
		if auth, handled := p.Authenticate(r); handled {
			return auth
		}
	}
	return nil
}
