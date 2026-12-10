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
		initial := aws.Credentials{
			AccessKeyID:     "initial-key",
			SecretAccessKey: "initial-secret",
			SessionToken:    "initial-session",
			Source:          "test-sts",
			CanExpire:       true,
			Expires:         time.Now().Add(15 * time.Minute),
		}
		calls := 0
		cache := &webIdentityCredentialsCache{
			now: time.Now,
			provider: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
				calls++
				switch calls {
				case 1:
					return initial, nil
				case 2:
					return aws.Credentials{}, stsErr
				default:
					return aws.Credentials{AccessKeyID: "rotated-key", CanExpire: true, Expires: time.Now().Add(15 * time.Minute)}, nil
				}
			}),
		}

		first, err := cache.Retrieve(ctx)
		if err != nil || first != initial {
			t.Fatalf("initial credentials differ from STS response, error = %v", err)
		}
		time.Sleep(4 * time.Minute)
		cached, err := cache.Retrieve(ctx)
		if err != nil || cached != initial || calls != 1 {
			t.Fatalf("credentials not reused before refresh, error = %v, STS exchanges = %d", err, calls)
		}
		time.Sleep(time.Minute)
		fallback, err := cache.Retrieve(ctx)
		if err != nil || fallback != initial || calls != 2 {
			t.Fatalf("credentials not reused after failed refresh, error = %v, STS exchanges = %d", err, calls)
		}
		time.Sleep(29 * time.Second)
		fallback, err = cache.Retrieve(ctx)
		if err != nil || fallback != initial || calls != 2 {
			t.Fatalf("credentials not reused during cooldown, error = %v, STS exchanges = %d", err, calls)
		}
		time.Sleep(time.Second)
		refreshed, err := cache.Retrieve(ctx)
		wantExpiry := initial.Expires.Add(5*time.Minute + 30*time.Second)
		if err != nil || refreshed.AccessKeyID != "rotated-key" || !refreshed.Expires.Equal(wantExpiry) || calls != 3 {
			t.Fatalf("retry expiry = %v, error = %v, STS exchanges = %d", refreshed.Expires, err, calls)
		}
	})
}

func TestWebIdentityCredentialsCacheExpiryOverridesCooldown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		stsErr := errors.New("STS unavailable")
		initial := aws.Credentials{CanExpire: true, Expires: time.Now().Add(15 * time.Minute)}
		calls := 0
		cache := &webIdentityCredentialsCache{
			now: time.Now,
			provider: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
				calls++
				if calls == 1 {
					return initial, nil
				}
				return aws.Credentials{}, stsErr
			}),
		}
		if _, err := cache.Retrieve(ctx); err != nil {
			t.Fatal(err)
		}
		time.Sleep(15*time.Minute - 10*time.Second)
		if cached, err := cache.Retrieve(ctx); err != nil || cached != initial || calls != 2 {
			t.Fatalf("credentials not reused before expiry, error = %v, STS exchanges = %d", err, calls)
		}
		time.Sleep(10 * time.Second)
		if cached, err := cache.Retrieve(ctx); !errors.Is(err, stsErr) || cached != (aws.Credentials{}) || calls != 3 {
			t.Fatalf("expected failed exchange at expiry during cooldown, error = %v, STS exchanges = %d", err, calls)
		}
	})
}

func TestWebIdentityCredentialsCacheRefreshFailureWithoutValidCredentials(t *testing.T) {
	for _, tc := range []struct {
		name          string
		cacheLifetime time.Duration
	}{
		{name: "initial exchange fails"},
		{name: "credentials expire during exchange", cacheLifetime: 15 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				stsErr := errors.New("STS unavailable")
				failNext := tc.cacheLifetime == 0
				cache := &webIdentityCredentialsCache{
					now: time.Now,
					provider: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
						if failNext {
							failNext = false
							time.Sleep(10 * time.Second)
							return aws.Credentials{}, stsErr
						}
						return aws.Credentials{CanExpire: true, Expires: time.Now().Add(15 * time.Minute)}, nil
					}),
				}
				if tc.cacheLifetime > 0 {
					if _, err := cache.Retrieve(ctx); err != nil {
						t.Fatal(err)
					}
					failNext = true
					time.Sleep(tc.cacheLifetime - 5*time.Second)
				}
				if cached, err := cache.Retrieve(ctx); !errors.Is(err, stsErr) || cached != (aws.Credentials{}) {
					t.Fatalf("expected failed exchange without valid credentials, error = %v", err)
				}
				if refreshed, err := cache.Retrieve(ctx); err != nil || !refreshed.Expires.After(time.Now()) {
					t.Fatalf("immediate retry failed, expiry = %v, error = %v", refreshed.Expires, err)
				}
			})
		})
	}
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
