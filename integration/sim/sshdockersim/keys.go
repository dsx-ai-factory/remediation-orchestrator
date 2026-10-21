// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package sshdockersim

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"golang.org/x/crypto/ssh"
)

// GenerateSSHKeyPair creates an ED25519 key pair for SSH authentication.
func GenerateSSHKeyPair(privateKeyPath, publicKeyPath string) error {
	// Generate ED25519 private key
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return fmt.Errorf("failed to generate ED25519 key: %w", err)
	}

	// Encode private key to PEM format
	privateKeyBytes, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		return fmt.Errorf("failed to marshal private key: %w", err)
	}

	privateKeyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: privateKeyBytes,
	})

	// Create SSH public key
	sshPublicKey, err := ssh.NewPublicKey(privateKey.Public())
	if err != nil {
		return fmt.Errorf("failed to create SSH public key: %w", err)
	}

	// Save private key
	if err := os.WriteFile(privateKeyPath, privateKeyPEM, 0o600); err != nil {
		return fmt.Errorf("failed to write private key: %w", err)
	}

	// Save public key in OpenSSH format
	publicKeyContent := ssh.MarshalAuthorizedKey(sshPublicKey)
	if err := os.WriteFile(publicKeyPath, publicKeyContent, 0o644); err != nil {
		return fmt.Errorf("failed to write public key: %w", err)
	}

	return nil
}

// getHostKey retrieves the SSH host key from a running container.
// Uses exponential backoff since sshd may not be fully ready even when the port
// is listening, especially under heavy parallel test load.
func getHostKey(ctx context.Context, container testcontainers.Container) (string, error) {
	maxRetries := 15
	retryDelay := 500 * time.Millisecond
	maxDelay := 5 * time.Second

	var lastErr error
	for attempt := 1; attempt <= maxRetries; attempt++ {
		exitCode, output, err := container.Exec(ctx, []string{
			"ssh-keyscan", "-t", "rsa,ecdsa,ed25519", "localhost",
		})
		if err != nil {
			lastErr = fmt.Errorf("failed to exec ssh-keyscan: %w", err)
			if sleepErr := sleepWithContext(ctx, retryDelay); sleepErr != nil {
				return "", fmt.Errorf("context cancelled while getting host key: %w", sleepErr)
			}
			retryDelay = backoff(retryDelay, maxDelay)
			continue
		}

		outputBytes, err := io.ReadAll(output)
		if err != nil {
			lastErr = fmt.Errorf("failed to read output: %w", err)
			if sleepErr := sleepWithContext(ctx, retryDelay); sleepErr != nil {
				return "", fmt.Errorf("context cancelled while getting host key: %w", sleepErr)
			}
			retryDelay = backoff(retryDelay, maxDelay)
			continue
		}

		if exitCode != 0 {
			lastErr = fmt.Errorf("ssh-keyscan failed with exit code %d", exitCode)
			if sleepErr := sleepWithContext(ctx, retryDelay); sleepErr != nil {
				return "", fmt.Errorf("context cancelled while getting host key: %w", sleepErr)
			}
			retryDelay = backoff(retryDelay, maxDelay)
			continue
		}

		outputStr := string(outputBytes)
		key, err := parseSSHKeyScanOutput(outputStr)
		if err != nil {
			lastErr = err
			if sleepErr := sleepWithContext(ctx, retryDelay); sleepErr != nil {
				return "", fmt.Errorf("context cancelled while getting host key: %w", sleepErr)
			}
			retryDelay = backoff(retryDelay, maxDelay)
			continue
		}

		return key, nil
	}

	return "", fmt.Errorf("failed to get host key after %d attempts: %w", maxRetries, lastErr)
}

func backoff(current, max time.Duration) time.Duration {
	next := current * 2
	if next > max {
		return max
	}
	return next
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// parseSSHKeyScanOutput extracts the key type and key from ssh-keyscan output.
func parseSSHKeyScanOutput(output string) (string, error) {
	lines := strings.Split(output, "\n")
	if len(lines) == 0 {
		return "", fmt.Errorf("no host key found in ssh-keyscan output")
	}

	// Find the first valid line (skip comments)
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		// Line format: "hostname keytype key"
		// Split on first space to separate hostname from key data
		parts := strings.SplitN(trimmed, " ", 2)
		if len(parts) >= 2 {
			return parts[1], nil // Return "keytype key"
		}
	}

	return "", fmt.Errorf("failed to parse host key from output: %s", output)
}
