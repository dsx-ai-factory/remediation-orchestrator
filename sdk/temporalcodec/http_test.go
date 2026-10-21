// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalcodec

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	commonpb "go.temporal.io/api/common/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
)

// Viewers may inspect compressed payloads even without site-admin access.
func TestCodecEndpoint(t *testing.T) {
	want := strings.Repeat("history data", 1000)
	compressed, err := NewDataConverter(true).ToPayloads(want)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := NewDataConverter(false).ToPayloads(want)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		authorizer authz.Authorizer
		claims     *token.Claims
		role       rbac.Role
		wantStatus int
	}{
		{"site admin", authz.NewRBACAuthorizer("site-admins"), &token.Claims{Groups: []string{"site-admins"}}, rbac.RoleNoAccess, http.StatusOK},
		{"viewer without site admin groups", authz.NewRBACAuthorizer(), &token.Claims{}, rbac.RoleViewer, http.StatusOK},
		{"tenant admin", authz.NewRBACAuthorizer(), &token.Claims{Groups: []string{"tenant-admins"}}, rbac.RoleAdmin, http.StatusOK},
		{"no workflow access", authz.NewRBACAuthorizer(), &token.Claims{}, rbac.RoleNoAccess, http.StatusForbidden},
		// The codec must not be available to unauthenticated callers.
		{"anonymous", authz.NewRBACAuthorizer(), nil, rbac.RoleViewer, http.StatusUnauthorized},
		// Disabling authorization must not expose the codec endpoint.
		{"authorization disabled", authz.NewAllowAllAuthorizer(), &token.Claims{}, rbac.RoleViewer, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			RegisterRoutes(authz.NewAuthorizedMux(mux, tc.authorizer), true)
			ctx := rbac.ContextWithRole(t.Context(), tc.role)
			if tc.claims != nil {
				ctx = token.ContextWithClaims(ctx, tc.claims)
			}
			for _, operation := range []string{"encode", "decode"} {
				input, expected := plain, compressed
				if operation == "decode" {
					input, expected = compressed, plain
				}
				body, err := protojson.Marshal(input)
				if err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequest(http.MethodPost, EndpointPath+"/"+operation, bytes.NewReader(body)).WithContext(ctx)
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				if rec.Code != tc.wantStatus {
					t.Fatalf("%s status = %d, want %d: %s", operation, rec.Code, tc.wantStatus, rec.Body)
				}
				if rec.Code == http.StatusOK {
					var got commonpb.Payloads
					if checkErr := protojson.Unmarshal(rec.Body.Bytes(), &got); checkErr != nil {
						t.Fatal(checkErr)
					}
					if !proto.Equal(&got, expected) {
						t.Fatalf("%s returned wrong payloads", operation)
					}
				}
			}
		})
	}
}
