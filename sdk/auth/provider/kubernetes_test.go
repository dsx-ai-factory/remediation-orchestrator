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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"github.com/neilotoole/slogt"
	authenticationv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	authenticationclient "k8s.io/client-go/kubernetes/typed/authentication/v1"
	"k8s.io/client-go/rest"
)

func TestKubernetesConfigValidation(t *testing.T) {
	const issuer = "https://kubernetes.example.com"
	const audience = "maestro"
	client, err := authenticationclient.NewForConfig(&rest.Config{Host: issuer})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name      string
		config    KubernetesConfig
		wantError string
	}{
		{
			name:   "valid configuration",
			config: KubernetesConfig{Issuer: issuer, Audience: audience, ReviewTimeout: time.Second},
		},
		{
			name:   "surrounding whitespace",
			config: KubernetesConfig{Issuer: " \t" + issuer + "\n", Audience: " " + audience + "\t", ReviewTimeout: time.Second},
		},
		{
			name:      "missing issuer",
			config:    KubernetesConfig{Audience: audience, ReviewTimeout: time.Second},
			wantError: "kubernetes token issuer is required",
		},
		{
			name:      "whitespace-only issuer",
			config:    KubernetesConfig{Issuer: " \t\n", Audience: audience, ReviewTimeout: time.Second},
			wantError: "kubernetes token issuer is required",
		},
		{
			name:      "missing audience",
			config:    KubernetesConfig{Issuer: issuer, ReviewTimeout: time.Second},
			wantError: "kubernetes token audience is required",
		},
		{
			name:      "whitespace-only audience",
			config:    KubernetesConfig{Issuer: issuer, Audience: " \t\n", ReviewTimeout: time.Second},
			wantError: "kubernetes token audience is required",
		},
		{
			name:      "zero timeout",
			config:    KubernetesConfig{Issuer: issuer, Audience: audience},
			wantError: "kubernetes token review timeout must be positive",
		},
		{
			name:      "negative timeout",
			config:    KubernetesConfig{Issuer: issuer, Audience: audience, ReviewTimeout: -time.Second},
			wantError: "kubernetes token review timeout must be positive",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			validationErr := tt.config.Validate()
			if (validationErr != nil) != (tt.wantError != "") || (validationErr != nil && validationErr.Error() != tt.wantError) {
				t.Fatalf("Validate() error = %v, want %q", validationErr, tt.wantError)
			}

			tt.config.Client = client
			provider, constructorErr := NewKubernetes(tt.config, slogt.New(t))
			if (constructorErr != nil) != (tt.wantError != "") || (constructorErr != nil && constructorErr.Error() != tt.wantError) {
				t.Fatalf("NewKubernetes() error = %v, want %q", constructorErr, tt.wantError)
			}
			if constructorErr == nil && (provider.config.Issuer != strings.TrimSpace(tt.config.Issuer) || provider.config.Audience != strings.TrimSpace(tt.config.Audience)) {
				t.Fatal("constructor did not normalize issuer and audience")
			}
		})
	}
}

func TestKubernetesAuthentication(t *testing.T) {
	const issuer = "https://kubernetes.example.com"
	const audience = "maestro"
	const username = "system:serviceaccount:automation:script-uploader"

	tests := []struct {
		name          string
		issuer        string
		authenticated bool
		audiences     []string
		username      string
		forbidden     bool
		wantHandled   bool
		wantIdentity  bool
	}{
		{name: "no bearer token"},
		{name: "other provider", issuer: "https://dex.example.com"},
		{name: "valid ServiceAccount", issuer: issuer, authenticated: true, audiences: []string{audience}, username: username, wantHandled: true, wantIdentity: true},
		{name: "invalid token", issuer: issuer, audiences: []string{audience}, wantHandled: true},
		{name: "wrong audience", issuer: issuer, authenticated: true, audiences: []string{"other-service"}, username: username, wantHandled: true},
		{name: "missing audience", issuer: issuer, authenticated: true, username: username, wantHandled: true},
		{name: "not a ServiceAccount", issuer: issuer, authenticated: true, audiences: []string{audience}, username: "human", wantHandled: true},
		{name: "review permission denied", issuer: issuer, forbidden: true, wantHandled: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rawToken := ""
			if tt.issuer != "" {
				var err error
				rawToken, err = jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
					"iss":   tt.issuer,
					"email": "unverified@example.com",
				}).SignedString([]byte("test-key"))
				if err != nil {
					t.Fatal(err)
				}
			}

			var reviews atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reviews.Add(1)
				if r.Method != http.MethodPost || r.URL.Path != "/apis/authentication.k8s.io/v1/tokenreviews" {
					t.Errorf("unexpected TokenReview request: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
					return
				}
				var review authenticationv1.TokenReview
				if err := json.NewDecoder(r.Body).Decode(&review); err != nil {
					t.Errorf("decode TokenReview: %v", err)
					http.Error(w, "invalid request", http.StatusBadRequest)
					return
				}
				if review.Spec.Token != rawToken || !slices.Equal(review.Spec.Audiences, []string{audience}) {
					t.Error("TokenReview did not include the caller's token and configured audience")
				}
				if tt.forbidden {
					http.Error(w, "forbidden", http.StatusForbidden)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(authenticationv1.TokenReview{
					TypeMeta: metav1.TypeMeta{APIVersion: "authentication.k8s.io/v1", Kind: "TokenReview"},
					Status: authenticationv1.TokenReviewStatus{
						Authenticated: tt.authenticated,
						Audiences:     tt.audiences,
						User:          authenticationv1.UserInfo{Username: tt.username},
					},
				}); err != nil {
					t.Errorf("encode TokenReview: %v", err)
				}
			}))
			t.Cleanup(server.Close)

			client, err := authenticationclient.NewForConfig(&rest.Config{Host: server.URL})
			if err != nil {
				t.Fatal(err)
			}
			provider, err := NewKubernetes(KubernetesConfig{
				Issuer: issuer, Audience: audience, ReviewTimeout: time.Second, Client: client,
			}, slogt.New(t))
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodGet, "/scripts", nil)
			if rawToken != "" {
				request.Header.Set("Authorization", "Bearer "+rawToken)
			}
			authn, handled := provider.Authenticate(request)
			if handled != tt.wantHandled || (authn != nil) != tt.wantIdentity {
				t.Fatalf("Authenticate() = %+v, %v; want identity=%v, handled=%v", authn, handled, tt.wantIdentity, tt.wantHandled)
			}
			if tt.wantIdentity {
				principal := "kubernetes:" + username
				if authn.Claims.Subject != principal || authn.Claims.Email != principal || authn.Claims.ClientID() != principal {
					t.Fatalf("unexpected authenticated identity: %+v", authn.Claims)
				}
				if authn.RawToken != "" || authn.AuthHeader != "" || len(authn.Claims.Roles) != 0 || len(authn.Claims.Groups) != 0 {
					t.Fatal("provider exposed a credential or assigned permissions")
				}
			}
			if tt.wantHandled {
				if got := reviews.Load(); got != 1 {
					t.Fatalf("TokenReviews = %d, want 1", got)
				}
				chain := Chain{provider, stubProvider{auth: authWithEmail("fallback@example.com"), recognized: true}}
				if got := chain.Authenticate(request); !tt.wantIdentity && got != nil {
					t.Fatal("rejected Kubernetes credential fell through to another provider")
				}
			} else if got := reviews.Load(); got != 0 {
				t.Fatalf("TokenReviews = %d, want 0", got)
			}
		})
	}
}
