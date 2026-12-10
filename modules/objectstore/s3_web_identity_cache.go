// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package objectstore

import (
	"context"
	"errors"
	"fmt"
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

// webIdentityCredentialsCache tracks when to refresh separately from the STS expiry
// used for presigning. Unlike the SDK's ExpiryWindow, it preserves Credentials.Expires.
type webIdentityCredentialsCache struct {
	provider aws.CredentialsProvider
	now      func() time.Time
	current  atomic.Pointer[webIdentityCacheEntry]
	refresh  singleflight.Group
}

func (c *webIdentityCredentialsCache) Retrieve(ctx context.Context) (aws.Credentials, error) {
	if credentials, ok := c.cachedCredentials(); ok {
		return credentials, nil
	}
	if err := ctx.Err(); err != nil {
		return aws.Credentials{}, err
	}

	refresh := c.refresh.DoChan("credentials", func() (any, error) {
		// A previous refresh can finish between the first cache check and DoChan.
		if credentials, ok := c.cachedCredentials(); ok {
			return credentials, nil
		}

		// A caller can stop waiting without canceling the shared exchange.
		refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), webIdentityRefreshTimeout)
		defer cancel()
		credentials, err := c.provider.Retrieve(refreshCtx)
		if err != nil {
			return nil, fmt.Errorf("refresh S3 web identity credentials: %w", err)
		}

		now := c.now()
		remaining := credentials.Expires.Sub(now)
		if !credentials.CanExpire || remaining <= 0 {
			return nil, errors.New("STS returned web identity credentials without a future expiry")
		}
		c.current.Store(&webIdentityCacheEntry{
			credentials: credentials,
			refreshAt:   now.Add(min(webIdentityRefreshInterval, remaining/3)),
		})
		return credentials, nil
	})
	select {
	case <-ctx.Done():
		return aws.Credentials{}, ctx.Err()
	case result := <-refresh:
		if result.Err != nil {
			return aws.Credentials{}, result.Err
		}
		return result.Val.(aws.Credentials), nil
	}
}

func (c *webIdentityCredentialsCache) cachedCredentials() (aws.Credentials, bool) {
	entry := c.current.Load()
	if entry != nil {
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
