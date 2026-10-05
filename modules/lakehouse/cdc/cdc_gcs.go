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

// cdc_gcs.go — the native Google Cloud Storage backend of the CDC state store
// (cdc_store.go): gcsStore for the root coordination blobs + run namespaces,
// gcsLog for the per-run change-log. The GKE site-decoupled clusters have no
// rook RGW, and GCS only speaks the S3 protocol via HMAC keys — this backend
// instead authenticates like the objectstore module's GCS provider does:
// Application Default Credentials (GKE Workload Identity in-cluster), so no
// static secret exists anywhere.
//
// Consistency notes (the properties cdc_s3.go documents hold on GCS too):
//   - Object writes are atomic and strongly consistent (read-after-write for
//     both objects and listings): a reader sees the whole object or nothing.
//   - Listings are lexicographic by object name, which preserves the
//     change-log's "lexical order is delivery order" contract.
//   - Deleting a missing object reports ErrObjectNotExist — mapped to nil so
//     Delete stays idempotent like the S3 backend.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"cloud.google.com/go/storage"
	"google.golang.org/api/iterator"
)

// --- gcsStore: root state + run namespaces ----------------------------------

type gcsStore struct {
	client *storage.Client
	bucket string
	prefix string // "" or a trimmed key prefix (no leading/trailing slash)
}

// close releases the GCS client's gRPC connections and goroutines — REQUIRED
// per activity dispatch (see cdcStore.close).
func (s *gcsStore) close() error { return s.client.Close() }

func newGCSStore(ctx context.Context, mc *ModuleConfig) (*gcsStore, error) {
	if mc.CDCChangeLogGCSBucket == "" {
		return nil, fmt.Errorf("cdc_changelog_backend=gcs requires cdc_changelog_gcs_bucket")
	}
	// ADC: in-cluster this is GKE Workload Identity (the same identity the
	// objectstore module uses for the wfrun/hobbits buckets).
	client, err := storage.NewClient(ctx)
	if err != nil {
		return nil, fmt.Errorf("gcs client: %w", err)
	}
	return &gcsStore{
		client: client,
		bucket: mc.CDCChangeLogGCSBucket,
		prefix: strings.Trim(mc.CDCChangeLogS3Prefix, "/"),
	}, nil
}

func (s *gcsStore) where() string {
	return "gs://" + s.bucket + "/" + s.prefix
}

// key joins the store prefix with a relative key.
func (s *gcsStore) key(rel string) string {
	if s.prefix == "" {
		return rel
	}
	return s.prefix + "/" + rel
}

func (s *gcsStore) readState(ctx context.Context, name string) ([]byte, error) {
	return gcsReadKey(ctx, s.client, s.bucket, s.key(name), true)
}

func (s *gcsStore) writeState(ctx context.Context, name string, data []byte) error {
	return gcsPutKey(ctx, s.client, s.bucket, s.key(name), data)
}

func (s *gcsStore) deleteState(ctx context.Context, name string) error {
	return gcsDeleteKey(ctx, s.client, s.bucket, s.key(name))
}

// listRuns lists the immediate "directories" under the prefix: with a "/"
// delimiter, run namespaces come back as synthetic prefixes while root blobs
// (manifest, prior-state) are plain objects and are skipped.
func (s *gcsStore) listRuns(ctx context.Context) ([]string, error) {
	root := ""
	if s.prefix != "" {
		root = s.prefix + "/"
	}
	it := s.client.Bucket(s.bucket).Objects(ctx, &storage.Query{
		Prefix:    root,
		Delimiter: "/",
	})
	var runs []string
	for {
		attrs, err := it.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("list runs under %s: %w", s.where(), err)
		}
		if attrs.Prefix == "" {
			continue // a root blob, not a run namespace
		}
		run := strings.TrimSuffix(strings.TrimPrefix(attrs.Prefix, root), "/")
		// Only OUR run namespaces (review 0fb6194a): on a shared bucket with
		// an empty prefix, an unfiltered listing would hand foreign top-level
		// prefixes to gcSupersededRuns for recursive deletion.
		if isCDCRunID(run) {
			runs = append(runs, run)
		}
	}
	return runs, nil
}

// deleteRun removes every object under the run's namespace. GCS has no batch
// delete; the per-object loop is fine at change-log scale (the applier prunes
// continuously, so a run namespace holds the unconsumed backlog, not history).
func (s *gcsStore) deleteRun(ctx context.Context, runID string) error {
	if runID == "" || strings.Contains(runID, "/") {
		return fmt.Errorf("invalid runID %q", runID)
	}
	runPrefix := s.key(runID) + "/"
	it := s.client.Bucket(s.bucket).Objects(ctx, &storage.Query{Prefix: runPrefix})
	for {
		attrs, err := it.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			return fmt.Errorf("list run %s for delete: %w", runID, err)
		}
		if err := gcsDeleteKey(ctx, s.client, s.bucket, attrs.Name); err != nil {
			return fmt.Errorf("delete run %s object %s: %w", runID, attrs.Name, err)
		}
	}
	return nil
}

func (s *gcsStore) changeLogFor(runID string) (changeLog, error) {
	if runID == "" || strings.Contains(runID, "/") {
		return nil, fmt.Errorf("invalid runID %q", runID)
	}
	return &gcsLog{client: s.client, bucket: s.bucket, prefix: s.key(runID)}, nil
}

var _ cdcStore = (*gcsStore)(nil)

// --- gcsLog: the per-run changeLog -------------------------------------------

// gcsLog implements changeLog on a bucket + per-run key prefix. Like s3Log,
// List(prefix) is a STRING prefix match (a zero-padded sequence prefix must
// match mid-name), and SizeBytes is a live LIST — see cdc_s3.go for why a
// local counter would be wrong with the stager and applier on different pods.
type gcsLog struct {
	client *storage.Client
	bucket string
	prefix string // <storePrefix>/<runID>, never empty, no trailing slash
}

func (l *gcsLog) full(key string) string { return l.prefix + "/" + key }

func (l *gcsLog) Put(ctx context.Context, key string, data []byte) error {
	return gcsPutKey(ctx, l.client, l.bucket, l.full(key), data)
}

func (l *gcsLog) List(ctx context.Context, prefix string) ([]string, error) {
	return l.ListFrom(ctx, prefix, "")
}

// ListFrom lists from StartOffset (inclusive on GCS) and drops the bound
// itself, giving the interface's exclusive semantics.
func (l *gcsLog) ListFrom(ctx context.Context, prefix, startAfter string) ([]string, error) {
	strip := l.prefix + "/"
	it := l.client.Bucket(l.bucket).Objects(ctx, l.listQuery(prefix, startAfter))
	var keys []string
	for {
		attrs, err := it.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("list change-log prefix %q: %w", prefix, err)
		}
		key := strings.TrimPrefix(attrs.Name, strip)
		if startAfter != "" && key == startAfter {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys) // GCS lists lexicographically already; keep the guarantee explicit
	return keys, nil
}

// listQuery builds the listing for a relative prefix and optional exclusive
// lower bound, both resolved to full object names under the run prefix.
func (l *gcsLog) listQuery(prefix, startAfter string) *storage.Query {
	q := &storage.Query{Prefix: l.full(prefix)}
	if startAfter != "" {
		q.StartOffset = l.full(startAfter)
	}
	return q
}

func (l *gcsLog) Read(ctx context.Context, key string) ([]byte, error) {
	data, err := gcsReadKey(ctx, l.client, l.bucket, l.full(key), false)
	if err != nil {
		if errors.Is(err, storage.ErrObjectNotExist) {
			return nil, fmt.Errorf("read change-log key %q: %w", key, errChangeLogKeyNotFound)
		}
		return nil, fmt.Errorf("read change-log key %q: %w", key, err)
	}
	return data, nil
}

func (l *gcsLog) Delete(ctx context.Context, key string) error {
	return gcsDeleteKey(ctx, l.client, l.bucket, l.full(key))
}

// SizeBytes sums the run's object sizes with a live LIST (no in-process
// counter — multi-pod correctness, see cdc_s3.go).
func (l *gcsLog) SizeBytes(ctx context.Context) (int64, error) {
	it := l.client.Bucket(l.bucket).Objects(ctx, &storage.Query{Prefix: l.prefix + "/"})
	var total int64
	for {
		attrs, err := it.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("size change-log: %w", err)
		}
		total += attrs.Size
	}
	return total, nil
}

var _ changeLog = (*gcsLog)(nil)

// --- shared low-level ops -----------------------------------------------------

// gcsReadKey gets an object's bytes. missingOK maps ErrObjectNotExist to (nil, nil).
func gcsReadKey(ctx context.Context, client *storage.Client, bucket, key string, missingOK bool) ([]byte, error) {
	r, err := client.Bucket(bucket).Object(key).NewReader(ctx)
	if err != nil {
		if missingOK && errors.Is(err, storage.ErrObjectNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read gs://%s/%s: %w", bucket, key, err)
	}
	defer r.Close()
	return io.ReadAll(r)
}

// gcsPutKey writes an object atomically (visible only once Close succeeds).
func gcsPutKey(ctx context.Context, client *storage.Client, bucket, key string, data []byte) error {
	w := client.Bucket(bucket).Object(key).NewWriter(ctx)
	// Single-request upload for change-log-sized blobs; the write is atomic
	// regardless (the object materializes only on successful Close).
	w.ChunkSize = 0
	if _, err := io.Copy(w, bytes.NewReader(data)); err != nil {
		_ = w.Close()
		return fmt.Errorf("put gs://%s/%s: %w", bucket, key, err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("put gs://%s/%s: %w", bucket, key, err)
	}
	return nil
}

// gcsDeleteKey deletes an object; a missing object is not an error (idempotent).
func gcsDeleteKey(ctx context.Context, client *storage.Client, bucket, key string) error {
	if err := client.Bucket(bucket).Object(key).Delete(ctx); err != nil &&
		!errors.Is(err, storage.ErrObjectNotExist) {
		return fmt.Errorf("delete gs://%s/%s: %w", bucket, key, err)
	}
	return nil
}
