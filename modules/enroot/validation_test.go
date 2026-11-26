// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package enroot

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func validRunRequest() RunRequest {
	return RunRequest{
		NodeID:   "node-1",
		ImageRef: "registry.example/public/image:latest",
		Command:  []string{"/bin/check"},
		Timeout:  time.Minute,
		RetryPolicy: RetryPolicy{
			MaximumAttempts: 1,
			BackoffFactor:   1,
			Execution:       ExecutionRetryPolicy{MaximumAttempts: 1},
		},
		OutputRoot: "/tmp/container-tests",
	}
}

func TestValidateRunRequestRejectsUnsafePublicInputs(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*RunRequest)
		wantErr string
	}{
		{name: "secret environment name", mutate: func(r *RunRequest) {
			r.SecretEnvironment = map[string]SecretReference{"INVALID-NAME": {Placeholder: "{secret:OVERRIDE_ENDPOINT}"}}
		}, wantErr: "environment variable name"},
		{name: "incomplete secret environment placeholder", mutate: func(r *RunRequest) {
			r.SecretEnvironment = map[string]SecretReference{"OVERRIDE_ENDPOINT": {Placeholder: "prefix-{secret:OVERRIDE_ENDPOINT}"}}
		}, wantErr: "secret placeholder"},
		{name: "duplicate literal and secret name", mutate: func(r *RunRequest) {
			r.Environment = map[string]string{"OVERRIDE_ENDPOINT": "literal"}
			r.SecretEnvironment = map[string]SecretReference{"OVERRIDE_ENDPOINT": {Placeholder: "{secret:OVERRIDE_ENDPOINT}"}}
		}, wantErr: "duplicate environment variable"},
		{name: "missing node", mutate: func(r *RunRequest) { r.NodeID = "" }, wantErr: "node ID"},
		{name: "invalid image", mutate: func(r *RunRequest) { r.ImageRef = "image only" }, wantErr: "image reference"},
		{name: "empty command", mutate: func(r *RunRequest) { r.Command = nil }, wantErr: "command"},
		{name: "too many command arguments", mutate: func(r *RunRequest) {
			r.Command = make([]string, 257)
			for index := range r.Command {
				r.Command[index] = "/bin/check"
			}
		}, wantErr: "command arguments"},
		{name: "oversized command argument", mutate: func(r *RunRequest) {
			r.Command = []string{"/bin/check", strings.Repeat("x", 65537)}
		}, wantErr: "command argument"},
		{name: "too many environment variables", mutate: func(r *RunRequest) {
			r.Environment = make(map[string]string, 257)
			for index := 0; index < 257; index++ {
				r.Environment[fmt.Sprintf("VALUE_%d", index)] = "value"
			}
		}, wantErr: "environment variables"},
		{name: "oversized environment value", mutate: func(r *RunRequest) {
			r.Environment = map[string]string{"VALUE": strings.Repeat("x", 65537)}
		}, wantErr: "environment variable"},
		{name: "too many mounts", mutate: func(r *RunRequest) {
			r.Mounts = make([]Mount, 129)
			for index := range r.Mounts {
				r.Mounts[index] = Mount{Source: "/host", Target: "/container"}
			}
		}, wantErr: "mounts"},
		{name: "aggregate remote payload", mutate: func(r *RunRequest) {
			r.Command = []string{"/bin/check"}
			for index := 0; index < 9; index++ {
				r.Command = append(r.Command, strings.Repeat("x", 65536))
			}
		}, wantErr: "payload"},
		{name: "short timeout", mutate: func(r *RunRequest) { r.Timeout = time.Millisecond }, wantErr: "at least one second"},
		{name: "root output", mutate: func(r *RunRequest) { r.OutputRoot = "/" }, wantErr: "output root"},
		{name: "output mount delimiter", mutate: func(r *RunRequest) { r.OutputRoot = "/tmp/container:rw" }, wantErr: "output root"},
		{name: "environment name", mutate: func(r *RunRequest) { r.Environment = map[string]string{"BAD-NAME": "value"} }, wantErr: "environment variable"},
		{name: "root mount", mutate: func(r *RunRequest) { r.Mounts = []Mount{{Source: "/", Target: "/data"}} }, wantErr: "mount source"},
		{name: "source mount delimiter", mutate: func(r *RunRequest) { r.Mounts = []Mount{{Source: "/host:rw", Target: "/data"}} }, wantErr: "mount source"},
		{name: "target mount delimiter", mutate: func(r *RunRequest) { r.Mounts = []Mount{{Source: "/host", Target: "/data:nosuid"}} }, wantErr: "mount target"},
		{name: "reserved mount", mutate: func(r *RunRequest) { r.Mounts = []Mount{{Source: "/data", Target: "/logs"}} }, wantErr: "reserved"},
		{name: "secret username", mutate: func(r *RunRequest) {
			r.RegistryCredentials = &RegistryCredentials{Username: SecretReference{Placeholder: "plain"}, Password: SecretReference{Placeholder: "{secret:PASSWORD}"}}
		}, wantErr: "username"},
		{name: "secret password", mutate: func(r *RunRequest) {
			r.RegistryCredentials = &RegistryCredentials{Username: SecretReference{Placeholder: "{secret:USERNAME}"}, Password: SecretReference{Placeholder: "plain"}}
		}, wantErr: "password"},
		{name: "excessive attempts", mutate: func(r *RunRequest) {
			r.RetryPolicy.MaximumAttempts = 101
		}, wantErr: "maximum attempts"},
		{name: "excessive execution attempts", mutate: func(r *RunRequest) {
			r.RetryPolicy.Execution.MaximumAttempts = 101
		}, wantErr: "execution maximum attempts"},
		{name: "excessive total attempts", mutate: func(r *RunRequest) {
			r.RetryPolicy.MaximumAttempts = 51
			r.RetryPolicy.Execution.MaximumAttempts = 2
		}, wantErr: "total attempts"},
		{name: "negative execution retry interval", mutate: func(r *RunRequest) {
			r.RetryPolicy.Execution.Interval = -time.Second
		}, wantErr: "execution retry interval"},
		{name: "negative execution group timeout", mutate: func(r *RunRequest) {
			r.RetryPolicy.Execution.GroupTimeout = -time.Second
		}, wantErr: "execution group timeout"},
		{name: "short execution group timeout", mutate: func(r *RunRequest) {
			r.RetryPolicy.Execution.GroupTimeout = time.Millisecond
		}, wantErr: "at least one second"},
		{name: "excessive execution group timeout", mutate: func(r *RunRequest) {
			r.RetryPolicy.Execution.GroupTimeout = maxAttemptCommandTimeout + time.Second
		}, wantErr: "execution group timeout"},
		{name: "retry factor", mutate: func(r *RunRequest) {
			r.RetryPolicy = RetryPolicy{MaximumAttempts: 2, BackoffFactor: 0.5}
		}, wantErr: "backoff factor"},
		{name: "retry factor NaN", mutate: func(r *RunRequest) {
			r.RetryPolicy = RetryPolicy{MaximumAttempts: 2, BackoffFactor: math.NaN()}
		}, wantErr: "backoff factor"},
		{name: "retry factor infinity", mutate: func(r *RunRequest) {
			r.RetryPolicy = RetryPolicy{MaximumAttempts: 2, BackoffFactor: math.Inf(1)}
		}, wantErr: "backoff factor"},
		{name: "retry factor excessive", mutate: func(r *RunRequest) {
			r.RetryPolicy = RetryPolicy{MaximumAttempts: 2, BackoffFactor: 101}
		}, wantErr: "backoff factor"},
		{name: "single attempt negative interval", mutate: func(r *RunRequest) {
			r.RetryPolicy.InitialInterval = -time.Second
		}, wantErr: "initial interval"},
		{name: "empty retry category", mutate: func(r *RunRequest) {
			r.RetryPolicy.RetryableCategories = []string{""}
		}, wantErr: "retryable category"},
		{name: "invalid retry category wildcard", mutate: func(r *RunRequest) {
			r.RetryPolicy.RetryableCategories = []string{"IN*FRA"}
		}, wantErr: "retryable category"},
		{name: "oversized retry category", mutate: func(r *RunRequest) {
			r.RetryPolicy.RetryableCategories = []string{strings.Repeat("A", maxResultCategoryBytes+1)}
		}, wantErr: "retryable category"},
		{name: "too many retry categories", mutate: func(r *RunRequest) {
			r.RetryPolicy.RetryableCategories = make([]string, maxRetryableCategories+1)
			for index := range r.RetryPolicy.RetryableCategories {
				r.RetryPolicy.RetryableCategories[index] = "EUD"
			}
		}, wantErr: "retryable categories"},
		{name: "upload traversal", mutate: func(r *RunRequest) { r.LogUploadPrefix = "../private" }, wantErr: "prefix"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := validRunRequest()
			test.mutate(&request)
			err := validateRunRequest(request)
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("validateRunRequest() error = %v, want containing %q", err, test.wantErr)
			}
		})
	}
}

func TestDeriveAttemptTimeoutsEnforcesExecutorBudget(t *testing.T) {
	const preparation = 20 * time.Minute
	maximumWorkload := maxAttemptCommandTimeout - preparation - cleanupGrace
	_, _, _, outer, err := deriveAttemptTimeouts(maximumWorkload, 10*time.Minute, 10*time.Minute)
	if err != nil {
		t.Fatalf("deriveAttemptTimeouts() exact-boundary error = %v", err)
	}
	if outer != maxAttemptCommandTimeout {
		t.Fatalf("deriveAttemptTimeouts() outer timeout = %s, want %s", outer, maxAttemptCommandTimeout)
	}
	if _, _, _, _, err := deriveAttemptTimeouts(maximumWorkload+time.Second, 10*time.Minute, 10*time.Minute); err == nil || !strings.Contains(err.Error(), "executor limit") {
		t.Fatalf("deriveAttemptTimeouts() over-boundary error = %v, want executor limit", err)
	}
}

func TestValidateRunRequestAcceptsOpaqueValuesAndOrderedMounts(t *testing.T) {
	request := validRunRequest()
	request.Command = []string{"/bin/check", "$(touch should-not-run)", "line one\nline two"}
	request.Environment = map[string]string{"LITERAL": "$(touch should-not-run)\ntrailing\n"}
	request.SecretEnvironment = map[string]SecretReference{"OVERRIDE_ENDPOINT": {Placeholder: "{secret:OVERRIDE_ENDPOINT}"}}
	request.Mounts = []Mount{
		{Source: "/data/parent", Target: "/data"},
		{Source: "/data/child", Target: "/data/child", ReadOnly: true},
	}
	request.RegistryCredentials = &RegistryCredentials{
		Username: SecretReference{Placeholder: "{secret:REGISTRY_USERNAME}"},
		Password: SecretReference{Placeholder: "{secret:REGISTRY_PASSWORD}"},
	}
	if err := validateRunRequest(request); err != nil {
		t.Fatalf("validateRunRequest() error = %v", err)
	}
}
