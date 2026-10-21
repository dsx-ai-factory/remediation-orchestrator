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
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"
)

type objectStoreProviderFactory func(context.Context, *ModuleConfig) (ObjectStoreProvider, error)

type lazyObjectStoreProvider struct {
	config  ModuleConfig
	factory objectStoreProviderFactory

	mu       sync.Mutex
	provider ObjectStoreProvider
}

func newLazyObjectStoreProvider(mc *ModuleConfig) *lazyObjectStoreProvider {
	configCopy := *mc
	return &lazyObjectStoreProvider{
		config:  configCopy,
		factory: newProvider,
	}
}

func (p *lazyObjectStoreProvider) get(ctx context.Context) (ObjectStoreProvider, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.provider != nil {
		return p.provider, nil
	}

	provider, err := p.factory(ctx, &p.config)
	if err != nil {
		return nil, fmt.Errorf("creating object store provider: %w", err)
	}
	p.provider = provider
	return provider, nil
}

func (p *lazyObjectStoreProvider) ObjectExists(ctx context.Context, bucketName, objectKey string) (bool, int64, error) {
	provider, err := p.get(ctx)
	if err != nil {
		return false, 0, err
	}
	return provider.ObjectExists(ctx, bucketName, objectKey)
}

func (p *lazyObjectStoreProvider) GetObject(ctx context.Context, bucketName, objectKey string, data []byte, offset *uint) (int, error) {
	provider, err := p.get(ctx)
	if err != nil {
		return 0, err
	}
	return provider.GetObject(ctx, bucketName, objectKey, data, offset)
}

func (p *lazyObjectStoreProvider) GetObjectReader(ctx context.Context, bucketName, objectKey string, data []byte, offset *uint) (io.ReadCloser, error) {
	provider, err := p.get(ctx)
	if err != nil {
		return nil, err
	}
	return provider.GetObjectReader(ctx, bucketName, objectKey, data, offset)
}

func (p *lazyObjectStoreProvider) List(ctx context.Context, bucketName, prefix string) ([]string, error) {
	provider, err := p.get(ctx)
	if err != nil {
		return nil, err
	}
	return provider.List(ctx, bucketName, prefix)
}

func (p *lazyObjectStoreProvider) Upload(ctx context.Context, bucketName, objectKey string, reader io.ReadCloser) error {
	provider, err := p.get(ctx)
	if err != nil {
		reader.Close()
		return err
	}
	return provider.Upload(ctx, bucketName, objectKey, reader)
}

func (p *lazyObjectStoreProvider) CreateReadOnlyPresignedURL(ctx context.Context, bucketName, objectKey string, duration time.Duration, l *slog.Logger) (*PresignedRequest, error) {
	provider, err := p.get(ctx)
	if err != nil {
		return nil, err
	}
	return provider.CreateReadOnlyPresignedURL(ctx, bucketName, objectKey, duration, l)
}

func (p *lazyObjectStoreProvider) CreateWritePresignedPost(ctx context.Context, bucketName, objectKey string, duration time.Duration, l *slog.Logger) (*PresignedPost, error) {
	provider, err := p.get(ctx)
	if err != nil {
		return nil, err
	}
	return provider.CreateWritePresignedPost(ctx, bucketName, objectKey, duration, l)
}

func (p *lazyObjectStoreProvider) CreateImmutableWritePresignedURL(ctx context.Context, bucketName, objectKey string, duration time.Duration, l *slog.Logger) (*PresignedRequest, error) {
	provider, err := p.get(ctx)
	if err != nil {
		return nil, err
	}
	immutableProvider, ok := provider.(immutableObjectStoreProvider)
	if !ok {
		return nil, fmt.Errorf("object store backend does not support immutable writes")
	}
	return immutableProvider.CreateImmutableWritePresignedURL(ctx, bucketName, objectKey, duration, l)
}

func (p *lazyObjectStoreProvider) VerifyObject(ctx context.Context, bucketName, objectKey, expectedSHA256 string, expectedSize int64) (*VerifiedObject, error) {
	provider, err := p.get(ctx)
	if err != nil {
		return nil, err
	}
	immutableProvider, ok := provider.(immutableObjectStoreProvider)
	if !ok {
		return nil, fmt.Errorf("object store backend does not support immutable object verification")
	}
	return immutableProvider.VerifyObject(ctx, bucketName, objectKey, expectedSHA256, expectedSize)
}
