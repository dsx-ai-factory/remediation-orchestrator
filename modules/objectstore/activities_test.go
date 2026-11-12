// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package objectstore

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func TestObjectStoreActivity_GetFile(t *testing.T) {
	bucketName := "bucket"
	filePath := "file"
	moduleName := "objectstore"

	for testName, testCase := range map[string]struct {
		setupMock  func(*MockObjectStoreProvider)
		validateFn func(*testing.T, converter.EncodedValue, error)
	}{
		"valid file": {
			setupMock: func(m *MockObjectStoreProvider) {
				m.On("ObjectExists", mock.Anything, bucketName, filePath).Return(true, int64(128), nil)
			},
			validateFn: func(t *testing.T, val converter.EncodedValue, err error) {
				if err != nil {
					t.Errorf("Expected no error, got %v", err)
				}

				fd := &fileDetails{
					bucketName:     bucketName,
					filePath:       filePath,
					fileSourceName: moduleName,
				}

				var result *getFileResult
				err = val.Get(&result)
				if err != nil {
					t.Errorf("Expected no error, got %v", err)
				}
				file := result.File
				if fd.Name() != file.Name {
					t.Errorf("Expected name %s, got %s", fd.Name(), file.Name)
				}
				if fd.FileSourceName() != file.FileSource {
					t.Errorf("Expected file source name %s, got %s", fd.FileSourceName(), file.FileSource)
				}
				if fd.InternalID() != file.FileSourceInternalID {
					t.Errorf("Expected internal ID %s, got %s", fd.InternalID(), file.FileSourceInternalID)
				}
			},
		},
		"file not found": {
			setupMock: func(m *MockObjectStoreProvider) {
				m.On("ObjectExists", mock.Anything, bucketName, filePath).Return(false, int64(128), nil)
			},
			validateFn: func(t *testing.T, val converter.EncodedValue, err error) {
				if val != nil {
					t.Errorf("Expected nil value, got %v", val)
				}
				if err == nil {
					t.Errorf("Expected error, got nil")
				}

				var appErr *temporal.ApplicationError
				if !errors.As(err, &appErr) {
					t.Errorf("Expected error to be an ApplicationError, got %v", err)
				}
				if appErr.Type() != "FileNotFound" {
					t.Errorf("Expected error type to be FileNotFound, got %s", appErr.Type())
				}
				if !appErr.NonRetryable() {
					t.Errorf("Expected error to be non-retryable, got retryable")
				}
			},
		},
		"unknown error": {
			setupMock: func(m *MockObjectStoreProvider) {
				m.On("ObjectExists", mock.Anything, bucketName, filePath).Return(false, int64(0), errors.New("unknown error"))
			},
			validateFn: func(t *testing.T, val converter.EncodedValue, err error) {
				if val != nil {
					t.Errorf("Expected nil value, got %v", val)
				}
				if err == nil {
					t.Errorf("Expected error, got nil")
				}

				var appErr *temporal.ApplicationError
				if !errors.As(err, &appErr) {
					t.Errorf("Expected error to be an ApplicationError, got %v", err)
				}
				if appErr.NonRetryable() {
					t.Errorf("Expected error to be retryable, got non-retryable")
				}
			},
		},
	} {
		t.Run(testName, func(t *testing.T) {
			mockObjectStoreProvider := new(MockObjectStoreProvider)
			testCase.setupMock(mockObjectStoreProvider)

			moduleName := "objectstore"

			// registering file source
			fs := newFileSource(mockObjectStoreProvider)
			scriptrt.RegisterFileSource(moduleName, fs)

			// creating activity
			objectStoreActivity := newActivity(mockObjectStoreProvider, bucketName, moduleName)

			// setting up temporal
			testSuite := &testsuite.WorkflowTestSuite{}
			env := testSuite.NewTestActivityEnvironment()

			// registering activity
			env.RegisterActivity(objectStoreActivity.getFile)

			// performing test
			val, err := env.ExecuteActivity(objectStoreActivity.getFile, getFileArgs{FilePath: filePath})

			// performing validations
			testCase.validateFn(t, val, err)
			mockObjectStoreProvider.AssertExpectations(t)
		})
	}
}

func TestObjectStoreActivity_UploadText(t *testing.T) {
	bodyIs := func(want string) any {
		return mock.MatchedBy(func(reader io.ReadCloser) bool {
			got, err := io.ReadAll(reader)
			return err == nil && string(got) == want
		})
	}

	for testName, testCase := range map[string]struct {
		path             string
		setupMock        func(*MockObjectStoreProvider)
		wantPath         string
		wantErr          string
		wantNonRetryable bool
	}{
		"default bucket": {
			path: "inbound/node-1.json",
			setupMock: func(m *MockObjectStoreProvider) {
				m.On("Upload", mock.Anything, "bucket", "inbound/node-1.json", bodyIs(`{"node":"node-1"}`)).Return(nil)
			},
			wantPath: "inbound/node-1.json",
		},
		"s3 path selects the bucket": {
			path: "s3://other/inbound/node-1.json",
			setupMock: func(m *MockObjectStoreProvider) {
				m.On("Upload", mock.Anything, "other", "inbound/node-1.json", bodyIs(`{"node":"node-1"}`)).Return(nil)
			},
			wantPath: "inbound/node-1.json",
		},
		"empty path": {
			path:             "",
			setupMock:        func(*MockObjectStoreProvider) {},
			wantErr:          "file path is empty",
			wantNonRetryable: true,
		},
		"upload error": {
			path: "inbound/node-1.json",
			setupMock: func(m *MockObjectStoreProvider) {
				m.On("Upload", mock.Anything, "bucket", "inbound/node-1.json", mock.Anything).Return(errors.New("access denied"))
			},
			wantErr: "access denied",
		},
	} {
		t.Run(testName, func(t *testing.T) {
			mockObjectStoreProvider := new(MockObjectStoreProvider)
			testCase.setupMock(mockObjectStoreProvider)

			objectStoreActivity := newActivity(mockObjectStoreProvider, "bucket", "objectstore")
			env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
			env.RegisterActivity(objectStoreActivity.uploadText)

			val, err := env.ExecuteActivity(objectStoreActivity.uploadText, UploadTextArgs{Text: `{"node":"node-1"}`, Path: testCase.path})
			mockObjectStoreProvider.AssertExpectations(t)

			if testCase.wantErr != "" {
				var appErr *temporal.ApplicationError
				if !errors.As(err, &appErr) {
					t.Fatalf("Expected an ApplicationError, got %v", err)
				}
				if !strings.Contains(appErr.Error(), testCase.wantErr) {
					t.Errorf("Expected error containing %q, got %v", testCase.wantErr, appErr)
				}
				if appErr.NonRetryable() != testCase.wantNonRetryable {
					t.Errorf("Expected NonRetryable=%v, got %v", testCase.wantNonRetryable, appErr.NonRetryable())
				}
				return
			}
			if err != nil {
				t.Fatalf("Expected no error, got %v", err)
			}
			var result *UploadTextResult
			if err := val.Get(&result); err != nil {
				t.Fatalf("Expected no error, got %v", err)
			}
			if result.FilePath != testCase.wantPath {
				t.Errorf("Expected file path %q, got %q", testCase.wantPath, result.FilePath)
			}
		})
	}
}

func TestParsePath(t *testing.T) {
	t.Parallel()
	defaultBucketName := "defaultBucket"
	for testName, testCase := range map[string]struct {
		path               string
		expectedBucketName string
		expectedFilePath   string
		expectedError      error
	}{
		"absolute path": {
			path:               "s3://bucket/long/file/path",
			expectedBucketName: "bucket",
			expectedFilePath:   "long/file/path",
			expectedError:      nil,
		},
		"relative path": {
			path:               "file",
			expectedBucketName: defaultBucketName,
			expectedFilePath:   "file",
			expectedError:      nil,
		},
		"invalid path": {
			path:               "s3://path",
			expectedBucketName: "",
			expectedFilePath:   "",
			expectedError:      fmt.Errorf("invalid path: \"s3://path\""),
		},
		"another invalid path": {
			path:               "s3://",
			expectedBucketName: "",
			expectedFilePath:   "",
			expectedError:      fmt.Errorf("invalid path: \"s3://\""),
		},
	} {
		t.Run(testName, func(t *testing.T) {
			bucketName, filePath, err := parsePath(testCase.path, defaultBucketName)
			if err != nil {
				if testCase.expectedError == nil {
					t.Errorf("Expected no error, got %v", err)
				} else if err.Error() != testCase.expectedError.Error() {
					t.Errorf("Expected error %v, got %v", testCase.expectedError, err)
				}
			} else {
				if bucketName != testCase.expectedBucketName {
					t.Errorf("Expected bucket name %s, got %s", testCase.expectedBucketName, bucketName)
				}
				if filePath != testCase.expectedFilePath {
					t.Errorf("Expected file path %s, got %s", testCase.expectedFilePath, filePath)
				}
			}
		})
	}
}
