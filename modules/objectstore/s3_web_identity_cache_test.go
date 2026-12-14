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
	ctx := t.Context()
	stsErr := errors.New("STS unavailable")
	start := time.Now()
	now := start
	initial := aws.Credentials{AccessKeyID: "initial-key", CanExpire: true, Expires: start.Add(15 * time.Minute)}
	updated := aws.Credentials{AccessKeyID: "rotated-key", CanExpire: true, Expires: start.Add(20 * time.Minute)}
	calls := 0
	cache := &webIdentityCredentialsCache{
		now: func() time.Time { return now },
		provider: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			calls++
			switch calls {
			case 1:
				return initial, nil
			case 2:
				return aws.Credentials{}, stsErr
			default:
				return updated, nil
			}
		}),
	}

	if first, err := cache.Retrieve(ctx); err != nil || first != initial {
		t.Fatalf("initial credentials differ from STS response, error = %v", err)
	}
	now = start.Add(5*time.Minute - time.Second)
	if cached, err := cache.Retrieve(ctx); err != nil || cached != initial || calls != 1 {
		t.Fatalf("expected cached credentials before refresh, error = %v, STS exchanges = %d", err, calls)
	}
	now = start.Add(5 * time.Minute)
	if cached, err := cache.Retrieve(ctx); !errors.Is(err, stsErr) || cached != (aws.Credentials{}) || calls != 2 {
		t.Fatalf("expected refresh failure with 10 minutes left on the cached session, error = %v, STS exchanges = %d", err, calls)
	}
	if refreshed, err := cache.Retrieve(ctx); err != nil || refreshed != updated || calls != 3 {
		t.Fatalf("immediate retry failed, expiry = %v, error = %v, STS exchanges = %d", refreshed.Expires, err, calls)
	}
}

func TestWebIdentityCredentialsCacheConcurrentRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		release := make(chan struct{})
		start := time.Now()
		now := start
		cache := &webIdentityCredentialsCache{
			now: func() time.Time { return now },
			provider: aws.CredentialsProviderFunc(func(ctx context.Context) (aws.Credentials, error) {
				if calls.Add(1) > 1 {
					select {
					case <-release:
					case <-ctx.Done():
						return aws.Credentials{}, ctx.Err()
					}
				}
				return aws.Credentials{CanExpire: true, Expires: now.Add(time.Hour)}, nil
			}),
		}
		ctx := context.Background()
		if _, err := cache.Retrieve(ctx); err != nil {
			t.Fatal(err)
		}
		now = start.Add(webIdentityRefreshInterval)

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
