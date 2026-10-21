// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package identity models the actor and tenant context associated with work.
package identity

type Type string

const (
	TypeUser     Type = "user"
	TypeWorkflow Type = "workflow"
)

type Identity struct {
	Type Type `json:"type"`
	TenantIdentity
	ActorID   string `json:"actor_id"`
	SessionID string `json:"session_id,omitempty"`
}

type TenantIdentity struct {
	TenantUUID string `json:"tenant_uuid,omitempty"`
	TenantID   string `json:"tenant_id,omitempty"`
}

func (i Identity) Valid() bool {
	switch i.Type {
	case TypeUser, TypeWorkflow:
		return i.ActorID != ""
	default:
		return false
	}
}

func (i Identity) IsZero() bool {
	return i == Identity{}
}

// ForUser does not validate actorID; propagation and consumer boundaries use
// Valid to decide whether an empty actor should be ignored or rejected.
func ForUser(actorID, sessionID string) Identity {
	return Identity{
		Type:      TypeUser,
		ActorID:   actorID,
		SessionID: sessionID,
	}
}

// ForWorkflow identifies automated work by its stable workflow name. It does not validate
// actorID; propagation and consumer boundaries use Valid to ignore or reject an empty actor.
func ForWorkflow(actorID string) Identity {
	return Identity{
		Type:    TypeWorkflow,
		ActorID: actorID,
	}
}

func (i Identity) WithTenant(tenant TenantIdentity) Identity {
	i.TenantIdentity = tenant
	return i
}

func (i Identity) WithMissingTenantFields(tenant TenantIdentity) Identity {
	if i.TenantUUID == "" {
		i.TenantUUID = tenant.TenantUUID
	}
	if i.TenantID == "" {
		i.TenantID = tenant.TenantID
	}
	return i
}
