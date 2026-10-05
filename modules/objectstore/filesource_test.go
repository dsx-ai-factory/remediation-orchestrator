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
	"io"
	"testing"
)

func TestFileDetails(t *testing.T) {
	bucketName := "bucket"
	filePath := "file"
	fileSourceName := "objectstore"

	for testName, testCase := range map[string]struct {
		details      *fileDetails
		expectedID   string
		expectedName string
	}{
		"valid id": {
			details: &fileDetails{
				bucketName:     bucketName,
				filePath:       filePath,
				fileSourceName: fileSourceName,
			},
			expectedID:   "s3://bucket/file",
			expectedName: filePath,
		},
		"empty bucket name": {
			details: &fileDetails{
				bucketName:     "",
				filePath:       filePath,
				fileSourceName: fileSourceName,
			},
			expectedID:   "",
			expectedName: filePath,
		},
		"empty file path": {
			details: &fileDetails{
				bucketName:     bucketName,
				filePath:       "",
				fileSourceName: fileSourceName,
			},
			expectedID:   "",
			expectedName: "",
		},
	} {
		t.Run(testName, func(t *testing.T) {
			d := testCase.details
			actualId := d.InternalID()
			actualName := d.Name()
			actualFileSourceName := d.FileSourceName()
			if actualId != testCase.expectedID {
				t.Errorf("Expected ID %s, got %s", testCase.expectedID, actualId)
			}
			if actualName != testCase.expectedName {
				t.Errorf("Expected name %s, got %s", testCase.expectedName, actualName)
			}
			if actualFileSourceName != fileSourceName {
				t.Errorf("Expected file source name %s, got %s", fileSourceName, actualFileSourceName)
			}
		})
	}
}

func TestParseInternalID(t *testing.T) {
	for testName, testCase := range map[string]struct {
		id                 string
		expectedBucketName string
		expectedFilePath   string
		expectedError      bool
	}{
		"valid id": {
			id:                 "s3://bucket/file",
			expectedBucketName: "bucket",
			expectedFilePath:   "file",
			expectedError:      false,
		},
		"missing prefix": {
			id:                 "bucket/file",
			expectedBucketName: "",
			expectedFilePath:   "",
			expectedError:      true,
		},
		"insufficient parts": {
			id:                 "s3://bucket",
			expectedBucketName: "",
			expectedFilePath:   "",
			expectedError:      true,
		},
	} {
		t.Run(testName, func(t *testing.T) {
			fd, err := parseInternalID(testCase.id)
			if testCase.expectedError {
				if err == nil {
					t.Errorf("Expected an error but got none")
				}
			} else {
				if err != nil {
					t.Errorf("Expected no error but got: %v", err)
				}
				if fd.bucketName != testCase.expectedBucketName {
					t.Errorf("Expected bucket name %s but got %s", testCase.expectedBucketName, fd.bucketName)
				}
				if fd.filePath != testCase.expectedFilePath {
					t.Errorf("Expected file path %s but got %s", testCase.expectedFilePath, fd.filePath)
				}
			}
		})
	}
}

func performAndValidateRead(t *testing.T, rc io.ReadCloser, p []byte, bufferSize int, expectedErr error, expectedOffset uint, expectedComplete bool) {
	n, err := rc.Read(p)
	// validating the read
	if err != expectedErr {
		t.Errorf("Expected error %v, got %v", expectedErr, err)
	}
	if n != bufferSize {
		t.Errorf("Expected %d bytes, got %d", bufferSize, n)
	}
}
