// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package ssh

import (
	"context"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/identity"
)

func TestSSHIdentityLogFields(t *testing.T) {
	ctx := identity.WithIdentity(
		context.Background(),
		identity.ForUser("user@example.com", "repl_abc").WithTenant(identity.TenantIdentity{
			TenantUUID: "00000000-0000-0000-0000-000000000001",
			TenantID:   "default",
		}),
	)

	got := fieldsMap(sshLogFields(ctx,
		"host", "target.example",
		"ssh_user", "svc-maestro",
		"teleport", true,
	))

	want := map[string]any{
		"host":                "target.example",
		"ssh_user":            "svc-maestro",
		"teleport":            true,
		"actor_type":          string(identity.TypeUser),
		"actor_id":            "user@example.com",
		"identity_session_id": "repl_abc",
		"tenant_uuid":         "00000000-0000-0000-0000-000000000001",
		"tenant_id":           "default",
	}
	for key, wantValue := range want {
		if got[key] != wantValue {
			t.Errorf("%s = %v, want %v", key, got[key], wantValue)
		}
	}
}

func TestSSHIdentityLogFieldsOmitActorWhenMissing(t *testing.T) {
	got := fieldsMap(sshLogFields(context.Background(),
		"host", "target.example",
		"ssh_user", "svc-maestro",
		"teleport", false,
	))

	if got["host"] != "target.example" {
		t.Errorf("host = %v, want target.example", got["host"])
	}
	if got["ssh_user"] != "svc-maestro" {
		t.Errorf("ssh_user = %v, want svc-maestro", got["ssh_user"])
	}
	if got["teleport"] != false {
		t.Errorf("teleport = %v, want false", got["teleport"])
	}
	for _, key := range []string{"actor_type", "actor_id", "identity_session_id", "tenant_uuid", "tenant_id"} {
		if _, ok := got[key]; ok {
			t.Errorf("%s should be omitted when identity is missing", key)
		}
	}
}

func TestTargetSSHUser(t *testing.T) {
	tests := []struct {
		name              string
		config            ModuleConfig
		clientOptionsName string
		useTeleport       bool
		want              string
	}{
		{
			name: "default profile",
			config: ModuleConfig{
				User: "svc-maestro",
				ClientOptions: map[string]*ClientOptions{
					clientOptionsNameDefault: {},
				},
			},
			want: "svc-maestro",
		},
		{
			name: "explicit client options user override",
			config: ModuleConfig{
				User: "svc-maestro",
				ClientOptions: map[string]*ClientOptions{
					clientOptionsNameDefault: {},
					"alternate":              {User: "svc-alt"},
				},
			},
			clientOptionsName: "alternate",
			want:              "svc-alt",
		},
		{
			name: "native jumpbox logs worker hop user",
			config: ModuleConfig{
				User:                   "svc-maestro",
				Jumpbox:                "jumpbox.example",
				JumpboxToWorkerOptions: "worker",
				ClientOptions: map[string]*ClientOptions{
					clientOptionsNameDefault: {},
					"worker":                 {User: "root"},
				},
			},
			want: "root",
		},
		{
			name: "teleport uses caller profile for target user",
			config: ModuleConfig{
				User:                   "svc-maestro",
				Jumpbox:                "jumpbox.example",
				JumpboxToWorkerOptions: "worker",
				ClientOptions: map[string]*ClientOptions{
					clientOptionsNameDefault: {},
					"alternate":              {User: "svc-alt"},
					"worker":                 {User: "root"},
				},
			},
			clientOptionsName: "alternate",
			useTeleport:       true,
			want:              "svc-alt",
		},
		{
			name: "missing profile falls back to module user",
			config: ModuleConfig{
				User: "svc-maestro",
				ClientOptions: map[string]*ClientOptions{
					clientOptionsNameDefault: {},
				},
			},
			clientOptionsName: "missing",
			useTeleport:       true,
			want:              "svc-maestro",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sa := &sshActivities{config: tt.config}
			if got := sa.targetSSHUser(tt.clientOptionsName, tt.useTeleport); got != tt.want {
				t.Errorf("targetSSHUser() = %q, want %q", got, tt.want)
			}
		})
	}
}

func fieldsMap(fields []any) map[string]any {
	out := make(map[string]any, len(fields)/2)
	for i := 0; i+1 < len(fields); i += 2 {
		key, ok := fields[i].(string)
		if !ok {
			continue
		}
		out[key] = fields[i+1]
	}
	return out
}
