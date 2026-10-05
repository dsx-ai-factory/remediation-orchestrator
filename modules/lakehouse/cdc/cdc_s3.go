// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package cdc

// cdc_s3.go — the S3 backend of the CDC state store (cdc_store.go): s3Store
// for the root coordination blobs + run namespaces, s3Log for the per-run
// change-log. Self-contained on aws-sdk-go-v2 (a transitive dependency of the
// maestro tree already) — deliberately NOT built on the objectstore
// module: its provider is Temporal-activity-shaped and lacks Delete and sized
// listings, both of which the change-log needs in-process on hot paths.
//
// Targets any S3-compatible endpoint. In production this is the on-cluster
// rook RGW (the same object store the wfrun/runbooks buckets live on),
// reached via cdc_changelog_s3_endpoint_url with path-style addressing; the
// local e2e points it at MinIO; empty endpoint = real AWS.
//
// Credentials come from the process env (CDC_CHANGELOG_ACCESS_KEY_ID /
// CDC_CHANGELOG_SECRET_ACCESS_KEY) — in-cluster these are wired from the
// change-log bucket's ObjectBucketClaim secret by the deployment template.
//
// Consistency notes, load-bearing for multi-pod correctness:
//   - PutObject is atomic and read-after-write consistent (AWS since 2020;
//     RGW and MinIO likewise): a reader sees the whole object or nothing —
//     the same atomicity a local fsync+rename would give.
//   - The marker-then-confirm protocol (I2) and the LSN-dedup views absorb
//     everything weaker than that (duplicate applies, replayed objects).
//   - SizeBytes is a live LIST (no in-process counter): with the stager and
//     applier on different pods, a local counter would never see the other
//     pod's writes/prunes and the stager's backlog cap would act on fiction.
//   - DeleteObject on a missing key succeeds — Delete is idempotent for free.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
)

const (
	cdcChangeLogKeyIDEnv  = "CDC_CHANGELOG_ACCESS_KEY_ID"
	cdcChangeLogSecretEnv = "CDC_CHANGELOG_SECRET_ACCESS_KEY"
)

// newS3ClientFromEnv builds an S3 client with static credentials from the
// named env vars and an optional custom endpoint (path-style for RGW/MinIO).
// Used by the change-log store.
func newS3ClientFromEnv(ctx context.Context, endpointURL, keyIDEnv, secretEnv string) (*s3.Client, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			os.Getenv(keyIDEnv), os.Getenv(secretEnv), "")),
	)
	if err != nil {
		return nil, fmt.Errorf("aws config: %w", err)
	}
	return s3.NewFromConfig(cfg, func(o *s3.Options) {
		if endpointURL != "" {
			ep := endpointURL
			o.BaseEndpoint = &ep
			o.UsePathStyle = true
		}
	}), nil
}

// --- s3Store: root state + run namespaces ---------------------------------

type s3Store struct {
	client *s3.Client
	bucket string
	prefix string // "" or a trimmed key prefix (no leading/trailing slash)
}

// close is a no-op: the aws-sdk-go-v2 client holds no goroutines and shares
// the default HTTP transport (see cdcStore.close for why the method exists).
func (s *s3Store) close() error { return nil }

func newS3Store(ctx context.Context, mc *ModuleConfig) (*s3Store, error) {
	if mc.CDCChangeLogS3Bucket == "" {
		return nil, fmt.Errorf("cdc_enabled requires cdc_changelog_s3_bucket")
	}
	client, err := newS3ClientFromEnv(ctx, mc.CDCChangeLogS3EndpointURL,
		cdcChangeLogKeyIDEnv, cdcChangeLogSecretEnv)
	if err != nil {
		return nil, err
	}
	return &s3Store{
		client: client,
		bucket: mc.CDCChangeLogS3Bucket,
		prefix: strings.Trim(mc.CDCChangeLogS3Prefix, "/"),
	}, nil
}

func (s *s3Store) where() string {
	return "s3://" + s.bucket + "/" + s.prefix
}

// key joins the store prefix with a relative key.
func (s *s3Store) key(rel string) string {
	if s.prefix == "" {
		return rel
	}
	return s.prefix + "/" + rel
}

// isNoSuchKey matches both the typed NoSuchKey error and the NotFound code
// (returned by some S3-compatible endpoints).
func isNoSuchKey(err error) bool {
	var nsk *s3types.NoSuchKey
	var nf *s3types.NotFound
	return errors.As(err, &nsk) || errors.As(err, &nf)
}

func (s *s3Store) readState(ctx context.Context, name string) ([]byte, error) {
	return s3ReadKey(ctx, s.client, s.bucket, s.key(name), true)
}

func (s *s3Store) writeState(ctx context.Context, name string, data []byte) error {
	return s3PutKey(ctx, s.client, s.bucket, s.key(name), data)
}

func (s *s3Store) deleteState(ctx context.Context, name string) error {
	return s3DeleteKey(ctx, s.client, s.bucket, s.key(name))
}

// listRuns lists the immediate "directories" under the prefix: with a "/"
// delimiter, run namespaces come back as CommonPrefixes while root blobs
// (manifest, prior-state) are plain Contents and are skipped — so listRuns
// returns run namespaces only.
func (s *s3Store) listRuns(ctx context.Context) ([]string, error) {
	root := ""
	if s.prefix != "" {
		root = s.prefix + "/"
	}
	var runs []string
	p := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{
		Bucket:    &s.bucket,
		Prefix:    &root,
		Delimiter: strPtr("/"),
	})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list runs under %s: %w", s.where(), err)
		}
		for _, cp := range page.CommonPrefixes {
			if cp.Prefix == nil {
				continue
			}
			run := strings.TrimSuffix(strings.TrimPrefix(*cp.Prefix, root), "/")
			// Only OUR run namespaces (review 0fb6194a): on a shared bucket
			// with an empty prefix, an unfiltered listing would hand foreign
			// top-level prefixes to gcSupersededRuns for recursive deletion.
			if isCDCRunID(run) {
				runs = append(runs, run)
			}
		}
	}
	return runs, nil
}

// deleteRun removes every object under the run's namespace in batches.
func (s *s3Store) deleteRun(ctx context.Context, runID string) error {
	if runID == "" || strings.Contains(runID, "/") {
		return fmt.Errorf("invalid runID %q", runID)
	}
	runPrefix := s.key(runID) + "/"
	p := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{
		Bucket: &s.bucket,
		Prefix: &runPrefix,
	})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("list run %s for delete: %w", runID, err)
		}
		if len(page.Contents) == 0 {
			continue
		}
		var objs []s3types.ObjectIdentifier
		for _, o := range page.Contents {
			objs = append(objs, s3types.ObjectIdentifier{Key: o.Key})
		}
		out, derr := s.client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: &s.bucket,
			Delete: &s3types.Delete{Objects: objs, Quiet: boolPtr(true)},
		})
		if derr != nil {
			return fmt.Errorf("delete run %s objects: %w", runID, derr)
		}
		// Quiet mode reports only failures; surfacing them keeps deleteRun's
		// "namespace is gone" contract honest for the GC fence.
		if len(out.Errors) > 0 {
			e := out.Errors[0]
			return fmt.Errorf("delete run %s: %d object(s) failed (first: %s: %s)",
				runID, len(out.Errors), strDeref(e.Key), strDeref(e.Message))
		}
	}
	return nil
}

func (s *s3Store) changeLogFor(runID string) (changeLog, error) {
	if runID == "" || strings.Contains(runID, "/") {
		return nil, fmt.Errorf("invalid runID %q", runID)
	}
	return &s3Log{client: s.client, bucket: s.bucket, prefix: s.key(runID)}, nil
}

var _ cdcStore = (*s3Store)(nil)

// --- s3Log: the per-run changeLog ------------------------------------------

// s3Log implements changeLog on a bucket + per-run key prefix. Same key
// keys are slash-separated and List(prefix) is a STRING
// prefix match (a zero-padded sequence prefix must match mid-name).
type s3Log struct {
	client *s3.Client
	bucket string
	prefix string // <storePrefix>/<runID>, never empty, no trailing slash
}

func (l *s3Log) full(key string) string { return l.prefix + "/" + key }

func (l *s3Log) Put(ctx context.Context, key string, data []byte) error {
	return s3PutKey(ctx, l.client, l.bucket, l.full(key), data)
}

func (l *s3Log) List(ctx context.Context, prefix string) ([]string, error) {
	return l.ListFrom(ctx, prefix, "")
}

// ListFrom lists with StartAfter (exclusive on S3), matching the interface's
// semantics directly.
func (l *s3Log) ListFrom(ctx context.Context, prefix, startAfter string) ([]string, error) {
	strip := l.prefix + "/"
	var keys []string
	p := s3.NewListObjectsV2Paginator(l.client, l.listInput(prefix, startAfter))
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list change-log prefix %q: %w", prefix, err)
		}
		for _, o := range page.Contents {
			if o.Key == nil {
				continue
			}
			keys = append(keys, strings.TrimPrefix(*o.Key, strip))
		}
	}
	sort.Strings(keys) // S3 lists in key order already; keep the guarantee explicit
	return keys, nil
}

// listInput builds the listing for a relative prefix and optional exclusive
// lower bound, both resolved to full object keys under the run prefix.
func (l *s3Log) listInput(prefix, startAfter string) *s3.ListObjectsV2Input {
	in := &s3.ListObjectsV2Input{
		Bucket: &l.bucket,
		Prefix: strPtr(l.full(prefix)),
	}
	if startAfter != "" {
		in.StartAfter = strPtr(l.full(startAfter))
	}
	return in
}

func (l *s3Log) Read(ctx context.Context, key string) ([]byte, error) {
	data, err := s3ReadKey(ctx, l.client, l.bucket, l.full(key), false)
	if err != nil {
		if isNoSuchKey(err) {
			return nil, fmt.Errorf("read change-log key %q: %w", key, errChangeLogKeyNotFound)
		}
		return nil, fmt.Errorf("read change-log key %q: %w", key, err)
	}
	return data, nil
}

func (l *s3Log) Delete(ctx context.Context, key string) error {
	return s3DeleteKey(ctx, l.client, l.bucket, l.full(key))
}

// SizeBytes sums the run's object sizes with a live LIST — see the file
// header for why a counter is wrong here. Healthy backlogs are small (the
// applier prunes applied txns), so this is one page in the steady state.
func (l *s3Log) SizeBytes(ctx context.Context) (int64, error) {
	full := l.prefix + "/"
	var total int64
	p := s3.NewListObjectsV2Paginator(l.client, &s3.ListObjectsV2Input{
		Bucket: &l.bucket,
		Prefix: &full,
	})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return 0, fmt.Errorf("size change-log: %w", err)
		}
		for _, o := range page.Contents {
			if o.Size != nil {
				total += *o.Size
			}
		}
	}
	return total, nil
}

var _ changeLog = (*s3Log)(nil)

// --- shared low-level ops ---------------------------------------------------

// s3ReadKey gets an object's bytes. missingOK maps NoSuchKey to (nil, nil).
func s3ReadKey(ctx context.Context, client *s3.Client, bucket, key string, missingOK bool) ([]byte, error) {
	out, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: &bucket, Key: &key})
	if err != nil {
		if missingOK && isNoSuchKey(err) {
			return nil, nil
		}
		return nil, err
	}
	defer out.Body.Close()
	return io.ReadAll(out.Body)
}

func s3PutKey(ctx context.Context, client *s3.Client, bucket, key string, data []byte) error {
	_, err := client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: &bucket,
		Key:    &key,
		Body:   bytes.NewReader(data),
	})
	if err != nil {
		return fmt.Errorf("put s3://%s/%s: %w", bucket, key, err)
	}
	return nil
}

func s3DeleteKey(ctx context.Context, client *s3.Client, bucket, key string) error {
	if _, err := client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &bucket, Key: &key}); err != nil {
		return fmt.Errorf("delete s3://%s/%s: %w", bucket, key, err)
	}
	return nil
}

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }
func strDeref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
