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
	"strings"
	"testing"

	"github.com/ctreminiom/go-atlassian/v2/service/common"
)

// Compile-time check that mockAuth implements common.Authentication
var _ common.Authentication = (*mockAuth)(nil)

// mockAuth implements common.Authentication for testing
type mockAuth struct {
	bearerToken     string
	basicUsername   string
	basicPassword   string
	userAgent       string
	experimentalSet bool
}

func (m *mockAuth) SetBearerToken(token string) {
	m.bearerToken = token
}

func (m *mockAuth) GetBearerToken() string {
	return m.bearerToken
}

func (m *mockAuth) SetBasicAuth(username, password string) {
	m.basicUsername = username
	m.basicPassword = password
}

func (m *mockAuth) GetBasicAuth() (string, string) {
	return m.basicUsername, m.basicPassword
}

func (m *mockAuth) HasBasicAuth() bool {
	return m.basicUsername != "" && m.basicPassword != ""
}

func (m *mockAuth) SetUserAgent(agent string) {
	m.userAgent = agent
}

func (m *mockAuth) GetUserAgent() string {
	return m.userAgent
}

func (m *mockAuth) HasUserAgent() bool {
	return m.userAgent != ""
}

func (m *mockAuth) SetExperimentalFlag() {
	m.experimentalSet = true
}

func (m *mockAuth) HasSetExperimentalFlag() bool {
	return m.experimentalSet
}

func TestAuthentication_Configure(t *testing.T) {
	tests := []struct {
		name              string
		auth              Authentication
		wantBearerToken   string
		wantBasicUsername string
		wantBasicPassword string
		wantErr           bool
		errContains       string
	}{
		{
			name: "bearer token with plain value",
			auth: Authentication{
				Bearer: &BearerAuthentication{
					Token: "my-secret-token",
				},
			},
			wantBearerToken: "my-secret-token",
		},
		{
			name: "basic auth with plain password",
			auth: Authentication{
				Basic: &BasicAuthentication{
					Username: "testuser",
					Password: "testpassword",
				},
			},
			wantBasicUsername: "testuser",
			wantBasicPassword: "testpassword",
		},
		{
			name:        "no authentication specified",
			auth:        Authentication{},
			wantErr:     true,
			errContains: "no authentication specified",
		},
		{
			name: "bearer takes precedence over basic",
			auth: Authentication{
				Bearer: &BearerAuthentication{
					Token: "bearer-token",
				},
				Basic: &BasicAuthentication{
					Username: "user",
					Password: "pass",
				},
			},
			wantBearerToken: "bearer-token",
		},
		{
			name: "bearer token with tenantvault pattern returns error",
			auth: Authentication{
				Bearer: &BearerAuthentication{
					Token: "{tenantvault:secrets/path:api_key}",
				},
			},
			wantErr:     true,
			errContains: "failed to resolve bearer token",
		},
		{
			name: "basic auth with tenantvault pattern returns error",
			auth: Authentication{
				Basic: &BasicAuthentication{
					Username: "testuser",
					Password: "{tenantvault:secrets/path:password}",
				},
			},
			wantErr:     true,
			errContains: "failed to resolve basic password",
		},
		{
			name: "bearer token with empty value",
			auth: Authentication{
				Bearer: &BearerAuthentication{
					Token: "",
				},
			},
			wantBearerToken: "",
		},
		{
			name: "basic auth with empty password",
			auth: Authentication{
				Basic: &BasicAuthentication{
					Username: "testuser",
					Password: "",
				},
			},
			wantBasicUsername: "testuser",
			wantBasicPassword: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &mockAuth{}
			err := tt.auth.Configure(mock)

			if tt.wantErr {
				if err == nil {
					t.Errorf("Configure() expected error, got nil")
					return
				}
				if tt.errContains != "" && !strings.Contains(err.Error(), tt.errContains) {
					t.Errorf("Configure() error = %q, want error containing %q", err.Error(), tt.errContains)
				}
				return
			}

			if err != nil {
				t.Errorf("Configure() unexpected error: %v", err)
				return
			}

			if tt.wantBearerToken != "" || tt.auth.Bearer != nil {
				if mock.bearerToken != tt.wantBearerToken {
					t.Errorf("Configure() bearerToken = %q, want %q", mock.bearerToken, tt.wantBearerToken)
				}
			}

			if tt.wantBasicUsername != "" || tt.wantBasicPassword != "" || tt.auth.Basic != nil {
				if mock.basicUsername != tt.wantBasicUsername {
					t.Errorf("Configure() basicUsername = %q, want %q", mock.basicUsername, tt.wantBasicUsername)
				}
				if mock.basicPassword != tt.wantBasicPassword {
					t.Errorf("Configure() basicPassword = %q, want %q", mock.basicPassword, tt.wantBasicPassword)
				}
			}
		})
	}
}

func TestAuthentication_Validate(t *testing.T) {
	tests := []struct {
		name    string
		auth    Authentication
		wantErr bool
	}{
		{
			name: "valid bearer auth",
			auth: Authentication{
				Bearer: &BearerAuthentication{
					Token: "token",
				},
			},
			wantErr: false,
		},
		{
			name: "valid basic auth",
			auth: Authentication{
				Basic: &BasicAuthentication{
					Username: "user",
					Password: "pass",
				},
			},
			wantErr: false,
		},
		{
			name: "both auth methods specified",
			auth: Authentication{
				Bearer: &BearerAuthentication{
					Token: "token",
				},
				Basic: &BasicAuthentication{
					Username: "user",
					Password: "pass",
				},
			},
			wantErr: false,
		},
		{
			name:    "no auth method specified",
			auth:    Authentication{},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.auth.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
