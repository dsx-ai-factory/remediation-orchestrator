// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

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
