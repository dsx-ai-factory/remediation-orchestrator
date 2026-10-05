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
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	s3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	smithy "github.com/aws/smithy-go"
	"github.com/neilotoole/slogt"
	"github.com/stretchr/testify/mock"
)

func newTestProvider(t *testing.T) (ObjectStoreProvider, *MockS3Client, *MockPresignClient) {
	t.Helper()
	mc := new(MockS3Client)
	pc := new(MockPresignClient)
	return newS3ObjectStoreProvider(mc, pc), mc, pc
}

func assertNoErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertErrContains(t *testing.T, err error, substr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error containing %q, got nil", substr)
	}
	if !strings.Contains(err.Error(), substr) {
		t.Errorf("expected error containing %q, got %q", substr, err.Error())
	}
}

// --- ObjectExists edge cases ---

func TestObjectExists_ReturnsContentLength(t *testing.T) {
	t.Parallel()
	provider, mockClient, _ := newTestProvider(t)
	mockClient.On("HeadObject", mock.Anything, &s3.HeadObjectInput{
		Bucket: aws.String("bucket"),
		Key:    aws.String("key"),
	}).Return(&s3.HeadObjectOutput{
		ContentLength: aws.Int64(42),
	}, nil)
	exists, size, err := provider.ObjectExists(context.Background(), "bucket", "key")
	assertNoErr(t, err)
	if !exists {
		t.Error("expected object to exist")
	}
	if size != 42 {
		t.Errorf("expected size 42, got %d", size)
	}
}

func TestObjectExists_NilContentLength(t *testing.T) {
	t.Parallel()
	provider, mockClient, _ := newTestProvider(t)
	mockClient.On("HeadObject", mock.Anything, &s3.HeadObjectInput{
		Bucket: aws.String("bucket"),
		Key:    aws.String("key"),
	}).Return(&s3.HeadObjectOutput{
		ContentLength: nil,
	}, nil)
	exists, size, err := provider.ObjectExists(context.Background(), "bucket", "key")
	assertNoErr(t, err)
	if !exists {
		t.Error("expected object to exist")
	}
	if size != 0 {
		t.Errorf("expected size 0 for nil ContentLength, got %d", size)
	}
}

// --- GetObjectReader edge cases ---

func TestGetObjectReader_EmptyBucket(t *testing.T) {
	t.Parallel()
	provider, _, _ := newTestProvider(t)
	_, err := provider.GetObjectReader(context.Background(), "", "key", nil, nil)
	assertErrContains(t, err, "bucket name is required")
}

func TestGetObjectReader_EmptyKey(t *testing.T) {
	t.Parallel()
	provider, _, _ := newTestProvider(t)
	_, err := provider.GetObjectReader(context.Background(), "bucket", "", nil, nil)
	assertErrContains(t, err, "object key is required")
}

func TestGetObjectReader_NoRangeWhenDataNil(t *testing.T) {
	t.Parallel()
	provider, mockClient, _ := newTestProvider(t)
	body := io.NopCloser(strings.NewReader("hello"))
	mockClient.On("GetObject", mock.Anything, &s3.GetObjectInput{
		Bucket: aws.String("bucket"),
		Key:    aws.String("key"),
		Range:  (*string)(nil),
	}).Return(&s3.GetObjectOutput{Body: body}, nil)
	reader, err := provider.GetObjectReader(context.Background(), "bucket", "key", nil, nil)
	assertNoErr(t, err)
	defer reader.Close()
	data, err := io.ReadAll(reader)
	assertNoErr(t, err)
	if string(data) != "hello" {
		t.Errorf("expected 'hello', got %q", string(data))
	}
	mockClient.AssertExpectations(t)
}

func TestGetObjectReader_RangeHeaderWithOffset(t *testing.T) {
	t.Parallel()
	provider, mockClient, _ := newTestProvider(t)
	body := io.NopCloser(strings.NewReader("world"))
	offset := uint(5)
	mockClient.On("GetObject", mock.Anything, &s3.GetObjectInput{
		Bucket: aws.String("bucket"),
		Key:    aws.String("key"),
		Range:  aws.String("bytes=5-14"),
	}).Return(&s3.GetObjectOutput{Body: body}, nil)
	buf := make([]byte, 10)
	reader, err := provider.GetObjectReader(context.Background(), "bucket", "key", buf, &offset)
	assertNoErr(t, err)
	reader.Close()
	mockClient.AssertExpectations(t)
}

func TestGetObjectReader_RangeHeaderWithoutOffset(t *testing.T) {
	t.Parallel()
	provider, mockClient, _ := newTestProvider(t)
	body := io.NopCloser(strings.NewReader("hello"))
	mockClient.On("GetObject", mock.Anything, &s3.GetObjectInput{
		Bucket: aws.String("bucket"),
		Key:    aws.String("key"),
		Range:  aws.String("bytes=0-4"),
	}).Return(&s3.GetObjectOutput{Body: body}, nil)
	buf := make([]byte, 5)
	reader, err := provider.GetObjectReader(context.Background(), "bucket", "key", buf, nil)
	assertNoErr(t, err)
	reader.Close()
	mockClient.AssertExpectations(t)
}

func TestGetObjectReader_InvalidRangeReturnsEOF(t *testing.T) {
	t.Parallel()
	provider, mockClient, _ := newTestProvider(t)
	mockClient.On("GetObject", mock.Anything, mock.Anything).Return(nil, &smithy.GenericAPIError{
		Code:    "InvalidRange",
		Message: "range not satisfiable",
		Fault:   smithy.FaultClient,
	})
	buf := make([]byte, 10)
	_, err := provider.GetObjectReader(context.Background(), "bucket", "key", buf, nil)
	if err != io.EOF {
		t.Errorf("expected io.EOF, got %v", err)
	}
}

func TestGetObjectReader_NonAPIErrorWrapped(t *testing.T) {
	t.Parallel()
	provider, mockClient, _ := newTestProvider(t)
	mockClient.On("GetObject", mock.Anything, mock.Anything).Return(nil, errors.New("network timeout"))
	buf := make([]byte, 10)
	_, err := provider.GetObjectReader(context.Background(), "bucket", "key", buf, nil)
	assertErrContains(t, err, "error fetching object")
	assertErrContains(t, err, "network timeout")
}

// --- GetObject edge cases ---

func TestGetObject_NilBuffer(t *testing.T) {
	t.Parallel()
	provider, _, _ := newTestProvider(t)
	_, err := provider.GetObject(context.Background(), "bucket", "key", nil, nil)
	assertErrContains(t, err, "buffer cannot be nil or empty")
}

func TestGetObject_EmptyBuffer(t *testing.T) {
	t.Parallel()
	provider, _, _ := newTestProvider(t)
	_, err := provider.GetObject(context.Background(), "bucket", "key", []byte{}, nil)
	assertErrContains(t, err, "buffer cannot be nil or empty")
}

func TestGetObject_ReaderShorterThanBuffer(t *testing.T) {
	t.Parallel()
	provider, mockClient, _ := newTestProvider(t)
	mockClient.On("GetObject", mock.Anything, mock.Anything).Return(&s3.GetObjectOutput{
		Body: io.NopCloser(strings.NewReader("hi")),
	}, nil)
	buf := make([]byte, 100)
	n, err := provider.GetObject(context.Background(), "bucket", "key", buf, nil)
	assertNoErr(t, err)
	if n != 2 {
		t.Errorf("expected 2 bytes, got %d", n)
	}
	if string(buf[:n]) != "hi" {
		t.Errorf("expected 'hi', got %q", string(buf[:n]))
	}
}

func TestGetObject_ExactBufferSize(t *testing.T) {
	t.Parallel()
	provider, mockClient, _ := newTestProvider(t)
	mockClient.On("GetObject", mock.Anything, mock.Anything).Return(&s3.GetObjectOutput{
		Body: io.NopCloser(strings.NewReader("12345")),
	}, nil)
	buf := make([]byte, 5)
	n, err := provider.GetObject(context.Background(), "bucket", "key", buf, nil)
	assertNoErr(t, err)
	if n != 5 {
		t.Errorf("expected 5 bytes, got %d", n)
	}
	if string(buf) != "12345" {
		t.Errorf("expected '12345', got %q", string(buf))
	}
}

func TestGetObject_PropagatesInvalidRangeAsEOF(t *testing.T) {
	t.Parallel()
	provider, mockClient, _ := newTestProvider(t)
	mockClient.On("GetObject", mock.Anything, mock.Anything).Return(nil, &smithy.GenericAPIError{
		Code: "InvalidRange",
	})
	buf := make([]byte, 10)
	n, err := provider.GetObject(context.Background(), "bucket", "key", buf, nil)
	if err != io.EOF {
		t.Errorf("expected io.EOF, got %v", err)
	}
	if n != 0 {
		t.Errorf("expected 0 bytes, got %d", n)
	}
}

// --- List edge cases ---

func TestList_Success(t *testing.T) {
	t.Parallel()
	provider, mockClient, _ := newTestProvider(t)
	mockClient.On("ListObjectsV2", mock.Anything, &s3.ListObjectsV2Input{
		Bucket: aws.String("bucket"),
		Prefix: aws.String("logs/"),
	}).Return(&s3.ListObjectsV2Output{
		Contents: []types.Object{
			{Key: aws.String("logs/a.txt")},
			{Key: aws.String("logs/b.txt")},
		},
	}, nil)
	keys, err := provider.List(context.Background(), "bucket", "logs/")
	assertNoErr(t, err)
	if len(keys) != 2 {
		t.Fatalf("expected 2 keys, got %d", len(keys))
	}
	if keys[0] != "logs/a.txt" || keys[1] != "logs/b.txt" {
		t.Errorf("unexpected keys: %v", keys)
	}
}

func TestList_EmptyResult(t *testing.T) {
	t.Parallel()
	provider, mockClient, _ := newTestProvider(t)
	mockClient.On("ListObjectsV2", mock.Anything, mock.Anything).Return(&s3.ListObjectsV2Output{
		Contents: []types.Object{},
	}, nil)
	keys, err := provider.List(context.Background(), "bucket", "nonexistent/")
	assertNoErr(t, err)
	if len(keys) != 0 {
		t.Errorf("expected 0 keys, got %d", len(keys))
	}
}

func TestList_NilContents(t *testing.T) {
	t.Parallel()
	provider, mockClient, _ := newTestProvider(t)
	mockClient.On("ListObjectsV2", mock.Anything, mock.Anything).Return(&s3.ListObjectsV2Output{
		Contents: nil,
	}, nil)
	keys, err := provider.List(context.Background(), "bucket", "prefix/")
	assertNoErr(t, err)
	if keys != nil {
		t.Errorf("expected nil keys for nil contents, got %v", keys)
	}
}

func TestList_S3Error(t *testing.T) {
	t.Parallel()
	provider, mockClient, _ := newTestProvider(t)
	mockClient.On("ListObjectsV2", mock.Anything, mock.Anything).Return(
		(*s3.ListObjectsV2Output)(nil), errors.New("access denied"),
	)
	_, err := provider.List(context.Background(), "bucket", "prefix/")
	assertErrContains(t, err, "failed to list objects")
}

func TestList_EmptyPrefix(t *testing.T) {
	t.Parallel()
	provider, mockClient, _ := newTestProvider(t)
	mockClient.On("ListObjectsV2", mock.Anything, &s3.ListObjectsV2Input{
		Bucket: aws.String("bucket"),
		Prefix: aws.String(""),
	}).Return(&s3.ListObjectsV2Output{
		Contents: []types.Object{
			{Key: aws.String("file1.txt")},
		},
	}, nil)
	keys, err := provider.List(context.Background(), "bucket", "")
	assertNoErr(t, err)
	if len(keys) != 1 {
		t.Errorf("expected 1 key, got %d", len(keys))
	}
}

// --- Upload edge cases ---

func TestUpload_EmptyBucket(t *testing.T) {
	t.Parallel()
	provider, _, _ := newTestProvider(t)
	err := provider.Upload(context.Background(), "", "key", io.NopCloser(strings.NewReader("data")))
	assertErrContains(t, err, "bucket name is required")
}

func TestUpload_EmptyKey(t *testing.T) {
	t.Parallel()
	provider, _, _ := newTestProvider(t)
	err := provider.Upload(context.Background(), "bucket", "", io.NopCloser(strings.NewReader("data")))
	assertErrContains(t, err, "object key is required")
}

func TestUpload_SmallFile(t *testing.T) {
	t.Parallel()
	provider, mockClient, _ := newTestProvider(t)
	uploadID := aws.String("upload-123")
	mockClient.On("CreateMultipartUpload", mock.Anything, &s3.CreateMultipartUploadInput{
		Bucket: aws.String("bucket"),
		Key:    aws.String("key"),
	}).Return(&s3.CreateMultipartUploadOutput{UploadId: uploadID}, nil)
	mockClient.On("UploadPart", mock.Anything, mock.MatchedBy(func(input *s3.UploadPartInput) bool {
		return *input.Bucket == "bucket" && *input.Key == "key" && *input.PartNumber == 1
	})).Return(&s3.UploadPartOutput{ETag: aws.String("etag-1")}, nil)
	mockClient.On("CompleteMultipartUpload", mock.Anything, mock.MatchedBy(func(input *s3.CompleteMultipartUploadInput) bool {
		return *input.Bucket == "bucket" && *input.Key == "key" && len(input.MultipartUpload.Parts) == 1
	})).Return(&s3.CompleteMultipartUploadOutput{}, nil)
	err := provider.Upload(context.Background(), "bucket", "key", io.NopCloser(strings.NewReader("small data")))
	assertNoErr(t, err)
	mockClient.AssertExpectations(t)
}

func TestUpload_CreateMultipartFails(t *testing.T) {
	t.Parallel()
	provider, mockClient, _ := newTestProvider(t)
	mockClient.On("CreateMultipartUpload", mock.Anything, mock.Anything).Return(
		(*s3.CreateMultipartUploadOutput)(nil), errors.New("access denied"),
	)
	err := provider.Upload(context.Background(), "bucket", "key", io.NopCloser(strings.NewReader("data")))
	assertErrContains(t, err, "failed to create multipart upload")
}

func TestUpload_UploadPartFails_AbortsUpload(t *testing.T) {
	t.Parallel()
	provider, mockClient, _ := newTestProvider(t)
	uploadID := aws.String("upload-456")
	mockClient.On("CreateMultipartUpload", mock.Anything, mock.Anything).Return(
		&s3.CreateMultipartUploadOutput{UploadId: uploadID}, nil,
	)
	mockClient.On("UploadPart", mock.Anything, mock.Anything).Return(
		(*s3.UploadPartOutput)(nil), errors.New("network error"),
	)
	mockClient.On("AbortMultipartUpload", mock.Anything, mock.MatchedBy(func(input *s3.AbortMultipartUploadInput) bool {
		return *input.UploadId == "upload-456"
	})).Return(&s3.AbortMultipartUploadOutput{}, nil)
	err := provider.Upload(context.Background(), "bucket", "key", io.NopCloser(strings.NewReader("data")))
	assertErrContains(t, err, "failed to upload part")
	mockClient.AssertExpectations(t)
}

func TestUpload_CompleteFails_AbortsUpload(t *testing.T) {
	t.Parallel()
	provider, mockClient, _ := newTestProvider(t)
	uploadID := aws.String("upload-789")
	mockClient.On("CreateMultipartUpload", mock.Anything, mock.Anything).Return(
		&s3.CreateMultipartUploadOutput{UploadId: uploadID}, nil,
	)
	mockClient.On("UploadPart", mock.Anything, mock.Anything).Return(
		&s3.UploadPartOutput{ETag: aws.String("etag")}, nil,
	)
	mockClient.On("CompleteMultipartUpload", mock.Anything, mock.Anything).Return(
		(*s3.CompleteMultipartUploadOutput)(nil), errors.New("internal error"),
	)
	mockClient.On("AbortMultipartUpload", mock.Anything, mock.MatchedBy(func(input *s3.AbortMultipartUploadInput) bool {
		return *input.UploadId == "upload-789"
	})).Return(&s3.AbortMultipartUploadOutput{}, nil)
	err := provider.Upload(context.Background(), "bucket", "key", io.NopCloser(strings.NewReader("data")))
	assertErrContains(t, err, "failed to complete multipart upload")
	mockClient.AssertExpectations(t)
}

func TestUpload_EmptyReader(t *testing.T) {
	t.Parallel()
	provider, mockClient, _ := newTestProvider(t)
	uploadID := aws.String("upload-empty")
	mockClient.On("CreateMultipartUpload", mock.Anything, mock.Anything).Return(
		&s3.CreateMultipartUploadOutput{UploadId: uploadID}, nil,
	)
	mockClient.On("CompleteMultipartUpload", mock.Anything, mock.MatchedBy(func(input *s3.CompleteMultipartUploadInput) bool {
		return len(input.MultipartUpload.Parts) == 0
	})).Return(&s3.CompleteMultipartUploadOutput{}, nil)
	err := provider.Upload(context.Background(), "bucket", "key", io.NopCloser(strings.NewReader("")))
	assertNoErr(t, err)
	mockClient.AssertExpectations(t)
}

// --- CreateReadOnlyPresignedURL edge cases ---

func TestCreateReadOnlyPresignedURL_Error(t *testing.T) {
	t.Parallel()
	provider, _, mockPresignClient := newTestProvider(t)
	mockPresignClient.On("PresignGetObject", mock.Anything, mock.Anything, mock.Anything).Return(
		(*v4.PresignedHTTPRequest)(nil), errors.New("signing failed"),
	)
	_, err := provider.CreateReadOnlyPresignedURL(context.Background(), "bucket", "key", time.Hour, slogt.New(t))
	assertErrContains(t, err, "failed to create presigned URL")
}

func TestCreateReadOnlyPresignedURL_ReturnsAllFields(t *testing.T) {
	t.Parallel()
	provider, _, mockPresignClient := newTestProvider(t)
	headers := map[string][]string{
		"x-amz-date": {"20260101"},
		"host":       {"bucket.s3.amazonaws.com"},
	}
	mockPresignClient.On("PresignGetObject", mock.Anything, mock.Anything, mock.Anything).Return(
		&v4.PresignedHTTPRequest{
			URL:          "https://signed-url.example.com",
			Method:       "GET",
			SignedHeader: headers,
		}, nil,
	)
	result, err := provider.CreateReadOnlyPresignedURL(context.Background(), "bucket", "key", time.Hour, slogt.New(t))
	assertNoErr(t, err)
	if result.URL != "https://signed-url.example.com" {
		t.Errorf("unexpected URL: %s", result.URL)
	}
	if result.Method != "GET" {
		t.Errorf("unexpected method: %s", result.Method)
	}
	if len(result.SignedHeader) != 2 {
		t.Errorf("expected 2 signed headers, got %d", len(result.SignedHeader))
	}
}

// --- CreateWritePresignedPost edge cases ---

func TestCreateWritePresignedPost_Error(t *testing.T) {
	t.Parallel()
	provider, _, mockPresignClient := newTestProvider(t)
	mockPresignClient.On("PresignPostObject", mock.Anything, mock.Anything, mock.Anything).Return(
		(*s3.PresignedPostRequest)(nil), errors.New("signing failed"),
	)
	_, err := provider.CreateWritePresignedPost(context.Background(), "bucket", "prefix/", time.Hour, slogt.New(t))
	assertErrContains(t, err, "failed to create presigned post")
}

func TestCreateWritePresignedPost_ReturnsURLAndFields(t *testing.T) {
	t.Parallel()
	provider, _, mockPresignClient := newTestProvider(t)
	mockPresignClient.On("PresignPostObject", mock.Anything, mock.Anything, mock.Anything).Return(
		&s3.PresignedPostRequest{
			URL:    "https://post-url.example.com",
			Values: map[string]string{"key": "prefix/", "policy": "base64policy"},
		}, nil,
	)
	result, err := provider.CreateWritePresignedPost(context.Background(), "bucket", "prefix/", time.Hour, slogt.New(t))
	assertNoErr(t, err)
	if result.URL != "https://post-url.example.com" {
		t.Errorf("unexpected URL: %s", result.URL)
	}
	if result.Fields["key"] != "prefix/" {
		t.Errorf("expected key field 'prefix/', got %q", result.Fields["key"])
	}
	if result.Fields["policy"] != "base64policy" {
		t.Errorf("expected policy field, got %q", result.Fields["policy"])
	}
}

// --- parsePath edge cases (only cases not covered by TestParsePath in activities_test.go) ---

func TestParsePath_AdditionalEdgeCases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		path           string
		defaultBucket  string
		expectedBucket string
		expectedPath   string
		expectedError  string
	}{
		{name: "nested relative path", path: "a/b/c/d.txt", defaultBucket: "mybucket", expectedBucket: "mybucket", expectedPath: "a/b/c/d.txt"},
		{name: "empty path uses default bucket", path: "", defaultBucket: "fallback", expectedBucket: "fallback", expectedPath: ""},
		{name: "s3 scheme with trailing slash", path: "s3://bucket/path/", defaultBucket: "default", expectedBucket: "bucket", expectedPath: "path/"},
		{name: "path with spaces", path: "my folder/my file.txt", defaultBucket: "bucket", expectedBucket: "bucket", expectedPath: "my folder/my file.txt"},
		{name: "single char bucket and path", path: "s3://b/k", defaultBucket: "default", expectedBucket: "b", expectedPath: "k"},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			bucket, path, err := parsePath(tt.path, tt.defaultBucket)
			if tt.expectedError != "" {
				assertErrContains(t, err, tt.expectedError)
				return
			}
			assertNoErr(t, err)
			if bucket != tt.expectedBucket {
				t.Errorf("expected bucket %q, got %q", tt.expectedBucket, bucket)
			}
			if path != tt.expectedPath {
				t.Errorf("expected path %q, got %q", tt.expectedPath, path)
			}
		})
	}
}

// --- parseInternalID edge cases (only cases not covered by TestParseInternalID in filesource_test.go) ---

func TestParseInternalID_AdditionalEdgeCases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		id         string
		wantBucket string
		wantPath   string
		wantError  bool
	}{
		{name: "valid deep path", id: "s3://bucket/a/b/c/d.txt", wantBucket: "bucket", wantPath: "a/b/c/d.txt"},
		{name: "empty string", id: "", wantError: true},
		{name: "empty bucket", id: "s3:///file", wantError: true},
		{name: "only prefix", id: "s3://", wantError: true},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fd, err := parseInternalID(tt.id)
			if tt.wantError {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			assertNoErr(t, err)
			if fd.bucketName != tt.wantBucket {
				t.Errorf("expected bucket %q, got %q", tt.wantBucket, fd.bucketName)
			}
			if fd.filePath != tt.wantPath {
				t.Errorf("expected path %q, got %q", tt.wantPath, fd.filePath)
			}
		})
	}
}

// --- FileSource OpenFile edge cases ---

func TestFileSource_OpenFile_ValidationErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		fileName   string
		internalID string
	}{
		{name: "empty name", fileName: "", internalID: "s3://bucket/file"},
		{name: "empty internal ID", fileName: "name", internalID: ""},
		{name: "invalid internal ID", fileName: "name", internalID: "invalid-id"},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			mockProvider := new(MockObjectStoreProvider)
			fs := newFileSource(mockProvider)
			_, err := fs.OpenFile(context.Background(), tt.fileName, tt.internalID)
			if err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestFileSource_OpenFile_Success(t *testing.T) {
	t.Parallel()
	mockProvider := new(MockObjectStoreProvider)
	body := io.NopCloser(strings.NewReader("file contents"))
	mockProvider.On("GetObjectReader", mock.Anything, "bucket", "path/file.txt", ([]byte)(nil), (*uint)(nil)).Return(body, nil)

	fs := newFileSource(mockProvider)
	reader, err := fs.OpenFile(context.Background(), "file.txt", "s3://bucket/path/file.txt")
	assertNoErr(t, err)
	defer reader.Close()

	data, _ := io.ReadAll(reader)
	if string(data) != "file contents" {
		t.Errorf("expected 'file contents', got %q", string(data))
	}
}

func TestFileSource_OpenFile_ProviderError(t *testing.T) {
	t.Parallel()
	mockProvider := new(MockObjectStoreProvider)
	mockProvider.On("GetObjectReader", mock.Anything, "bucket", "file.txt", ([]byte)(nil), (*uint)(nil)).Return(
		(io.ReadCloser)(nil), errors.New("not found"),
	)

	fs := newFileSource(mockProvider)
	_, err := fs.OpenFile(context.Background(), "file.txt", "s3://bucket/file.txt")
	if err == nil {
		t.Fatal("expected error")
	}
}
