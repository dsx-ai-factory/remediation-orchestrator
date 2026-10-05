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
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/testsuite"
)

type objectstoreContextKey struct{}

type fakeObjectStoreProvider struct {
	objectExists               func(context.Context, string, string) (bool, int64, error)
	getObjectReader            func(context.Context, string, string, []byte, *uint) (io.ReadCloser, error)
	list                       func(context.Context, string, string) ([]string, error)
	upload                     func(context.Context, string, string, io.ReadCloser) error
	createReadOnlyPresignedURL func(context.Context, string, string, time.Duration, *slog.Logger) (*PresignedRequest, error)
}

type recordingReadCloser struct {
	*strings.Reader
	closed bool
}

func (r *recordingReadCloser) Close() error {
	r.closed = true
	return nil
}

func (p *fakeObjectStoreProvider) ObjectExists(ctx context.Context, bucketName, objectKey string) (bool, int64, error) {
	if p.objectExists != nil {
		return p.objectExists(ctx, bucketName, objectKey)
	}
	return true, 1, nil
}

func (p *fakeObjectStoreProvider) GetObject(ctx context.Context, bucketName, objectKey string, data []byte, offset *uint) (int, error) {
	reader, err := p.GetObjectReader(ctx, bucketName, objectKey, data, offset)
	if err != nil {
		return 0, err
	}
	defer reader.Close()
	return reader.Read(data)
}

func (p *fakeObjectStoreProvider) GetObjectReader(ctx context.Context, bucketName, objectKey string, data []byte, offset *uint) (io.ReadCloser, error) {
	if p.getObjectReader != nil {
		return p.getObjectReader(ctx, bucketName, objectKey, data, offset)
	}
	return io.NopCloser(strings.NewReader("object")), nil
}

func (p *fakeObjectStoreProvider) List(ctx context.Context, bucketName, prefix string) ([]string, error) {
	if p.list != nil {
		return p.list(ctx, bucketName, prefix)
	}
	return []string{"object"}, nil
}

func (p *fakeObjectStoreProvider) Upload(ctx context.Context, bucketName, objectKey string, reader io.ReadCloser) error {
	if p.upload != nil {
		return p.upload(ctx, bucketName, objectKey, reader)
	}
	reader.Close()
	return nil
}

func (p *fakeObjectStoreProvider) CreateReadOnlyPresignedURL(ctx context.Context, bucketName, objectKey string, duration time.Duration, l *slog.Logger) (*PresignedRequest, error) {
	if p.createReadOnlyPresignedURL != nil {
		return p.createReadOnlyPresignedURL(ctx, bucketName, objectKey, duration, l)
	}
	return &PresignedRequest{URL: "https://object.example/read", Method: "GET", SignedHeader: map[string][]string{}}, nil
}

func (p *fakeObjectStoreProvider) CreateWritePresignedPost(ctx context.Context, bucketName, objectKey string, duration time.Duration, l *slog.Logger) (*PresignedPost, error) {
	return &PresignedPost{URL: "https://object.example/write", Fields: map[string]string{}}, nil
}

func TestLazyObjectStoreProviderCreatesProviderOnRuntimePathsWithCallerContext(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		checkContext bool
		call         func(context.Context, *lazyObjectStoreProvider) error
	}{
		{
			name: "activity",
			call: func(ctx context.Context, provider *lazyObjectStoreProvider) error {
				activity := newActivity(provider, "bucket", "source")
				testSuite := &testsuite.WorkflowTestSuite{}
				env := testSuite.NewTestActivityEnvironment()
				env.RegisterActivity(activity.getFile)
				_, err := env.ExecuteActivity(activity.getFile, getFileArgs{FilePath: "path"})
				return err
			},
		},
		{
			name:         "file source",
			checkContext: true,
			call: func(ctx context.Context, provider *lazyObjectStoreProvider) error {
				source := newFileSource(provider)
				reader, err := source.OpenFile(ctx, "path", "s3://bucket/path")
				if err != nil {
					return err
				}
				return reader.Close()
			},
		},
		{
			name:         "direct helper",
			checkContext: true,
			call: func(ctx context.Context, provider *lazyObjectStoreProvider) error {
				module := &Module{activity: newActivity(provider, "bucket", "source")}
				_, err := module.CreateReadOnlyPresignedURLDirect(ctx, "path", time.Minute, slogt.New(t))
				return err
			},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			calls := 0
			provider := &lazyObjectStoreProvider{
				config: ModuleConfig{Backend: backendGCS, BucketName: "bucket"},
				factory: func(ctx context.Context, mc *ModuleConfig) (ObjectStoreProvider, error) {
					calls++
					if tt.checkContext && ctx.Value(objectstoreContextKey{}) != tt.name {
						got := ctx.Value(objectstoreContextKey{})
						t.Fatalf("factory context marker = %v, want %q", got, tt.name)
					}
					return &fakeObjectStoreProvider{}, nil
				},
			}

			ctx := context.WithValue(context.Background(), objectstoreContextKey{}, tt.name)
			if err := tt.call(ctx, provider); err != nil {
				t.Fatalf("runtime path failed: %v", err)
			}
			if calls != 1 {
				t.Fatalf("factory calls = %d, want 1", calls)
			}
		})
	}
}

func TestLazyObjectStoreProviderCachesSuccessAndRetriesFailures(t *testing.T) {
	t.Parallel()

	calls := 0
	provider := &lazyObjectStoreProvider{
		config: ModuleConfig{Backend: backendS3, BucketName: "bucket"},
		factory: func(ctx context.Context, mc *ModuleConfig) (ObjectStoreProvider, error) {
			calls++
			if calls == 1 {
				return nil, errors.New("temporary provider failure")
			}
			return &fakeObjectStoreProvider{}, nil
		},
	}

	if _, err := provider.List(context.Background(), "bucket", "prefix"); err == nil {
		t.Fatal("first List succeeded, want provider construction error")
	}
	if calls != 1 {
		t.Fatalf("factory calls after failure = %d, want 1", calls)
	}

	if _, err := provider.List(context.Background(), "bucket", "prefix"); err != nil {
		t.Fatalf("second List failed: %v", err)
	}
	if calls != 2 {
		t.Fatalf("factory calls after retry = %d, want 2", calls)
	}

	if err := provider.Upload(context.Background(), "bucket", "key", io.NopCloser(strings.NewReader("body"))); err != nil {
		t.Fatalf("Upload failed: %v", err)
	}
	if calls != 2 {
		t.Fatalf("factory calls after cached provider use = %d, want 2", calls)
	}
}

func TestLazyObjectStoreProviderKeepsCachedProviderAfterOperationError(t *testing.T) {
	t.Parallel()

	calls := 0
	provider := &lazyObjectStoreProvider{
		config: ModuleConfig{Backend: backendS3, BucketName: "bucket"},
		factory: func(ctx context.Context, mc *ModuleConfig) (ObjectStoreProvider, error) {
			calls++
			return &fakeObjectStoreProvider{
				list: func(context.Context, string, string) ([]string, error) {
					return nil, errors.New("runtime list failure")
				},
			}, nil
		},
	}

	if _, err := provider.List(context.Background(), "bucket", "prefix"); err == nil {
		t.Fatal("List succeeded, want runtime operation error")
	}
	if _, _, err := provider.ObjectExists(context.Background(), "bucket", "key"); err != nil {
		t.Fatalf("ObjectExists failed after operation error: %v", err)
	}
	if calls != 1 {
		t.Fatalf("factory calls = %d, want 1", calls)
	}
}

func TestLazyObjectStoreProviderClosesUploadReaderOnConstructionFailure(t *testing.T) {
	t.Parallel()

	provider := &lazyObjectStoreProvider{
		config: ModuleConfig{Backend: backendS3, BucketName: "bucket"},
		factory: func(ctx context.Context, mc *ModuleConfig) (ObjectStoreProvider, error) {
			return nil, errors.New("provider construction failed")
		},
	}
	reader := &recordingReadCloser{Reader: strings.NewReader("body")}

	if err := provider.Upload(context.Background(), "bucket", "key", reader); err == nil {
		t.Fatal("Upload succeeded, want provider construction error")
	}
	if !reader.closed {
		t.Fatal("Upload did not close reader after provider construction failure")
	}
}
