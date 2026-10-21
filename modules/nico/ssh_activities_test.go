// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"golang.org/x/crypto/ssh"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/vaultssh"
)

// executeFetchSSHUserCAPublicKeyActivity runs the activity inside Temporal's
// test environment rather than as a plain function, so it executes with a real
// activity context and the attempt counter the error classification reads.
func executeFetchSSHUserCAPublicKeyActivity(t *testing.T, acts *activities) (*FetchSSHUserCAPublicKeyResult, error) {
	t.Helper()
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(acts.FetchSSHUserCAPublicKeyActivity)
	value, err := env.ExecuteActivity(acts.FetchSSHUserCAPublicKeyActivity, FetchSSHUserCAPublicKeyArgs{})
	if err != nil {
		return nil, err
	}
	var result FetchSSHUserCAPublicKeyResult
	if err := value.Get(&result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	return &result, nil
}

// caKeySource stands in for Vault, recording the mount CAPublicKey was asked
// for so a test can assert the activity reads the user CA, not another mount.
type caKeySource struct {
	key   string
	err   error
	mount *string
}

func (s caKeySource) IssueCertificateSigner(context.Context, string) (ssh.Signer, error) {
	return nil, errors.New("caKeySource does not issue certificate signers")
}

func (s caKeySource) CAPublicKey(_ context.Context, mount string) (string, error) {
	if s.mount != nil {
		*s.mount = mount
	}
	if s.err != nil {
		return "", s.err
	}
	return s.key, nil
}

// TestNewActivitiesBuildsSSHSigner covers the module-load wiring: without it
// the signer source is never built and every activity call reports the module
// as unconfigured.
func TestNewActivitiesBuildsSSHSigner(t *testing.T) {
	cfg := ModuleConfig{
		DisableNICoREST: true,
		DataHalls:       []DataHallConfig{{Cluster: "dh1", AdminGRPCAddr: "localhost:1"}},
		SSH:             &SSHConfig{VaultConfig: validSSHConfig().VaultConfig},
	}
	acts, err := newActivities(&cfg)
	if err != nil {
		t.Fatalf("newActivities() error = %v", err)
	}
	if acts.sshSigner == nil {
		t.Error("newActivities() left the ssh signer unset with [modules.nico.ssh] configured")
	}
	if acts.sshUserCAMount != cfg.SSH.VaultConfig.Mount {
		t.Errorf("ssh user CA mount = %q, want the configured mount %q", acts.sshUserCAMount, cfg.SSH.VaultConfig.Mount)
	}

	// Omitting the section disables the activity rather than failing boot.
	cfg.SSH = nil
	acts, err = newActivities(&cfg)
	if err != nil {
		t.Fatalf("newActivities() without ssh error = %v", err)
	}
	if acts.sshSigner != nil {
		t.Error("newActivities() built an ssh signer with no [modules.nico.ssh] section")
	}
}

func TestFetchSSHUserCAPublicKeyActivityWithoutConfiguredSigner(t *testing.T) {
	_, err := executeFetchSSHUserCAPublicKeyActivity(t, &activities{})
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || !appErr.NonRetryable() {
		t.Fatalf("FetchSSHUserCAPublicKeyActivity error = %v, want a non-retryable application error", err)
	}
	// The type is how a workflow tells a Maestro config fault from a Vault one.
	if appErr.Type() != nicoSSHConfigErrorType {
		t.Errorf("error type = %q, want %q", appErr.Type(), nicoSSHConfigErrorType)
	}
	if !strings.Contains(err.Error(), "not configured") {
		t.Errorf("error should name the missing config section: %v", err)
	}
}

func TestFetchSSHUserCAPublicKeyActivity(t *testing.T) {
	const wantKey = "ssh-ed25519 AAAATESTKEY"
	var gotMount string
	acts := &activities{
		sshSigner:      caKeySource{key: wantKey, mount: &gotMount},
		sshUserCAMount: "ssh/screening",
	}
	result, err := executeFetchSSHUserCAPublicKeyActivity(t, acts)
	if err != nil {
		t.Fatalf("FetchSSHUserCAPublicKeyActivity: %v", err)
	}
	if result.PublicKey != wantKey {
		t.Errorf("result = %+v, want key %q", result, wantKey)
	}
	if gotMount != "ssh/screening" {
		t.Errorf("CAPublicKey mount = %q, want the configured user CA mount", gotMount)
	}
}

// TestFetchSSHUserCAPublicKeyActivityVaultError checks only the integration:
// a Vault error leaves the activity as a classified error. The per-status
// retryability matrix lives in TestClassifySSHError.
func TestFetchSSHUserCAPublicKeyActivityVaultError(t *testing.T) {
	acts := &activities{
		sshSigner:      caKeySource{err: &vaultssh.ResponseError{StatusCode: http.StatusBadRequest}},
		sshUserCAMount: "ssh/screening",
	}
	result, err := executeFetchSSHUserCAPublicKeyActivity(t, acts)
	if err == nil {
		t.Fatal("FetchSSHUserCAPublicKeyActivity: want an error")
	}
	// Temporal discards the result when an activity errors, so the activity
	// must not pretend otherwise by returning one.
	if result != nil {
		t.Errorf("result = %+v, want nil alongside an error", result)
	}
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || !appErr.NonRetryable() {
		t.Fatalf("error should pass through classifySSHError, got %v", err)
	}
	// The type is how a workflow tells a Vault fault from a Maestro config one.
	if appErr.Type() != nicoSSHVaultErrorType {
		t.Errorf("error type = %q, want %q", appErr.Type(), nicoSSHVaultErrorType)
	}
}

func TestClassifySSHError(t *testing.T) {
	nonRetryable := func(err error) bool {
		var appErr *temporal.ApplicationError
		return errors.As(err, &appErr) && appErr.NonRetryable()
	}
	tests := []struct {
		name    string
		err     error
		attempt int32
		want    bool
	}{
		{"vault bad request", &vaultssh.ResponseError{StatusCode: http.StatusBadRequest}, 1, true},
		{"vault not found", &vaultssh.ResponseError{StatusCode: http.StatusNotFound}, 1, true},
		{"vault rate limited", &vaultssh.ResponseError{StatusCode: http.StatusTooManyRequests}, 1, false},
		{"vault standby stale read", &vaultssh.ResponseError{StatusCode: http.StatusPreconditionFailed}, 1, false},
		{"vault request timeout", &vaultssh.ResponseError{StatusCode: http.StatusRequestTimeout}, 1, false},
		{"vault too early", &vaultssh.ResponseError{StatusCode: http.StatusTooEarly}, 1, false},
		{"vault unavailable", &vaultssh.ResponseError{StatusCode: http.StatusServiceUnavailable}, 1, false},
		{"transient network error", errors.New("connection reset by peer"), 1, false},

		// The first denial may be a stale token, which the retry re-logs in
		// to clear. A second one is the Vault policy, which no retry fixes.
		{"vault unauthorized first attempt", &vaultssh.ResponseError{StatusCode: http.StatusUnauthorized}, 1, false},
		{"vault unauthorized after relogin", &vaultssh.ResponseError{StatusCode: http.StatusUnauthorized}, 2, true},
		{"vault forbidden first attempt", &vaultssh.ResponseError{StatusCode: http.StatusForbidden}, 1, false},
		{"vault forbidden after relogin", &vaultssh.ResponseError{StatusCode: http.StatusForbidden}, 2, true},

		// The attempt only gates the two denial statuses.
		{"vault unavailable after retries", &vaultssh.ResponseError{StatusCode: http.StatusServiceUnavailable}, 9, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := nonRetryable(classifySSHError(tt.err, tt.attempt)); got != tt.want {
				t.Errorf("classifySSHError(%v, attempt %d) non-retryable = %v, want %v", tt.err, tt.attempt, got, tt.want)
			}
		})
	}
}
