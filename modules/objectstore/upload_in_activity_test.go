// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package objectstore

import (
	"context"
	"errors"
	"io"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func TestUploadFileInActivityUsesExactKeyAndConfiguredBucket(t *testing.T) {
	for _, permanent := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "permanent failure"}[permanent], func(t *testing.T) {
			provider := new(MockObjectStoreProvider)
			var uploadErr error
			if permanent {
				uploadErr = temporal.NewNonRetryableApplicationError("denied", "AccessDenied", nil)
			}
			provider.On("Upload", mock.Anything, "configured-bucket", "results/digest.json", mock.Anything).
				Run(func(args mock.Arguments) {
					reader := args.Get(3).(io.ReadCloser)
					body, err := io.ReadAll(reader)
					if err != nil || string(body) != "result bytes" {
						t.Errorf("upload body = %q, error = %v", body, err)
					}
				}).Return(uploadErr).Once()
			registry := scriptrt.NewFileSourceRegistry()
			registry.Register("source", scriptrt.FileSourceFromFS(fstest.MapFS{"original.json": {Data: []byte("result bytes")}}))
			ctx := scriptrt.WithFileSourceRegistry(t.Context(), registry)
			m := &Module{activity: newActivity(provider, "configured-bucket", "objectstore_results")}
			err := m.UploadFileInActivity(ctx, scriptrt.NewFile("original.json", "source", "original.json"), "results/digest.json")
			if permanent {
				var app *temporal.ApplicationError
				if !errors.As(err, &app) || !app.NonRetryable() {
					t.Fatalf("lost permanent classification: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			// No GetFile, HEAD, or presign permission is needed after an upload.
			provider.AssertExpectations(t)
		})
	}
}

func TestUploadFileInActivityRejectsInvalidInputAndCancellation(t *testing.T) {
	m := &Module{activity: newActivity(new(MockObjectStoreProvider), "configured-bucket", "objectstore_results")}
	file := scriptrt.NewFile("result.json", "missing", "result.json")
	for _, tc := range []struct {
		file *scriptrt.File
		key  string
	}{
		{nil, "results/x"},
		{file, ""},
		{file, "s3://other/results/x"},
		{file, "gs://other/results/x"},
	} {
		err := m.UploadFileInActivity(t.Context(), tc.file, tc.key)
		var app *temporal.ApplicationError
		if !errors.As(err, &app) || !app.NonRetryable() || app.Type() != "InvalidInput" {
			t.Fatalf("upload with key %q returned %v, want nonretryable InvalidInput", tc.key, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := m.UploadFileInActivity(ctx, file, "results/x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled upload = %v", err)
	}
}
