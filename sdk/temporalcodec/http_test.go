// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalcodec

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/sdk/converter"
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
		{"anonymous with RBAC", authz.NewRBACAuthorizer(), nil, rbac.RoleViewer, http.StatusUnauthorized},
		{"authorization disabled", authz.NewAllowAllAuthorizer(), &token.Claims{}, rbac.RoleNoAccess, http.StatusOK},
		{"anonymous with authorization disabled", authz.NewAllowAllAuthorizer(), nil, rbac.RoleNoAccess, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			if err := RegisterRoutes(authz.NewAuthorizedMux(mux, tc.authorizer), true, nil); err != nil {
				t.Fatal(err)
			}
			ctx := rbac.ContextWithRole(t.Context(), tc.role)
			if tc.claims != nil {
				ctx = token.ContextWithClaims(ctx, tc.claims)
			}
			for _, operation := range []string{operationEncode, operationDecode} {
				input, expected := plain, compressed
				if operation == operationDecode {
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

// Payload references carry no trusted tenant identity, so a tenant role alone
// must never authorize object retrieval from the deployment's shared bucket.
// With storage configured, checks that encode, decode, and download allow site
// admins while rejecting viewers, tenant admins, anonymous callers, and disabled
// authorization.
func TestExternalStorageCodecRequiresSiteAdmin(t *testing.T) {
	const siteAdminGroup = "site-admins"
	for _, tc := range []struct {
		name       string
		authorizer authz.Authorizer
		claims     *token.Claims
		role       rbac.Role
		want       int
	}{
		{"site admin", authz.NewRBACAuthorizer(siteAdminGroup), &token.Claims{Groups: []string{siteAdminGroup}}, rbac.RoleNoAccess, http.StatusOK},
		{"viewer", authz.NewRBACAuthorizer(siteAdminGroup), &token.Claims{}, rbac.RoleViewer, http.StatusForbidden},
		{"tenant admin", authz.NewRBACAuthorizer(siteAdminGroup), &token.Claims{}, rbac.RoleAdmin, http.StatusForbidden},
		{"anonymous with RBAC", authz.NewRBACAuthorizer(siteAdminGroup), nil, rbac.RoleViewer, http.StatusUnauthorized},
		{"authorization disabled", authz.NewAllowAllAuthorizer(), &token.Claims{Groups: []string{siteAdminGroup}}, rbac.RoleNoAccess, http.StatusForbidden},
		{"anonymous with authorization disabled", authz.NewAllowAllAuthorizer(), nil, rbac.RoleNoAccess, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			if err := RegisterRoutes(authz.NewAuthorizedMux(mux, tc.authorizer), true, &converter.ExternalStorage{}); err != nil {
				t.Fatal(err)
			}
			ctx := rbac.ContextWithRole(t.Context(), tc.role)
			if tc.claims != nil {
				ctx = token.ContextWithClaims(ctx, tc.claims)
			}
			for _, op := range []string{operationEncode, operationDecode, operationDownload} {
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, EndpointPath+"/"+op, strings.NewReader(`{"payloads":[]}`)).WithContext(ctx))
				if rec.Code != tc.want {
					t.Fatalf("%s status = %d, want %d: %s", op, rec.Code, tc.want, rec.Body)
				}
			}
		})
	}
}
