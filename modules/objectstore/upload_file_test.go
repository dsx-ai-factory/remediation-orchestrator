// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package objectstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// fstest.MapFS cannot return a Temporal failure from Open; this injects one
// before an upload begins to exercise serialization at that boundary.
type uploadFileErrorFS struct{ err error }

func (f uploadFileErrorFS) Open(_ string) (fs.File, error) { return nil, f.err }

func TestUploadFilePrefixBoundary(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ prefix, bucket, key string }{
		{"diagnostics/run", "bucket", "diagnostics/run/evidence.txt"},
		{"diagnostics/run/", "bucket", "diagnostics/run/evidence.txt"},
		{"diagnostics/run///", "bucket", "diagnostics/run/evidence.txt"},
		{"s3://other/diagnostics/run/", "other", "diagnostics/run/evidence.txt"},
		{"diagnostics//run/", "bucket", "diagnostics//run/evidence.txt"},
	} {
		t.Run(tc.prefix, func(t *testing.T) {
			provider := new(MockObjectStoreProvider)
			provider.On("Upload", mock.Anything, tc.bucket, tc.key, mock.Anything).
				Run(func(args mock.Arguments) { args.Get(3).(io.ReadCloser).Close() }).Return(nil).Once()
			registry := scriptrt.NewFileSourceRegistry()
			registry.Register("fixture", scriptrt.FileSourceFromFS(fstest.MapFS{"evidence.txt": {Data: []byte("diagnostic output")}}))
			env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
			env.SetWorkerOptions(worker.Options{BackgroundActivityContext: scriptrt.WithFileSourceRegistry(context.Background(), registry)})
			activity := newActivity(provider, "bucket", "objectstore")
			env.RegisterActivity(activity.uploadFile)
			value, err := env.ExecuteActivity(activity.uploadFile, UploadFileArgs{File: scriptrt.NewFile("evidence.txt", "fixture", "evidence.txt"), Prefix: tc.prefix})
			if err != nil {
				t.Fatal(err)
			}
			var result UploadFileResult
			if err := value.Get(&result); err != nil {
				t.Fatal(err)
			}
			if result.FilePath != tc.key {
				t.Errorf("object key %q, want %q", result.FilePath, tc.key)
			}
			provider.AssertExpectations(t)
		})
	}
}

func TestUploadFilePreservesRetryClassification(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, wantType     string
		openErr, uploadErr error
		nonRetryable       bool
	}{
		{name: "permanent open failure", openErr: temporal.NewNonRetryableApplicationError("source unavailable", "SourceUnavailable", nil), wantType: "SourceUnavailable", nonRetryable: true},
		{name: "wrapped permanent stream failure", uploadErr: fmt.Errorf("provider: %w", temporal.NewNonRetryableApplicationError("selected byte limit exceeded", "FileTooLarge", nil)), wantType: "FileTooLarge", nonRetryable: true},
		{name: "retryable application failure", uploadErr: fmt.Errorf("provider: %w", temporal.NewApplicationError("temporarily unavailable", "TemporaryFailure"))},
		{name: "transport failure", uploadErr: errors.New("connection interrupted")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := new(MockObjectStoreProvider)
			var source fs.FS = fstest.MapFS{"evidence.txt": {Data: []byte("diagnostic output")}}
			operation := "uploading file"
			if tc.openErr != nil {
				source = uploadFileErrorFS{err: tc.openErr}
				operation = "reading file"
			} else {
				provider.On("Upload", mock.Anything, "bucket", "diagnostics/evidence.txt", mock.Anything).
					Run(func(args mock.Arguments) { args.Get(3).(io.ReadCloser).Close() }).Return(tc.uploadErr).Once()
			}
			registry := scriptrt.NewFileSourceRegistry()
			registry.Register("fixture", scriptrt.FileSourceFromFS(source))
			env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
			env.SetWorkerOptions(worker.Options{BackgroundActivityContext: scriptrt.WithFileSourceRegistry(context.Background(), registry)})
			activity := newActivity(provider, "bucket", "objectstore")
			env.RegisterActivity(activity.uploadFile)
			_, err := env.ExecuteActivity(activity.uploadFile, UploadFileArgs{File: scriptrt.NewFile("evidence.txt", "fixture", "evidence.txt"), Prefix: "diagnostics"})
			var appErr *temporal.ApplicationError
			if !errors.As(err, &appErr) {
				t.Fatalf("expected serialized application failure: %v", err)
			}
			if appErr.NonRetryable() != tc.nonRetryable {
				t.Errorf("non-retryable=%t, want %t", appErr.NonRetryable(), tc.nonRetryable)
			}
			if tc.wantType != "" && appErr.Type() != tc.wantType {
				t.Errorf("error type %q, want %q", appErr.Type(), tc.wantType)
			}
			if !strings.Contains(appErr.Error(), operation) {
				t.Errorf("missing operation context: %v", appErr)
			}
			provider.AssertExpectations(t)
		})
	}
}
