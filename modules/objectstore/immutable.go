// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package objectstore

import (
	"context"
	"log/slog"
	"time"
)

// VerifiedObject records the immutable identity and content digest of an
// object after reading it back from storage.
type VerifiedObject struct {
	URI        string
	ObjectPath string
	Generation int64
	SHA256     string
	Size       int64
}

// immutableObjectStoreProvider is implemented by backends that can authorize
// create-only writes and verify the resulting immutable object.
type immutableObjectStoreProvider interface {
	CreateImmutableWritePresignedURL(ctx context.Context, bucketName, objectKey string, duration time.Duration, l *slog.Logger) (*PresignedRequest, error)
	VerifyObject(ctx context.Context, bucketName, objectKey, expectedSHA256 string, expectedSize int64) (*VerifiedObject, error)
}
