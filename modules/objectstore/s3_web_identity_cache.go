// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package objectstore

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"golang.org/x/sync/singleflight"
)

const (
	webIdentityRefreshInterval = 20 * time.Minute
	webIdentityRefreshTimeout  = 30 * time.Second
)

type webIdentityCacheEntry struct {
	credentials aws.Credentials
	refreshAt   time.Time
}

type webIdentityPresignRefreshKey struct{}

// The SDK can look up credentials more than once for the same presign.
type webIdentityPresignRefresh struct {
	rejectedExpiry time.Time
	once           sync.Once
	credentials    aws.Credentials
	err            error
}

type webIdentityRefreshResult struct {
	credentials aws.Credentials
	exchanged   bool
}

// webIdentityCredentialsCache tracks when to refresh separately from the STS expiry
// used for presigning. Unlike the SDK's ExpiryWindow, it preserves Credentials.Expires.
type webIdentityCredentialsCache struct {
	provider aws.CredentialsProvider
	now      func() time.Time
	current  atomic.Pointer[webIdentityCacheEntry]
	refresh  singleflight.Group
}

func (c *webIdentityCredentialsCache) Retrieve(ctx context.Context) (aws.Credentials, error) {
	if presign, ok := ctx.Value(webIdentityPresignRefreshKey{}).(*webIdentityPresignRefresh); ok {
		presign.once.Do(func() {
			presign.credentials, presign.err = c.retrieve(ctx, presign.rejectedExpiry)
		})
		return presign.credentials, presign.err
	}
	return c.retrieve(ctx, time.Time{})
}

func (c *webIdentityCredentialsCache) retrieve(ctx context.Context, rejectedExpiry time.Time) (aws.Credentials, error) {
	for {
		if credentials, ok := c.cachedCredentials(rejectedExpiry); ok {
			return credentials, nil
		}
		if err := ctx.Err(); err != nil {
			return aws.Credentials{}, err
		}

		refresh := c.refresh.DoChan("credentials", func() (any, error) {
			return c.refreshCredentials(ctx, rejectedExpiry)
		})
		select {
		case <-ctx.Done():
			return aws.Credentials{}, ctx.Err()
		case result := <-refresh:
			if result.Err != nil {
				return aws.Credentials{}, result.Err
			}
			resolved := result.Val.(webIdentityRefreshResult)
			// A concurrent ordinary lookup may have reused the session this presign rejected.
			if resolved.exchanged || !resolved.credentials.Expires.Equal(rejectedExpiry) {
				return resolved.credentials, nil
			}
		}
	}
}

func (c *webIdentityCredentialsCache) refreshCredentials(ctx context.Context, rejectedExpiry time.Time) (webIdentityRefreshResult, error) {
	// A previous refresh can finish between the first cache check and DoChan.
	if credentials, ok := c.cachedCredentials(rejectedExpiry); ok {
		return webIdentityRefreshResult{credentials: credentials}, nil
	}

	// A caller can stop waiting without canceling the shared exchange.
	refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), webIdentityRefreshTimeout)
	defer cancel()
	credentials, err := c.provider.Retrieve(refreshCtx)
	if err != nil {
		return webIdentityRefreshResult{}, fmt.Errorf("refresh S3 web identity credentials: %w", err)
	}

	now := c.now()
	remaining := credentials.Expires.Sub(now)
	if !credentials.CanExpire || remaining <= 0 {
		return webIdentityRefreshResult{}, errors.New("STS returned web identity credentials without a future expiry")
	}
	c.current.Store(&webIdentityCacheEntry{
		credentials: credentials,
		refreshAt:   now.Add(min(webIdentityRefreshInterval, remaining/3)),
	})
	return webIdentityRefreshResult{credentials: credentials, exchanged: true}, nil
}

func (c *webIdentityCredentialsCache) cachedCredentials(rejectedExpiry time.Time) (aws.Credentials, bool) {
	entry := c.current.Load()
	if entry != nil && !entry.credentials.Expires.Equal(rejectedExpiry) {
		now := c.now()
		if now.Before(entry.refreshAt) && now.Before(entry.credentials.Expires) {
			return entry.credentials, true
		}
	}
	return aws.Credentials{}, false
}

func (c *webIdentityCredentialsCache) ProviderSources() []aws.CredentialSource {
	if provider, ok := c.provider.(interface{ ProviderSources() []aws.CredentialSource }); ok {
		return provider.ProviderSources()
	}
	return nil
}
