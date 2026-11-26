// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package enroot

import (
	"fmt"
	"math"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	maxRunAttempts           uint    = 100
	maxRetryBackoffFactor    float64 = 100
	maxRetryableCategories           = 64
	maxCommandArguments              = 256
	maxEnvironmentVariables          = 256
	maxMounts                        = 128
	maxRemoteValueBytes              = 64 * 1024
	maxRemotePayloadBytes            = 512 * 1024
	maxAttemptCommandTimeout         = 48 * time.Hour
)

var (
	environmentNamePattern   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	registryHostPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*(:[0-9]+)?$`)
	secretPlaceholderPattern = regexp.MustCompile(`^\{secret:[A-Za-z0-9_]+\}$`)
)

// Validate every value that crosses into the remote shell protocol before path
// creation or workflow SideEffects occur.
//
//workflowcheck:ignore map iteration only collects keys before deterministic sorting.
func validateRunRequest(request RunRequest) error {
	if strings.TrimSpace(request.NodeID) == "" {
		return fmt.Errorf("node ID is required")
	}
	if _, err := normalizeImageReference(request.ImageRef); err != nil {
		return err
	}
	if len(request.Command) == 0 || strings.TrimSpace(request.Command[0]) == "" {
		return fmt.Errorf("container command is required")
	}
	if len(request.Command) > maxCommandArguments {
		return fmt.Errorf("container command arguments exceed limit of %d", maxCommandArguments)
	}
	payloadBytes := 0
	for _, field := range []struct {
		label string
		value string
	}{
		{label: "node ID", value: request.NodeID},
		{label: "image reference", value: request.ImageRef},
		{label: "output root", value: request.OutputRoot},
		{label: "log upload prefix", value: request.LogUploadPrefix},
	} {
		if err := addRemotePayloadValue(&payloadBytes, field.label, field.value); err != nil {
			return err
		}
	}
	for _, argument := range request.Command {
		if strings.ContainsRune(argument, '\x00') {
			return fmt.Errorf("container command contains an invalid character")
		}
		if err := addRemotePayloadValue(&payloadBytes, "container command argument", argument); err != nil {
			return err
		}
	}
	if request.Timeout < time.Second {
		return fmt.Errorf("timeout must be at least one second")
	}
	if request.OutputRoot == "" || !path.IsAbs(request.OutputRoot) || path.Clean(request.OutputRoot) == "/" {
		return fmt.Errorf("output root must be an absolute non-root path")
	}
	if strings.ContainsAny(request.OutputRoot, ":\x00") {
		return fmt.Errorf("output root contains an invalid character")
	}
	if err := validateRetryPolicy(request.RetryPolicy); err != nil {
		return err
	}
	if err := validateRegistryCredentials(request.RegistryCredentials); err != nil {
		return err
	}
	if request.RegistryCredentials != nil {
		if err := addRemotePayloadValue(&payloadBytes, "registry username placeholder", request.RegistryCredentials.Username.Placeholder); err != nil {
			return err
		}
		if err := addRemotePayloadValue(&payloadBytes, "literal registry username", request.RegistryCredentials.LiteralUsername); err != nil {
			return err
		}
		if err := addRemotePayloadValue(&payloadBytes, "registry password placeholder", request.RegistryCredentials.Password.Placeholder); err != nil {
			return err
		}
	}
	if len(request.Environment)+len(request.SecretEnvironment) > maxEnvironmentVariables {
		return fmt.Errorf("environment variables exceed limit of %d", maxEnvironmentVariables)
	}
	names := make([]string, 0, len(request.Environment))
	for name := range request.Environment {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !environmentNamePattern.MatchString(name) {
			return fmt.Errorf("invalid environment variable name %q", name)
		}
		if strings.ContainsRune(request.Environment[name], '\x00') {
			return fmt.Errorf("environment variable %q contains an invalid character", name)
		}
		if err := addRemotePayloadValue(&payloadBytes, "environment variable name", name); err != nil {
			return err
		}
		if err := addRemotePayloadValue(&payloadBytes, fmt.Sprintf("environment variable %q value", name), request.Environment[name]); err != nil {
			return err
		}
	}
	secretNames := make([]string, 0, len(request.SecretEnvironment))
	for name := range request.SecretEnvironment {
		secretNames = append(secretNames, name)
	}
	sort.Strings(secretNames)
	for _, name := range secretNames {
		if !environmentNamePattern.MatchString(name) {
			return fmt.Errorf("invalid environment variable name %q", name)
		}
		if _, ok := request.Environment[name]; ok {
			return fmt.Errorf("duplicate environment variable %q", name)
		}
		placeholder := request.SecretEnvironment[name].Placeholder
		if !secretPlaceholderPattern.MatchString(placeholder) {
			return fmt.Errorf("environment variable %q must be a secret placeholder", name)
		}
		if err := addRemotePayloadValue(&payloadBytes, "environment variable name", name); err != nil {
			return err
		}
		if err := addRemotePayloadValue(&payloadBytes, fmt.Sprintf("environment variable %q secret placeholder", name), placeholder); err != nil {
			return err
		}
	}
	if len(request.Mounts) > maxMounts {
		return fmt.Errorf("mounts exceed limit of %d", maxMounts)
	}
	for _, mount := range request.Mounts {
		if err := validateMount(mount); err != nil {
			return err
		}
		if err := addRemotePayloadValue(&payloadBytes, "mount source", mount.Source); err != nil {
			return err
		}
		if err := addRemotePayloadValue(&payloadBytes, "mount target", mount.Target); err != nil {
			return err
		}
	}
	if request.LogUploadPrefix != "" {
		prefix := path.Clean(strings.Trim(request.LogUploadPrefix, "/"))
		if prefix == "." || prefix == ".." || strings.HasPrefix(prefix, "../") || strings.ContainsRune(prefix, '\x00') {
			return fmt.Errorf("log upload prefix is invalid")
		}
	}
	return nil
}

// Account for every caller-controlled byte before SSH expands values into its
// encoded environment transport and the node process environment.
func addRemotePayloadValue(total *int, label, value string) error {
	if len(value) > maxRemoteValueBytes {
		return fmt.Errorf("%s exceeds limit of %d bytes", label, maxRemoteValueBytes)
	}
	if *total > maxRemotePayloadBytes-len(value) {
		return fmt.Errorf("container request payload exceeds limit of %d bytes", maxRemotePayloadBytes)
	}
	*total += len(value)
	return nil
}

func validateRetryPolicy(policy RetryPolicy) error {
	if policy.MaximumAttempts < 1 || policy.MaximumAttempts > maxRunAttempts {
		return fmt.Errorf("maximum attempts must be between 1 and %d", maxRunAttempts)
	}
	if policy.InitialInterval < 0 {
		return fmt.Errorf("retry initial interval must not be negative")
	}
	if math.IsNaN(policy.BackoffFactor) || math.IsInf(policy.BackoffFactor, 0) ||
		policy.BackoffFactor < 1 || policy.BackoffFactor > maxRetryBackoffFactor {
		return fmt.Errorf("retry backoff factor must be finite and between 1 and %g", maxRetryBackoffFactor)
	}
	if policy.Execution.MaximumAttempts < 1 || policy.Execution.MaximumAttempts > maxRunAttempts {
		return fmt.Errorf("execution maximum attempts must be between 1 and %d", maxRunAttempts)
	}
	if policy.Execution.MaximumAttempts > maxRunAttempts/policy.MaximumAttempts {
		return fmt.Errorf("total attempts must not exceed %d", maxRunAttempts)
	}
	if policy.Execution.Interval < 0 {
		return fmt.Errorf("execution retry interval must not be negative")
	}
	if policy.Execution.GroupTimeout < 0 || policy.Execution.GroupTimeout > maxAttemptCommandTimeout {
		return fmt.Errorf("execution group timeout must be between zero and %s", maxAttemptCommandTimeout)
	}
	if policy.Execution.GroupTimeout > 0 && policy.Execution.GroupTimeout < time.Second {
		return fmt.Errorf("execution group timeout must be at least one second")
	}
	if len(policy.RetryableCategories) > maxRetryableCategories {
		return fmt.Errorf("retryable categories exceed limit of %d", maxRetryableCategories)
	}
	for _, pattern := range policy.RetryableCategories {
		category := strings.TrimSuffix(pattern, "*")
		if pattern == "*" {
			continue
		}
		if category == "" || !validResultCategory(category) || strings.Contains(category, "*") {
			return fmt.Errorf("retryable category %q must be exact or end in one wildcard", pattern)
		}
	}
	return nil
}

func validateRegistryCredentials(credentials *RegistryCredentials) error {
	if credentials == nil {
		return nil
	}
	hasSecretUsername := credentials.Username.Placeholder != ""
	hasLiteralUsername := credentials.LiteralUsername != ""
	if hasSecretUsername && hasLiteralUsername {
		return fmt.Errorf("literal and secret registry usernames are mutually exclusive")
	}
	if !hasSecretUsername && !hasLiteralUsername {
		return fmt.Errorf("registry username is required")
	}
	if hasSecretUsername && !secretPlaceholderPattern.MatchString(credentials.Username.Placeholder) {
		return fmt.Errorf("registry username must be a secret placeholder")
	}
	if hasLiteralUsername && (secretPlaceholderPattern.MatchString(credentials.LiteralUsername) || strings.ContainsRune(credentials.LiteralUsername, '\x00')) {
		return fmt.Errorf("registry username must be a literal value")
	}
	if !secretPlaceholderPattern.MatchString(credentials.Password.Placeholder) {
		return fmt.Errorf("registry password must be a secret placeholder")
	}
	return nil
}

func validateMount(mount Mount) error {
	if mount.Source == "" || !path.IsAbs(mount.Source) || path.Clean(mount.Source) == "/" {
		return fmt.Errorf("mount source must be an absolute non-root path")
	}
	if strings.ContainsAny(mount.Source, ":\x00") {
		return fmt.Errorf("mount source contains an invalid character")
	}
	target := mount.Target
	if target == "" {
		target = mount.Source
	}
	if !path.IsAbs(target) || path.Clean(target) == "/" {
		return fmt.Errorf("mount target must be an absolute non-root path")
	}
	if path.Clean(target) == "/logs" {
		return fmt.Errorf("mount target /logs is reserved")
	}
	if strings.ContainsAny(target, ":\x00") {
		return fmt.Errorf("mount target contains an invalid character")
	}
	return nil
}

// Canonicalize the only supported transport scheme and isolate the registry
// host used to scope optional credentials.
func normalizeImageReference(reference string) (string, error) {
	reference = strings.TrimSpace(reference)
	if reference == "" {
		return "", fmt.Errorf("image reference is required")
	}
	if strings.ContainsAny(reference, " \t\r\n\x00") {
		return "", fmt.Errorf("image reference is invalid")
	}
	if !strings.Contains(reference, "://") {
		reference = "docker://" + reference
	}
	if !strings.HasPrefix(reference, "docker://") {
		return "", fmt.Errorf("image reference must use the docker scheme")
	}
	withoutScheme := strings.TrimPrefix(reference, "docker://")
	if !strings.Contains(withoutScheme, "/") || strings.HasSuffix(withoutScheme, "/") {
		return "", fmt.Errorf("image reference must include a registry and repository")
	}
	if !registryHostPattern.MatchString(strings.SplitN(withoutScheme, "/", 2)[0]) {
		return "", fmt.Errorf("image registry host is invalid")
	}
	return reference, nil
}

func registryHost(reference string) string {
	withoutScheme := strings.TrimPrefix(reference, "docker://")
	hostWithPort := strings.SplitN(withoutScheme, "/", 2)[0]
	host, _, _ := strings.Cut(hostWithPort, ":")
	return host
}
