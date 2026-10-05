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
	"net/http"
	"sync"
	"time"

	credentials "cloud.google.com/go/iam/credentials/apiv1"
	"cloud.google.com/go/iam/credentials/apiv1/credentialspb"
	"cloud.google.com/go/storage"

	"google.golang.org/api/iterator"
)

type GCSClient interface {
	Bucket(name string) GCSBucketHandle
}

type GCSBucketHandle interface {
	Object(name string) GCSObjectHandle
	Objects(ctx context.Context, q *storage.Query) GCSObjectIterator
	SignedURL(name string, opts *storage.SignedURLOptions) (string, error)
	GenerateSignedPostPolicyV4(object string, opts *storage.PostPolicyV4Options) (*storage.PostPolicyV4, error)
}

type GCSObjectHandle interface {
	Attrs(ctx context.Context) (*storage.ObjectAttrs, error)
	NewRangeReader(ctx context.Context, offset, length int64) (io.ReadCloser, error)
	NewWriter(ctx context.Context) io.WriteCloser
}

type GCSObjectIterator interface {
	Next() (*storage.ObjectAttrs, error)
}

type gcsClientWrapper struct {
	client *storage.Client
}

func (w *gcsClientWrapper) Bucket(name string) GCSBucketHandle {
	return &gcsBucketWrapper{bucket: w.client.Bucket(name)}
}

type gcsBucketWrapper struct {
	bucket *storage.BucketHandle
}

func (w *gcsBucketWrapper) Object(name string) GCSObjectHandle {
	return &gcsObjectWrapper{obj: w.bucket.Object(name)}
}

func (w *gcsBucketWrapper) Objects(ctx context.Context, q *storage.Query) GCSObjectIterator {
	return w.bucket.Objects(ctx, q)
}

func (w *gcsBucketWrapper) SignedURL(name string, opts *storage.SignedURLOptions) (string, error) {
	return w.bucket.SignedURL(name, opts)
}

func (w *gcsBucketWrapper) GenerateSignedPostPolicyV4(object string, opts *storage.PostPolicyV4Options) (*storage.PostPolicyV4, error) {
	return w.bucket.GenerateSignedPostPolicyV4(object, opts)
}

type gcsObjectWrapper struct {
	obj *storage.ObjectHandle
}

func (w *gcsObjectWrapper) Attrs(ctx context.Context) (*storage.ObjectAttrs, error) {
	return w.obj.Attrs(ctx)
}

func (w *gcsObjectWrapper) NewRangeReader(ctx context.Context, offset, length int64) (io.ReadCloser, error) {
	return w.obj.NewRangeReader(ctx, offset, length)
}

func (w *gcsObjectWrapper) NewWriter(ctx context.Context) io.WriteCloser {
	return w.obj.NewWriter(ctx)
}

type gcsObjectStoreProvider struct {
	client                    GCSClient
	signerServiceAccountEmail string
	signBytes                 func(context.Context, []byte) ([]byte, error)
}

func newGCSObjectStoreProvider(client GCSClient) ObjectStoreProvider {
	return &gcsObjectStoreProvider{client: client}
}

func newGCSObjectStoreProviderFromConfig(ctx context.Context, mc *ModuleConfig) (ObjectStoreProvider, error) {
	client, err := storage.NewClient(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to create GCS client: %w", err)
	}

	provider := &gcsObjectStoreProvider{client: &gcsClientWrapper{client: client}}
	if mc.SignerServiceAccountEmail != "" {
		signer := newLazyGCSIAMSigner(mc.SignerServiceAccountEmail)
		provider.signerServiceAccountEmail = mc.SignerServiceAccountEmail
		provider.signBytes = signer.SignBytes
	}

	return provider, nil
}

type gcsSignBlobFunc func(context.Context, *credentialspb.SignBlobRequest) (*credentialspb.SignBlobResponse, error)

type lazyGCSIAMSigner struct {
	serviceAccountEmail string
	name                string
	newSignBlobFunc     func(context.Context) (gcsSignBlobFunc, error)

	mu           sync.Mutex
	signBlobFunc gcsSignBlobFunc
}

func newLazyGCSIAMSigner(serviceAccountEmail string) *lazyGCSIAMSigner {
	return &lazyGCSIAMSigner{
		serviceAccountEmail: serviceAccountEmail,
		name:                fmt.Sprintf("projects/-/serviceAccounts/%s", serviceAccountEmail),
		newSignBlobFunc:     newGCSIAMSignBlobFunc,
	}
}

func newGCSIAMSignBlobFunc(ctx context.Context) (gcsSignBlobFunc, error) {
	client, err := credentials.NewIamCredentialsClient(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to create IAM Credentials client: %w", err)
	}

	return func(ctx context.Context, req *credentialspb.SignBlobRequest) (*credentialspb.SignBlobResponse, error) {
		return client.SignBlob(ctx, req)
	}, nil
}

func (s *lazyGCSIAMSigner) SignBytes(ctx context.Context, payload []byte) ([]byte, error) {
	signBlob, err := s.signBlob(ctx)
	if err != nil {
		return nil, err
	}

	resp, err := signBlob(ctx, &credentialspb.SignBlobRequest{
		Name:    s.name,
		Payload: payload,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to sign bytes with %s: %w", s.serviceAccountEmail, err)
	}
	return resp.GetSignedBlob(), nil
}

func (s *lazyGCSIAMSigner) signBlob(ctx context.Context) (gcsSignBlobFunc, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.signBlobFunc != nil {
		return s.signBlobFunc, nil
	}

	signBlobFunc, err := s.newSignBlobFunc(ctx)
	if err != nil {
		return nil, err
	}
	s.signBlobFunc = signBlobFunc
	return signBlobFunc, nil
}

func (p *gcsObjectStoreProvider) signBytesFunc(ctx context.Context) (func([]byte) ([]byte, error), error) {
	if p.signerServiceAccountEmail == "" {
		return nil, nil
	}
	if p.signBytes == nil {
		return nil, errors.New("GCS signer service account is configured without a signing function")
	}
	return func(payload []byte) ([]byte, error) {
		return p.signBytes(ctx, payload)
	}, nil
}

func (p *gcsObjectStoreProvider) ObjectExists(ctx context.Context, bucketName, objectKey string) (bool, int64, error) {
	if bucketName == "" {
		return false, 0, errors.New("bucket name is required")
	}
	if objectKey == "" {
		return false, 0, errors.New("object key is required")
	}

	attrs, err := p.client.Bucket(bucketName).Object(objectKey).Attrs(ctx)
	if err != nil {
		if errors.Is(err, storage.ErrObjectNotExist) {
			return false, 0, nil
		}
		return false, 0, fmt.Errorf("error checking object existence: %w", err)
	}

	return true, attrs.Size, nil
}

// GetObjectReader opens a reader over an object. If data is non-empty, only
// len(data) bytes are fetched, starting at offset (default 0). data itself is
// never written to; it carries the desired length for range-reading.
func (p *gcsObjectStoreProvider) GetObjectReader(ctx context.Context, bucketName, objectKey string, data []byte, offset *uint) (io.ReadCloser, error) {
	if bucketName == "" {
		return nil, errors.New("bucket name is required")
	}
	if objectKey == "" {
		return nil, errors.New("object key is required")
	}

	var start int64
	if offset != nil {
		start = int64(*offset)
	}
	length := int64(-1)
	if len(data) > 0 {
		length = int64(len(data))
	}

	reader, err := p.client.Bucket(bucketName).Object(objectKey).NewRangeReader(ctx, start, length)
	if err != nil {
		return nil, fmt.Errorf("error fetching object: %w", err)
	}

	return reader, nil
}

func (p *gcsObjectStoreProvider) GetObject(ctx context.Context, bucketName, objectKey string, data []byte, offset *uint) (int, error) {
	if len(data) == 0 {
		return 0, fmt.Errorf("buffer cannot be nil or empty")
	}

	reader, err := p.GetObjectReader(ctx, bucketName, objectKey, data, offset)
	if err != nil {
		return 0, err
	}
	defer reader.Close()

	totalRead := 0
	for totalRead < len(data) {
		select {
		case <-ctx.Done():
			return totalRead, ctx.Err()
		default:
		}

		n, err := reader.Read(data[totalRead:])
		totalRead += n
		if errors.Is(err, io.EOF) {
			return totalRead, nil
		}
		if err != nil {
			return totalRead, fmt.Errorf("error reading object: %w", err)
		}
		if n == 0 {
			return totalRead, fmt.Errorf("unexpected end of data without EOF")
		}
	}

	return totalRead, nil
}

func (p *gcsObjectStoreProvider) List(ctx context.Context, bucketName, prefix string) ([]string, error) {
	query := &storage.Query{Prefix: prefix}
	it := p.client.Bucket(bucketName).Objects(ctx, query)

	var keys []string
	for {
		attrs, err := it.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("failed to list objects: %w", err)
		}
		keys = append(keys, attrs.Name)
	}

	return keys, nil
}

func (p *gcsObjectStoreProvider) Upload(ctx context.Context, bucketName, objectKey string, reader io.ReadCloser) error {
	if bucketName == "" {
		return errors.New("bucket name is required")
	}
	if objectKey == "" {
		return errors.New("object key is required")
	}

	defer reader.Close()

	writer := p.client.Bucket(bucketName).Object(objectKey).NewWriter(ctx)
	if _, err := io.Copy(writer, reader); err != nil {
		writer.Close()
		return fmt.Errorf("failed to upload object: %w", err)
	}

	if err := writer.Close(); err != nil {
		return fmt.Errorf("failed to finalize upload: %w", err)
	}

	return nil
}

func (p *gcsObjectStoreProvider) CreateReadOnlyPresignedURL(ctx context.Context, bucketName, objectKey string, duration time.Duration, l *slog.Logger) (*PresignedRequest, error) {
	l.Info("creating GCS read-only signed URL", "bucket", bucketName, "key", objectKey)

	opts := &storage.SignedURLOptions{
		Method:  http.MethodGet,
		Expires: time.Now().Add(duration),
	}
	if p.signerServiceAccountEmail != "" {
		signBytes, err := p.signBytesFunc(ctx)
		if err != nil {
			return nil, err
		}
		opts.GoogleAccessID = p.signerServiceAccountEmail
		opts.SignBytes = signBytes
		opts.Scheme = storage.SigningSchemeV4
	}

	url, err := p.client.Bucket(bucketName).SignedURL(objectKey, opts)
	if err != nil {
		return nil, fmt.Errorf("failed to create signed URL: %w", err)
	}

	return &PresignedRequest{
		URL:          url,
		Method:       http.MethodGet,
		SignedHeader: map[string][]string{},
	}, nil
}

func (p *gcsObjectStoreProvider) CreateWritePresignedPost(ctx context.Context, bucketName, objectKey string, duration time.Duration, l *slog.Logger) (*PresignedPost, error) {
	l.Info("creating GCS write presigned post")

	opts := &storage.PostPolicyV4Options{
		Expires: time.Now().Add(duration),
		Conditions: []storage.PostPolicyV4Condition{
			storage.ConditionStartsWith("$key", objectKey),
		},
	}
	if p.signerServiceAccountEmail != "" {
		signBytes, err := p.signBytesFunc(ctx)
		if err != nil {
			return nil, err
		}
		opts.GoogleAccessID = p.signerServiceAccountEmail
		opts.SignRawBytes = signBytes
	}

	// A nonempty object adds an exact-match key condition in the GCS policy.
	// Leave it empty so the explicit starts-with condition can authorize each
	// file below the requested prefix.
	post, err := p.client.Bucket(bucketName).GenerateSignedPostPolicyV4("", opts)
	if err != nil {
		return nil, fmt.Errorf("failed to create signed post policy: %w", err)
	}
	post.Fields["key"] = objectKey

	return &PresignedPost{
		URL:    post.URL,
		Fields: post.Fields,
	}, nil
}
