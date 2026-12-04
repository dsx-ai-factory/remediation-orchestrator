// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"context"
	"fmt"
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"go.temporal.io/sdk/temporal"
)

type httpPublicationTransport struct{ client filePoster }

func (t httpPublicationTransport) Configured(config Config) error {
	if t.client == nil {
		return fmt.Errorf("shared result-store publishing requires the HTTP module")
	}
	if config.AuthProfile != "" && !t.client.HasAuthProfile(config.AuthProfile) {
		return fmt.Errorf("shared result-store auth_profile %q is not configured in the HTTP module", config.AuthProfile)
	}
	return nil
}

func (t httpPublicationTransport) Validate(config Config) error {
	if err := t.Configured(config); err != nil {
		return err
	}
	if config.AuthProfile != "" {
		if err := t.client.ValidateAuthProfileURL(config.AuthProfile, config.BaseURL); err != nil {
			return fmt.Errorf("publication destination: %w", err)
		}
	}
	return nil
}

func (t httpPublicationTransport) Publish(ctx context.Context, config Config, document *scriptrt.File, adapter publicationAdapter, metadata publicationMetadata) error {
	ctx, document = adapter.Prepare(ctx, document, metadata)
	response, err := t.client.PostFile(ctx, config.BaseURL, document, nil, config.AuthProfile, "application/json")
	if err != nil {
		return err
	}
	if response == nil {
		return fmt.Errorf("HTTP module returned no response")
	}
	if adapter.Accepted(response) {
		return nil
	}
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return temporal.NewNonRetryableApplicationError("response did not confirm HTTP export acceptance", "ResultStoreInvalidReceipt", nil)
	}
	message := fmt.Sprintf("publish result-store document: HTTP status %d", response.StatusCode)
	if response.StatusCode == http.StatusRequestTimeout || response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500 && response.StatusCode <= 599 {
		return temporal.NewApplicationErrorWithOptions(message, "ResultStoreRetryableStatus",
			temporal.ApplicationErrorOptions{NextRetryDelay: response.RetryAfter})
	}
	return temporal.NewNonRetryableApplicationError(message, "ResultStoreRejectedDocument", nil)
}
