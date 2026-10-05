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
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

const (
	testTenantAUUID = "11111111-1111-4111-8111-111111111111"
	testTenantBUUID = "22222222-2222-4222-8222-222222222222"
)

func TestTenantScopedObjectStoreProviderScopesOperations(t *testing.T) {
	t.Parallel()

	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), testTenantAUUID)
	logicalKey := "reports/result.json"
	physicalKey := testTenantAUUID + "/" + logicalKey
	bucketName := "bucket"
	data := make([]byte, 4)
	offset := uint(2)
	uploadReader := io.NopCloser(strings.NewReader("upload"))
	readReader := io.NopCloser(strings.NewReader("download"))
	duration := time.Minute
	logger := slogt.New(t)
	presignedRequest := &PresignedRequest{URL: "https://example.invalid/read"}
	presignedPost := &PresignedPost{
		URL:    "https://example.invalid/write",
		Fields: map[string]string{"key": physicalKey},
	}

	provider := NewMockObjectStoreProvider(t)
	provider.On("ObjectExists", ctx, bucketName, physicalKey).Return(true, int64(42), nil).Once()
	provider.On("GetObject", ctx, bucketName, physicalKey, data, &offset).Return(4, nil).Once()
	provider.On("GetObjectReader", ctx, bucketName, physicalKey, data, &offset).Return(readReader, nil).Once()
	provider.On("Upload", ctx, bucketName, physicalKey, mock.Anything).Return(nil).Once()
	provider.On("CreateReadOnlyPresignedURL", ctx, bucketName, physicalKey, duration, logger).Return(presignedRequest, nil).Once()
	provider.On("CreateWritePresignedPost", ctx, bucketName, physicalKey, duration, logger).Return(presignedPost, nil).Once()

	scopedProvider := newTenantScopedObjectStoreProvider(provider)

	exists, size, err := scopedProvider.ObjectExists(ctx, bucketName, logicalKey)
	if err != nil || !exists || size != 42 {
		t.Fatalf("ObjectExists() = (%v, %d, %v), want (true, 42, nil)", exists, size, err)
	}

	n, err := scopedProvider.GetObject(ctx, bucketName, logicalKey, data, &offset)
	if err != nil || n != 4 {
		t.Fatalf("GetObject() = (%d, %v), want (4, nil)", n, err)
	}

	reader, err := scopedProvider.GetObjectReader(ctx, bucketName, logicalKey, data, &offset)
	if err != nil {
		t.Fatalf("GetObjectReader: %v", err)
	}
	contents, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("reading GetObjectReader result: %v", err)
	}
	closeErr := reader.Close()
	if closeErr != nil {
		t.Fatalf("closing GetObjectReader result: %v", closeErr)
	}
	if string(contents) != "download" {
		t.Fatalf("GetObjectReader contents = %q, want %q", contents, "download")
	}

	uploadErr := scopedProvider.Upload(ctx, bucketName, logicalKey, uploadReader)
	if uploadErr != nil {
		t.Fatalf("Upload: %v", uploadErr)
	}
	closeErr = uploadReader.Close()
	if closeErr != nil {
		t.Fatalf("closing upload reader: %v", closeErr)
	}

	request, err := scopedProvider.CreateReadOnlyPresignedURL(ctx, bucketName, logicalKey, duration, logger)
	if err != nil {
		t.Fatalf("CreateReadOnlyPresignedURL: %v", err)
	}
	if request != presignedRequest {
		t.Fatal("CreateReadOnlyPresignedURL changed the provider result")
	}

	post, err := scopedProvider.CreateWritePresignedPost(ctx, bucketName, logicalKey, duration, logger)
	if err != nil {
		t.Fatalf("CreateWritePresignedPost: %v", err)
	}
	if post != presignedPost {
		t.Fatal("CreateWritePresignedPost changed the provider result")
	}
}

func TestTenantScopedObjectStoreProviderMapsKeys(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		tenantUUID string
		bucketName string
		objectKey  string
		wantKey    string
	}{
		{
			name:       "missing tenant context",
			bucketName: "bucket",
			objectKey:  "reports/result.json",
			wantKey:    "reports/result.json",
		},
		{
			name:       "default tenant",
			tenantUUID: tenant.DefaultTenantUUID.String(),
			bucketName: "bucket",
			objectKey:  "reports/result.json",
			wantKey:    "reports/result.json",
		},
		{
			name:       "tenant A",
			tenantUUID: testTenantAUUID,
			bucketName: "bucket",
			objectKey:  "reports/result.json",
			wantKey:    testTenantAUUID + "/reports/result.json",
		},
		{
			name:       "tenant B",
			tenantUUID: testTenantBUUID,
			bucketName: "bucket",
			objectKey:  "reports/result.json",
			wantKey:    testTenantBUUID + "/reports/result.json",
		},
		{
			name:       "explicit bucket",
			tenantUUID: testTenantAUUID,
			bucketName: "other-bucket",
			objectKey:  "reports/result.json",
			wantKey:    testTenantAUUID + "/reports/result.json",
		},
		{
			name:       "empty key",
			tenantUUID: testTenantAUUID,
			bucketName: "bucket",
			wantKey:    testTenantAUUID + "/",
		},
		{
			name:       "current tenant prefix is idempotent",
			tenantUUID: testTenantAUUID,
			bucketName: "bucket",
			objectKey:  testTenantAUUID + "/reports/result.json",
			wantKey:    testTenantAUUID + "/reports/result.json",
		},
		{
			name:       "other tenant prefix is nested",
			tenantUUID: testTenantAUUID,
			bucketName: "bucket",
			objectKey:  testTenantBUUID + "/reports/result.json",
			wantKey:    testTenantAUUID + "/" + testTenantBUUID + "/reports/result.json",
		},
		{
			name:       "relative segments remain literal",
			tenantUUID: testTenantAUUID,
			bucketName: "bucket",
			objectKey:  "../reports/result.json",
			wantKey:    testTenantAUUID + "/../reports/result.json",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			if tt.tenantUUID != "" {
				ctx = tenantcontext.WithTenantUUIDInContext(ctx, tt.tenantUUID)
			}

			provider := NewMockObjectStoreProvider(t)
			provider.On("ObjectExists", ctx, tt.bucketName, tt.wantKey).Return(true, int64(1), nil).Once()

			scopedProvider := newTenantScopedObjectStoreProvider(provider)
			exists, size, err := scopedProvider.ObjectExists(ctx, tt.bucketName, tt.objectKey)
			if err != nil || !exists || size != 1 {
				t.Fatalf("ObjectExists() = (%v, %d, %v), want (true, 1, nil)", exists, size, err)
			}
		})
	}
}

func TestTenantScopedObjectStoreProviderList(t *testing.T) {
	t.Parallel()

	providerErr := errors.New("provider error")
	tests := []struct {
		name            string
		tenantUUID      string
		bucketName      string
		prefix          string
		wantProviderKey string
		providerObjects []string
		providerErr     error
		wantObjects     []string
		wantErr         error
		wantErrIs       error
		wantErrContains string
	}{
		{
			name:            "missing tenant context",
			bucketName:      "bucket",
			prefix:          "reports/",
			wantProviderKey: "reports/",
			providerObjects: []string{"reports/one.json"},
			wantObjects:     []string{"reports/one.json"},
		},
		{
			name:            "default tenant",
			tenantUUID:      tenant.DefaultTenantUUID.String(),
			bucketName:      "bucket",
			prefix:          "reports/",
			wantProviderKey: "reports/",
			providerObjects: []string{"reports/one.json"},
			wantObjects:     []string{"reports/one.json"},
		},
		{
			name:            "non-default tenant",
			tenantUUID:      testTenantAUUID,
			bucketName:      "bucket",
			prefix:          "reports/",
			wantProviderKey: testTenantAUUID + "/reports/",
			providerObjects: []string{
				testTenantAUUID + "/reports/one.json",
				testTenantAUUID + "/reports/two.json",
			},
			wantObjects: []string{"reports/one.json", "reports/two.json"},
		},
		{
			name:            "non-default tenant root",
			tenantUUID:      testTenantAUUID,
			bucketName:      "bucket",
			wantProviderKey: testTenantAUUID + "/",
			providerObjects: []string{testTenantAUUID + "/one.json"},
			wantObjects:     []string{"one.json"},
		},
		{
			name:            "explicit bucket",
			tenantUUID:      testTenantAUUID,
			bucketName:      "other-bucket",
			prefix:          "reports/",
			wantProviderKey: testTenantAUUID + "/reports/",
			providerObjects: []string{testTenantAUUID + "/reports/one.json"},
			wantObjects:     []string{"reports/one.json"},
		},
		{
			name:            "current tenant prefix is idempotent",
			tenantUUID:      testTenantAUUID,
			bucketName:      "bucket",
			prefix:          testTenantAUUID + "/reports/",
			wantProviderKey: testTenantAUUID + "/reports/",
			providerObjects: []string{testTenantAUUID + "/reports/one.json"},
			wantObjects:     []string{"reports/one.json"},
		},
		{
			name:            "provider error",
			tenantUUID:      testTenantAUUID,
			bucketName:      "bucket",
			prefix:          "reports/",
			wantProviderKey: testTenantAUUID + "/reports/",
			providerObjects: []string{testTenantAUUID + "/partial"},
			providerErr:     providerErr,
			wantObjects:     []string{"partial"},
			wantErr:         providerErr,
		},
		{
			name:            "nil provider result",
			tenantUUID:      testTenantAUUID,
			bucketName:      "bucket",
			prefix:          "reports/",
			wantProviderKey: testTenantAUUID + "/reports/",
		},
		{
			name:            "out-of-scope provider result",
			tenantUUID:      testTenantAUUID,
			bucketName:      "bucket",
			prefix:          "reports/",
			wantProviderKey: testTenantAUUID + "/reports/",
			providerObjects: []string{testTenantBUUID + "/reports/one.json"},
			wantErrContains: "outside tenant prefix",
		},
		{
			name:            "out-of-scope provider result preserves provider error",
			tenantUUID:      testTenantAUUID,
			bucketName:      "bucket",
			prefix:          "reports/",
			wantProviderKey: testTenantAUUID + "/reports/",
			providerObjects: []string{testTenantBUUID + "/reports/one.json"},
			providerErr:     providerErr,
			wantErrIs:       providerErr,
			wantErrContains: "outside tenant prefix",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			if tt.tenantUUID != "" {
				ctx = tenantcontext.WithTenantUUIDInContext(ctx, tt.tenantUUID)
			}

			provider := NewMockObjectStoreProvider(t)
			provider.On("List", ctx, tt.bucketName, tt.wantProviderKey).Return(tt.providerObjects, tt.providerErr).Once()

			scopedProvider := newTenantScopedObjectStoreProvider(provider)
			objects, err := scopedProvider.List(ctx, tt.bucketName, tt.prefix)
			if tt.wantErr != nil {
				if err != tt.wantErr {
					t.Fatalf("List error = %v, want %v", err, tt.wantErr)
				}
			} else if tt.wantErrContains != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErrContains) {
					t.Fatalf("List error = %v, want error containing %q", err, tt.wantErrContains)
				}
			} else if err != nil {
				t.Fatalf("List: %v", err)
			}
			if tt.wantErrIs != nil && !errors.Is(err, tt.wantErrIs) {
				t.Fatalf("List error = %v, want errors.Is(_, %v)", err, tt.wantErrIs)
			}

			if !reflect.DeepEqual(objects, tt.wantObjects) {
				t.Fatalf("List objects = %v, want %v", objects, tt.wantObjects)
			}
		})
	}
}

func TestTenantScopedObjectStoreProviderKeepsFileIdentityLogical(t *testing.T) {
	t.Parallel()

	const (
		bucketName = "other-bucket"
		logicalKey = "reports/result.json"
	)
	physicalKey := testTenantAUUID + "/" + logicalKey
	provider := NewMockObjectStoreProvider(t)
	provider.On("ObjectExists", mock.Anything, bucketName, physicalKey).Return(true, int64(8), nil).Once()
	provider.On("GetObjectReader", mock.Anything, bucketName, physicalKey, ([]byte)(nil), (*uint)(nil)).Return(
		io.NopCloser(strings.NewReader("contents")), nil,
	).Once()

	scopedProvider := newTenantScopedObjectStoreProvider(provider)
	activityImpl := newActivity(scopedProvider, "default-bucket", "ObjectStoreFileSource")

	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.SetContextPropagators([]workflow.ContextPropagator{tenantcontext.NewPropagator()})
	env.RegisterActivity(activityImpl.getFile)

	var result *getFileResult
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = tenantcontext.WithTenantUUID(ctx, testTenantAUUID)
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
		return workflow.ExecuteActivity(ctx, activityImpl.getFile, getFileArgs{
			FilePath: "s3://" + bucketName + "/" + logicalKey,
		}).Get(ctx, &result)
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("get_file workflow: %v", err)
	}
	if result.File.Name != logicalKey {
		t.Fatalf("file name = %q, want %q", result.File.Name, logicalKey)
	}
	wantInternalID := "s3://" + bucketName + "/" + logicalKey
	if result.File.FileSourceInternalID != wantInternalID {
		t.Fatalf("file source internal ID = %q, want %q", result.File.FileSourceInternalID, wantInternalID)
	}

	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), testTenantAUUID)
	fileSource := newFileSource(scopedProvider)
	reader, err := fileSource.OpenFile(ctx, result.File.Name, result.File.FileSourceInternalID)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	contents, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("reading reopened file: %v", err)
	}
	closeErr := reader.Close()
	if closeErr != nil {
		t.Fatalf("closing reopened file: %v", closeErr)
	}
	if string(contents) != "contents" {
		t.Fatalf("reopened file contents = %q, want %q", contents, "contents")
	}
}
