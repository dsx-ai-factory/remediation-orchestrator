// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"path"

	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

type objectstorePublicationTransport struct {
	store ObjectStore
}

func (t objectstorePublicationTransport) Configured(config ResolvedConfig) error {
	if config.ObjectstoreDestination == nil {
		return fmt.Errorf("objectstore publication requires a recorded destination")
	}
	if t.store.Destination() != *config.ObjectstoreDestination {
		return fmt.Errorf("objectstore module %q no longer matches the recorded backend or bucket", config.ObjectstoreModule)
	}
	return nil
}

func (t objectstorePublicationTransport) Validate(config ResolvedConfig) error {
	return t.Configured(config)
}

func (t objectstorePublicationTransport) Publish(ctx context.Context, config ResolvedConfig, document *scriptrt.File, adapter publicationAdapter, metadata publicationMetadata) error {
	if metadata.Kind != "dispatch" && metadata.Kind != "result" {
		return temporal.NewNonRetryableApplicationError("objectstore publication kind must be dispatch or result", "InvalidInput", nil)
	}
	if document.Size > maxPublicationDocumentBytes {
		return objectstoreDocumentTooLarge()
	}
	// Buffer the source once inside this activity so hashing and upload
	// preparation use the same original bytes without adding them to workflow history.
	reader, err := document.Open(ctx)
	if err != nil {
		return err
	}
	var buffer bytes.Buffer
	hash := sha256.New()
	// The declared size can be missing or stale. Read one extra byte to
	// distinguish an exact fit from an oversized document.
	n, copyErr := io.Copy(io.MultiWriter(&buffer, hash), io.LimitReader(reader, maxPublicationDocumentBytes+1))
	closeErr := reader.Close()
	if n > maxPublicationDocumentBytes {
		return objectstoreDocumentTooLarge()
	}
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Content-addressed keys keep retries at the same destination and separate
	// dispatches from results even when callers use the same source filename.
	key := path.Join(config.KeyPrefix, metadata.Kind, fmt.Sprintf("%x.json", hash.Sum(nil)))
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("publication-buffer", bufferedPublicationFileSource{data: buffer.Bytes()})
	ctx = scriptrt.WithFileSourceRegistry(ctx, registry)
	buffered := scriptrt.NewFile(document.Name, "publication-buffer", "document")
	ctx, buffered = adapter.Prepare(ctx, buffered, metadata)
	// Successful storage means the upload completed. It does not mean an ETL
	// job or central result store has ingested the document.
	return t.store.UploadFileInActivity(ctx, buffered, key)
}

func objectstoreDocumentTooLarge() error {
	return temporal.NewNonRetryableApplicationError(
		fmt.Sprintf("objectstore publication document exceeds the %d-byte input limit", maxPublicationDocumentBytes),
		"InvalidExportDocument", nil)
}

type bufferedPublicationFileSource struct {
	data []byte
}

func (s bufferedPublicationFileSource) OpenFile(ctx context.Context, _, _ string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(s.data)), nil
}
