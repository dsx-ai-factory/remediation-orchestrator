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
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

type tenantScopedObjectStoreProvider struct {
	provider ObjectStoreProvider
}

func newTenantScopedObjectStoreProvider(provider ObjectStoreProvider) *tenantScopedObjectStoreProvider {
	return &tenantScopedObjectStoreProvider{provider: provider}
}

func tenantObjectPrefix(ctx context.Context) string {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	// Preserve the default tenant's legacy keyspace so existing single-tenant data remains addressable.
	if tenantUUID == tenant.DefaultTenantUUID {
		return ""
	}
	return tenantUUID.String() + "/"
}

func scopedObjectKey(tenantPrefix, objectKey string) string {
	// Presigned upload flows can return a physical key, so accept only the caller's own prefix idempotently.
	if tenantPrefix == "" || strings.HasPrefix(objectKey, tenantPrefix) {
		return objectKey
	}
	return tenantPrefix + objectKey
}

func (p *tenantScopedObjectStoreProvider) ObjectExists(ctx context.Context, bucketName, objectKey string) (bool, int64, error) {
	tenantPrefix := tenantObjectPrefix(ctx)
	return p.provider.ObjectExists(ctx, bucketName, scopedObjectKey(tenantPrefix, objectKey))
}

func (p *tenantScopedObjectStoreProvider) GetObject(ctx context.Context, bucketName, objectKey string, data []byte, offset *uint) (int, error) {
	tenantPrefix := tenantObjectPrefix(ctx)
	return p.provider.GetObject(ctx, bucketName, scopedObjectKey(tenantPrefix, objectKey), data, offset)
}

func (p *tenantScopedObjectStoreProvider) GetObjectReader(ctx context.Context, bucketName, objectKey string, data []byte, offset *uint) (io.ReadCloser, error) {
	tenantPrefix := tenantObjectPrefix(ctx)
	return p.provider.GetObjectReader(ctx, bucketName, scopedObjectKey(tenantPrefix, objectKey), data, offset)
}

func (p *tenantScopedObjectStoreProvider) List(ctx context.Context, bucketName, prefix string) ([]string, error) {
	tenantPrefix := tenantObjectPrefix(ctx)
	objects, err := p.provider.List(ctx, bucketName, scopedObjectKey(tenantPrefix, prefix))
	if tenantPrefix == "" {
		return objects, err
	}
	if objects == nil {
		return nil, err
	}

	logicalObjects := make([]string, len(objects))
	for i, object := range objects {
		logicalObject, ok := strings.CutPrefix(object, tenantPrefix)
		if !ok {
			return nil, errors.Join(
				fmt.Errorf("object store provider returned key %q outside tenant prefix %q", object, tenantPrefix),
				err,
			)
		}
		logicalObjects[i] = logicalObject
	}
	return logicalObjects, err
}

func (p *tenantScopedObjectStoreProvider) Upload(ctx context.Context, bucketName, objectKey string, reader io.ReadCloser) error {
	tenantPrefix := tenantObjectPrefix(ctx)
	return p.provider.Upload(ctx, bucketName, scopedObjectKey(tenantPrefix, objectKey), reader)
}

func (p *tenantScopedObjectStoreProvider) CreateReadOnlyPresignedURL(ctx context.Context, bucketName, objectKey string, duration time.Duration, l *slog.Logger) (*PresignedRequest, error) {
	tenantPrefix := tenantObjectPrefix(ctx)
	return p.provider.CreateReadOnlyPresignedURL(ctx, bucketName, scopedObjectKey(tenantPrefix, objectKey), duration, l)
}

func (p *tenantScopedObjectStoreProvider) CreateWritePresignedPost(ctx context.Context, bucketName, objectKey string, duration time.Duration, l *slog.Logger) (*PresignedPost, error) {
	tenantPrefix := tenantObjectPrefix(ctx)
	return p.provider.CreateWritePresignedPost(ctx, bucketName, scopedObjectKey(tenantPrefix, objectKey), duration, l)
}

func (p *tenantScopedObjectStoreProvider) CreateImmutableWritePresignedURL(ctx context.Context, bucketName, objectKey string, duration time.Duration, l *slog.Logger) (*PresignedRequest, error) {
	provider, ok := p.provider.(immutableObjectStoreProvider)
	if !ok {
		return nil, fmt.Errorf("object store backend does not support immutable writes")
	}
	tenantPrefix := tenantObjectPrefix(ctx)
	return provider.CreateImmutableWritePresignedURL(ctx, bucketName, scopedObjectKey(tenantPrefix, objectKey), duration, l)
}

func (p *tenantScopedObjectStoreProvider) VerifyObject(ctx context.Context, bucketName, objectKey, expectedSHA256 string, expectedSize int64) (*VerifiedObject, error) {
	provider, ok := p.provider.(immutableObjectStoreProvider)
	if !ok {
		return nil, fmt.Errorf("object store backend does not support immutable object verification")
	}
	tenantPrefix := tenantObjectPrefix(ctx)
	return provider.VerifyObject(ctx, bucketName, scopedObjectKey(tenantPrefix, objectKey), expectedSHA256, expectedSize)
}
