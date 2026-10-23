// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package objectstore

import (
	"context"
	"io"
	"log/slog"
	"time"
)

type ObjectStoreProvider interface {
	ObjectExists(ctx context.Context, bucketName, objectKey string) (bool, int64, error)
	GetObject(ctx context.Context, bucketName, objectKey string, data []byte, offset *uint) (int, error)
	GetObjectReader(ctx context.Context, bucketName, objectKey string, data []byte, offset *uint) (io.ReadCloser, error)
	List(ctx context.Context, bucketName, prefix string) ([]string, error)
	Upload(ctx context.Context, bucketName, objectKey string, reader io.ReadCloser) error
	CreateReadOnlyPresignedURL(ctx context.Context, bucketName, objectKey string, duration time.Duration, l *slog.Logger) (*PresignedRequest, error)
	CreateWritePresignedPost(ctx context.Context, bucketName, objectKey string, duration time.Duration, l *slog.Logger) (*PresignedPost, error)
}
