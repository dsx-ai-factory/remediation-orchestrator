// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path"

	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

type objectstorePublicationTransport struct {
	store ObjectStore
}

func (t objectstorePublicationTransport) Configured(config Config) error {
	return config.Validate()
}

func (t objectstorePublicationTransport) Validate(config Config) error {
	return t.Configured(config)
}

func (t objectstorePublicationTransport) checkRecordedDestination(config Config) error {
	if config.ObjectstoreDestination == nil {
		return fmt.Errorf("objectstore publication requires a recorded destination")
	}
	if t.store.Destination() != *config.ObjectstoreDestination {
		return fmt.Errorf("objectstore module %q no longer matches the recorded backend or bucket", config.ObjectstoreModule)
	}
	return nil
}

func (t objectstorePublicationTransport) Publish(ctx context.Context, config Config, document *scriptrt.File, adapter publicationAdapter, metadata publicationMetadata) error {
	if err := t.checkRecordedDestination(config); err != nil {
		return temporal.NewNonRetryableApplicationError(err.Error(), "ResultStoreInvalidConfiguration", nil)
	}
	if metadata.Kind != "dispatch" && metadata.Kind != "result" {
		return temporal.NewNonRetryableApplicationError("objectstore publication kind must be dispatch or result", "InvalidInput", nil)
	}
	// Stage the source once so hashing and upload preparation use the same
	// original bytes, without storing document content in workflow history.
	file, err := os.CreateTemp("", "result-publication-*")
	if err != nil {
		return fmt.Errorf("stage objectstore publication: %w", err)
	}
	defer os.Remove(file.Name())
	defer file.Close()
	reader, err := document.Open(ctx)
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(file, hash), reader)
	closeErr := reader.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	// Content-addressed keys keep retries at the same destination and separate
	// dispatches from results even when callers use the same source filename.
	key := path.Join(config.KeyPrefix, metadata.Kind, fmt.Sprintf("%x.json", hash.Sum(nil)))
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("publication-staging", stagedPublicationFileSource{path: file.Name()})
	ctx = scriptrt.WithFileSourceRegistry(ctx, registry)
	staged := scriptrt.NewFile(document.Name, "publication-staging", "document")
	ctx, staged = adapter.Prepare(ctx, staged, metadata)
	// Successful storage means the upload completed. It does not mean an ETL
	// job or central result store has ingested the document.
	return t.store.UploadFileInActivity(ctx, staged, key)
}

type stagedPublicationFileSource struct {
	path string
}

func (s stagedPublicationFileSource) OpenFile(ctx context.Context, _, _ string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return os.Open(s.path)
}
