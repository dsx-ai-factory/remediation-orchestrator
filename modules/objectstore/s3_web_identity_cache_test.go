// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package objectstore

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
)

func TestWebIdentityCredentialsCacheShortSessionAndRefreshFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		stsErr := errors.New("STS unavailable")
		calls := 0
		cache := &webIdentityCredentialsCache{
			now: time.Now,
			provider: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
				calls++
				if calls == 2 {
					return aws.Credentials{}, stsErr
				}
				return aws.Credentials{CanExpire: true, Expires: time.Now().Add(15 * time.Minute)}, nil
			}),
		}

		initialExpiry := time.Now().Add(15 * time.Minute)
		first, err := cache.Retrieve(ctx)
		if err != nil || !first.Expires.Equal(initialExpiry) {
			t.Fatalf("initial expiry = %v, error = %v, want %v", first.Expires, err, initialExpiry)
		}
		time.Sleep(4 * time.Minute)
		cached, err := cache.Retrieve(ctx)
		if err != nil || !cached.Expires.Equal(initialExpiry) || calls != 1 {
			t.Fatalf("cache hit expiry = %v, error = %v, STS exchanges = %d", cached.Expires, err, calls)
		}
		time.Sleep(time.Minute)
		if _, refreshErr := cache.Retrieve(ctx); !errors.Is(refreshErr, stsErr) {
			t.Fatalf("refresh error = %v, want %v", refreshErr, stsErr)
		}
		refreshed, err := cache.Retrieve(ctx)
		if err != nil || !refreshed.Expires.Equal(initialExpiry.Add(5*time.Minute)) || calls != 3 {
			t.Fatalf("retry expiry = %v, error = %v, STS exchanges = %d", refreshed.Expires, err, calls)
		}
	})
}

func TestWebIdentityCredentialsCacheConcurrentRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		release := make(chan struct{})
		cache := &webIdentityCredentialsCache{
			now: time.Now,
			provider: aws.CredentialsProviderFunc(func(ctx context.Context) (aws.Credentials, error) {
				if calls.Add(1) > 1 {
					select {
					case <-release:
					case <-ctx.Done():
						return aws.Credentials{}, ctx.Err()
					}
				}
				return aws.Credentials{CanExpire: true, Expires: time.Now().Add(time.Hour)}, nil
			}),
		}
		ctx := context.Background()
		if _, err := cache.Retrieve(ctx); err != nil {
			t.Fatal(err)
		}
		time.Sleep(webIdentityRefreshInterval)

		firstCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		first := make(chan error, 1)
		go func() {
			_, err := cache.Retrieve(firstCtx)
			first <- err
		}()
		synctest.Wait()

		const waiters = 5
		results := make(chan error, waiters)
		for range waiters {
			go func() {
				_, err := cache.Retrieve(ctx)
				results <- err
			}()
		}
		synctest.Wait()
		cancel()
		if err := <-first; !errors.Is(err, context.Canceled) {
			t.Errorf("first waiter error = %v, want context.Canceled", err)
		}

		close(release)
		for range waiters {
			if err := <-results; err != nil {
				t.Errorf("shared refresh error = %v", err)
			}
		}
		if got := calls.Load(); got != 2 {
			t.Errorf("STS exchanges = %d, want one initial exchange and one shared refresh", got)
		}
	})
}
