// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package objectstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	s3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	smithy "github.com/aws/smithy-go"
	"github.com/stretchr/testify/mock"
)

func TestObjectStoreProvider_ObjectExists(t *testing.T) {
	bucketName := "bucket"
	objectKey := "object"

	for testName, testCase := range map[string]struct {
		setupMock  func(*MockS3Client)
		bucketName string
		objectKey  string
		validateFn func(*testing.T, bool, error, *MockS3Client)
	}{
		"object exists": {
			setupMock: func(m *MockS3Client) {
				m.On("HeadObject", mock.Anything, &s3.HeadObjectInput{
					Bucket: aws.String(bucketName),
					Key:    aws.String(objectKey),
				}).Return(&s3.HeadObjectOutput{}, nil)
			},
			bucketName: bucketName,
			objectKey:  objectKey,
			validateFn: func(t *testing.T, exists bool, err error, mockClient *MockS3Client) {
				if err != nil {
					t.Errorf("Expected no error, got %v", err)
				}
				if !exists {
					t.Errorf("Expected exists to be true, got false")
				}
				mockClient.AssertExpectations(t)
			},
		},
		"object does not exist": {
			setupMock: func(m *MockS3Client) {
				m.On("HeadObject", mock.Anything, &s3.HeadObjectInput{
					Bucket: aws.String(bucketName),
					Key:    aws.String(objectKey),
				}).Return(nil, &types.NotFound{})
			},
			bucketName: bucketName,
			objectKey:  objectKey,
			validateFn: func(t *testing.T, exists bool, err error, mockClient *MockS3Client) {
				if err != nil {
					t.Errorf("Expected no error, got %v", err)
				}
				if exists {
					t.Errorf("Expected exists to be false, got true")
				}
				mockClient.AssertExpectations(t)
			},
		},
		"unknown error": {
			setupMock: func(m *MockS3Client) {
				m.On("HeadObject", mock.Anything, &s3.HeadObjectInput{
					Bucket: aws.String(bucketName),
					Key:    aws.String(objectKey),
				}).Return(nil, errors.New("unknown error"))
			},
			bucketName: bucketName,
			objectKey:  objectKey,
			validateFn: func(t *testing.T, exists bool, err error, mockClient *MockS3Client) {
				if err == nil {
					t.Errorf("Expected an error, got nil")
				}
				if exists {
					t.Errorf("Expected exists to be false, got true")
				}
				mockClient.AssertExpectations(t)
			},
		},
		"bucket name is required": {
			setupMock:  func(m *MockS3Client) {},
			bucketName: "",
			objectKey:  objectKey,
			validateFn: func(t *testing.T, exists bool, err error, mockClient *MockS3Client) {
				if err == nil {
					t.Errorf("Expected an error, got nil")
				}
				if exists {
					t.Errorf("Expected exists to be false, got true")
				}
			},
		},
		"object key is required": {
			setupMock:  func(m *MockS3Client) {},
			bucketName: bucketName,
			objectKey:  "",
			validateFn: func(t *testing.T, exists bool, err error, mockClient *MockS3Client) {
				if err == nil {
					t.Errorf("Expected an error, got nil")
				}
				if exists {
					t.Errorf("Expected exists to be false, got true")
				}
			},
		},
	} {
		t.Run(testName, func(t *testing.T) {
			mockClient := new(MockS3Client)
			testCase.setupMock(mockClient)

			mockPresignClient := new(MockPresignClient)

			provider := newS3ObjectStoreProvider(mockClient, mockPresignClient)

			exists, _, err := provider.ObjectExists(context.Background(), testCase.bucketName, testCase.objectKey)
			testCase.validateFn(t, exists, err, mockClient)
		})
	}
}

func TestObjectStoreProvider_GetObject(t *testing.T) {
	bucketName := "bucket"
	objectKey := "object"

	for testName, testCase := range map[string]struct {
		setupMock  func(*MockS3Client)
		bucketName string
		objectKey  string
		offset     *uint
		validateFn func(*testing.T, int, error, []byte, *MockS3Client)
	}{
		"no bucket name": {
			setupMock:  func(m *MockS3Client) {},
			bucketName: "",
			objectKey:  objectKey,
			offset:     nil,
			validateFn: func(t *testing.T, n int, err error, data []byte, mockClient *MockS3Client) {
				if err == nil {
					t.Errorf("Expected an error, got nil")
				}
				if n != 0 {
					t.Errorf("Expected n to be 0, got %d", n)
				}
				if !bytes.Equal(data, make([]byte, len(data))) {
					t.Errorf("Expected data to be empty, got %v", data)
				}

				mockClient.AssertExpectations(t)
			},
		},
		"no key": {
			setupMock:  func(m *MockS3Client) {},
			bucketName: bucketName,
			objectKey:  "",
			offset:     nil,
			validateFn: func(t *testing.T, n int, err error, data []byte, mockClient *MockS3Client) {
				if err == nil {
					t.Errorf("Expected error, got nil")
				}
				if n != 0 {
					t.Errorf("Expected n to be 0, got %d", n)
				}
				if !bytes.Equal(data, make([]byte, len(data))) {
					t.Errorf("Expected data to be empty, got %v", data)
				}

				mockClient.AssertExpectations(t)
			},
		},
		"no offset": {
			setupMock: func(m *MockS3Client) {
				m.On("GetObject", mock.Anything, &s3.GetObjectInput{
					Bucket: aws.String(bucketName),
					Key:    aws.String(objectKey),
					Range:  aws.String("bytes=0-9"),
				}).Return(&s3.GetObjectOutput{
					Body: io.NopCloser(bytes.NewReader([]byte("0123456789"))),
				}, nil)
			},
			bucketName: bucketName,
			objectKey:  objectKey,
			offset:     nil,
			validateFn: func(t *testing.T, n int, err error, data []byte, mockClient *MockS3Client) {
				if err != nil {
					t.Errorf("Expected no error, got %v", err)
				}
				if n != 10 {
					t.Errorf("Expected n to be 10, got %d", n)
				}
				if !bytes.Equal(data, []byte("0123456789")) {
					t.Errorf("Expected data to be '0123456789', got %v", data)
				}

				mockClient.AssertExpectations(t)
			},
		},
		"with offset": {
			setupMock: func(m *MockS3Client) {
				m.On("GetObject", mock.Anything, &s3.GetObjectInput{
					Bucket: aws.String(bucketName),
					Key:    aws.String(objectKey),
					Range:  aws.String("bytes=10-19"),
				}).Return(&s3.GetObjectOutput{
					Body: io.NopCloser(bytes.NewReader([]byte("01234"))),
				}, nil)
			},
			bucketName: bucketName,
			objectKey:  objectKey,
			offset:     toUintPtr(10),
			validateFn: func(t *testing.T, n int, err error, data []byte, mockClient *MockS3Client) {
				if err != nil {
					t.Errorf("Expected no error, got %v", err)
				}
				if n != 5 {
					t.Errorf("Expected n to be 5, got %d", n)
				}
				if !bytes.Equal(data[:5], []byte("01234")) {
					t.Errorf("Expected data to be '01234', got %v", data[:5])
				}

				mockClient.AssertExpectations(t)
			},
		},
		"invalid range": {
			setupMock: func(m *MockS3Client) {
				m.On("GetObject", mock.Anything, &s3.GetObjectInput{
					Bucket: aws.String(bucketName),
					Key:    aws.String(objectKey),
					Range:  aws.String("bytes=0-9"),
				}).Return(nil, &smithy.GenericAPIError{
					Code:    "InvalidRange",
					Message: "The requested range is not valid for the request. Try another range.",
					Fault:   smithy.FaultServer,
				})
			},
			bucketName: bucketName,
			objectKey:  objectKey,
			offset:     nil,
			validateFn: func(t *testing.T, n int, err error, data []byte, mockClient *MockS3Client) {
				if err == nil {
					t.Errorf("Expected error, got nil")
				}
				if err != io.EOF {
					t.Errorf("Expected error to be io.EOF, got %v", err)
				}
				if n != 0 {
					t.Errorf("Expected n to be 0, got %d", n)
				}
				if !bytes.Equal(data, make([]byte, len(data))) {
					t.Errorf("Expected data to be empty, got %v", data)
				}

				mockClient.AssertExpectations(t)
			},
		},
	} {
		t.Run(testName, func(t *testing.T) {
			mockClient := new(MockS3Client)
			testCase.setupMock(mockClient)

			mockPresignClient := new(MockPresignClient)

			provider := newS3ObjectStoreProvider(mockClient, mockPresignClient)

			bytes := make([]byte, 10)
			n, err := provider.GetObject(context.Background(), testCase.bucketName, testCase.objectKey, bytes, testCase.offset)

			testCase.validateFn(t, n, err, bytes, mockClient)
		})
	}
}

func TestObjectStoreProvider_GetObject_ReadBehavior(t *testing.T) {
	bucketName := "bucket"
	objectKey := "object"

	tests := []struct {
		name      string
		setupMock func(*MockS3Client)
		wantN     int
		wantErr   string
		wantData  []byte
		ctx       context.Context
		bufSize   int // Allow different buffer sizes for testing
	}{
		{
			name: "multiple partial reads",
			setupMock: func(m *MockS3Client) {
				m.On("GetObject", mock.Anything, &s3.GetObjectInput{
					Bucket: aws.String(bucketName),
					Key:    aws.String(objectKey),
					Range:  aws.String("bytes=0-9"),
				}).Return(&s3.GetObjectOutput{
					Body: io.NopCloser(&mockReader{
						data:      []byte("1234567890"),
						chunkSize: 3, // Read 3 bytes at a time
					}),
				}, nil)
			},
			wantN:    10,
			wantData: []byte("1234567890"),
			ctx:      context.Background(),
			bufSize:  10,
		},
		{
			name: "exact buffer size read with multiple chunks",
			setupMock: func(m *MockS3Client) {
				m.On("GetObject", mock.Anything, &s3.GetObjectInput{
					Bucket: aws.String(bucketName),
					Key:    aws.String(objectKey),
					Range:  aws.String("bytes=0-7"),
				}).Return(&s3.GetObjectOutput{
					Body: io.NopCloser(&mockReader{
						data:      []byte("12345678"),
						chunkSize: 2, // Read 2 bytes at a time
					}),
				}, nil)
			},
			wantN:    8,
			wantData: []byte("12345678"),
			ctx:      context.Background(),
			bufSize:  8,
		},
		{
			name: "varying chunk sizes",
			setupMock: func(m *MockS3Client) {
				m.On("GetObject", mock.Anything, &s3.GetObjectInput{
					Bucket: aws.String(bucketName),
					Key:    aws.String(objectKey),
					Range:  aws.String("bytes=0-9"),
				}).Return(&s3.GetObjectOutput{
					Body: io.NopCloser(&mockReader{
						data:          []byte("1234567890"),
						varyingChunks: true,
						chunkSequence: []int{1, 3, 2, 4}, // Will read in these chunk sizes
					}),
				}, nil)
			},
			wantN:    10,
			wantData: []byte("1234567890"),
			ctx:      context.Background(),
			bufSize:  10,
		},
		{
			name: "EOF after multiple partial reads",
			setupMock: func(m *MockS3Client) {
				m.On("GetObject", mock.Anything, &s3.GetObjectInput{
					Bucket: aws.String(bucketName),
					Key:    aws.String(objectKey),
					Range:  aws.String("bytes=0-9"),
				}).Return(&s3.GetObjectOutput{
					Body: io.NopCloser(&mockReader{
						data:      []byte("12345"),
						chunkSize: 2,
						err:       io.EOF,
					}),
				}, nil)
			},
			wantN:    5,
			wantData: []byte("12345"),
			ctx:      context.Background(),
			bufSize:  10,
		},
		{
			name: "error after multiple partial reads",
			setupMock: func(m *MockS3Client) {
				m.On("GetObject", mock.Anything, &s3.GetObjectInput{
					Bucket: aws.String(bucketName),
					Key:    aws.String(objectKey),
					Range:  aws.String("bytes=0-9"),
				}).Return(&s3.GetObjectOutput{
					Body: io.NopCloser(&mockReader{
						data:      []byte("1234567"),
						chunkSize: 2,
						err:       errors.New("network error"),
					}),
				}, nil)
			},
			wantN:    7,
			wantErr:  "error reading object: network error",
			wantData: []byte("1234567"),
			ctx:      context.Background(),
			bufSize:  10,
		},
		{
			name: "zero read after partial reads",
			setupMock: func(m *MockS3Client) {
				m.On("GetObject", mock.Anything, &s3.GetObjectInput{
					Bucket: aws.String(bucketName),
					Key:    aws.String(objectKey),
					Range:  aws.String("bytes=0-9"),
				}).Return(&s3.GetObjectOutput{
					Body: io.NopCloser(&mockReader{
						data:           []byte("123"),
						chunkSize:      1,
						returnZeroRead: true,
					}),
				}, nil)
			},
			wantN:    3,
			wantErr:  "unexpected end of data without EOF",
			wantData: []byte("123"),
			ctx:      context.Background(),
			bufSize:  10,
		},
		{
			name: "context cancelled between chunks",
			setupMock: func(m *MockS3Client) {
				m.On("GetObject", mock.Anything, &s3.GetObjectInput{
					Bucket: aws.String(bucketName),
					Key:    aws.String(objectKey),
					Range:  aws.String("bytes=0-9"),
				}).Return(&s3.GetObjectOutput{
					Body: io.NopCloser(&mockReader{
						data:      []byte("12345"),
						chunkSize: 2,
						delay:     true,
					}),
				}, nil)
			},
			wantN:    -1,
			wantErr:  "context canceled",
			wantData: []byte("1234"),
			ctx: func() context.Context {
				ctx, cancel := context.WithCancel(context.Background())
				go func() {
					time.Sleep(10 * time.Millisecond)
					cancel()
				}()
				return ctx
			}(),
			bufSize: 10,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockClient := new(MockS3Client)
			tt.setupMock(mockClient)

			mockPresignClient := new(MockPresignClient)

			provider := newS3ObjectStoreProvider(mockClient, mockPresignClient)

			data := make([]byte, tt.bufSize)
			n, err := provider.GetObject(tt.ctx, bucketName, objectKey, data, nil)

			if tt.wantErr != "" {
				if err == nil {
					t.Errorf("expected error containing %q, got nil", tt.wantErr)
				} else if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("expected error containing %q, got %q", tt.wantErr, err.Error())
				}
			} else if err != nil {
				t.Errorf("unexpected error: %v", err)
			}

			if tt.wantN == -1 {
				// don't check return data
				return
			}

			if n != tt.wantN {
				t.Errorf("expected %d bytes read, got %d", tt.wantN, n)
			}

			if !bytes.Equal(data[:n], tt.wantData) {
				t.Errorf("expected data %q, got %q", tt.wantData, data[:n])
			}

			mockClient.AssertExpectations(t)
		})
	}
}

func TestObjectStoreProvider_CreateReadOnlyPresignedURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		bucketName       string
		objectKey        string
		url              string
		method           string
		signedHeader     map[string][]string
		setupMock        func(c *MockPresignClient, bucketName, objectKey, url, method string, signedHeader map[string][]string)
		wantURL          string
		wantMethod       string
		wantSignedHeader map[string][]string
	}{
		{
			name:       "success",
			bucketName: "bucket",
			objectKey:  "object",
			url:        "https://example.com",
			method:     "GET",
			signedHeader: map[string][]string{
				"Authorization": {"Bearer token"},
			},
			setupMock: func(c *MockPresignClient, bucketName, objectKey, url, method string, signedHeader map[string][]string) {
				c.On(
					"PresignGetObject",
					mock.Anything,
					&s3.GetObjectInput{
						Bucket: aws.String(bucketName),
						Key:    aws.String(objectKey),
					},
					mock.AnythingOfType("func(*s3.PresignOptions)"),
				).Return(
					&v4.PresignedHTTPRequest{
						URL:          url,
						Method:       method,
						SignedHeader: signedHeader,
					}, nil,
				)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockClient := new(MockS3Client)

			mockPresignClient := new(MockPresignClient)
			tt.setupMock(mockPresignClient, tt.bucketName, tt.objectKey, tt.url, tt.method, tt.signedHeader)

			provider := newS3ObjectStoreProvider(mockClient, mockPresignClient)

			presignedRequest, err := provider.CreateReadOnlyPresignedURL(context.Background(), tt.bucketName, tt.objectKey, 1*time.Hour, slog.New(slog.NewTextHandler(os.Stdout, nil)))
			if err != nil {
				t.Fatalf("failed to create read-only presigned URL: %v", err)
			}

			if presignedRequest.URL != tt.url {
				t.Errorf("expected URL to be %s, got %s", tt.url, presignedRequest.URL)
			}
			if presignedRequest.Method != tt.method {
				t.Errorf("expected method to be %s, got %s", tt.method, presignedRequest.Method)
			}
			if len(presignedRequest.SignedHeader) != len(tt.signedHeader) {
				t.Errorf("expected %d signed headers, got %d", len(tt.signedHeader), len(presignedRequest.SignedHeader))
			}
			for key, val := range tt.signedHeader {
				if val[0] != presignedRequest.SignedHeader[key][0] {
					t.Errorf("expected %s header to be %s, got %s", key, val[0], presignedRequest.SignedHeader[key][0])
				}
			}

			mockPresignClient.AssertExpectations(t)
		})
	}
}

func TestObjectStoreProvider_CreateWritePresignedPost(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		bucketName string
		objectKey  string
		url        string
		fields     map[string]string
		setupMock  func(c *MockPresignClient, bucketName, objectKey, url string, fields map[string]string)
	}{
		{
			name:       "success",
			bucketName: "bucket",
			objectKey:  "object",
			url:        "https://example.com",
			fields:     map[string]string{"key": "object"},
			setupMock: func(c *MockPresignClient, bucketName, objectKey, url string, fields map[string]string) {
				c.On(
					"PresignPostObject",
					mock.Anything,
					&s3.PutObjectInput{
						Bucket: aws.String(bucketName),
						Key:    aws.String(objectKey),
					},
					mock.AnythingOfType("func(*s3.PresignPostOptions)"),
				).Return(
					&s3.PresignedPostRequest{
						URL:    url,
						Values: fields,
					}, nil,
				)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockClient := new(MockS3Client)

			mockPresignClient := new(MockPresignClient)
			tt.setupMock(mockPresignClient, tt.bucketName, tt.objectKey, tt.url, tt.fields)

			provider := newS3ObjectStoreProvider(mockClient, mockPresignClient)

			presignedPost, err := provider.CreateWritePresignedPost(context.Background(), tt.bucketName, tt.objectKey, 1*time.Hour, slog.New(slog.NewTextHandler(os.Stdout, nil)))
			if err != nil {
				t.Fatalf("failed to create write presigned post: %v", err)
			}

			if presignedPost.URL != tt.url {
				t.Errorf("expected URL to be %s, got %s", tt.url, presignedPost.URL)
			}
			if len(presignedPost.Fields) != len(tt.fields) {
				t.Errorf("expected %d fields, got %d", len(tt.fields), len(presignedPost.Fields))
			}
			for key, val := range tt.fields {
				if val != presignedPost.Fields[key] {
					t.Errorf("expected %s field to be %s, got %s", key, val, presignedPost.Fields[key])
				}
			}

			mockPresignClient.AssertExpectations(t)
		})
	}
}

// mockReader implements io.Reader for testing read behavior
type mockReader struct {
	data           []byte
	err            error
	pos            int
	chunkSize      int
	varyingChunks  bool
	chunkSequence  []int
	currentChunk   int
	returnZeroRead bool
	delay          bool
}

func (r *mockReader) Read(p []byte) (n int, err error) {
	if r.delay {
		time.Sleep(5 * time.Millisecond)
	}

	if r.pos >= len(r.data) {
		if r.returnZeroRead {
			return 0, nil
		}
		if r.err != nil {
			return 0, r.err
		}
		return 0, io.EOF
	}

	// Calculate how many bytes to read in this chunk
	remainingData := len(r.data) - r.pos
	maxRead := len(p)
	chunkSize := maxRead

	if r.varyingChunks && len(r.chunkSequence) > 0 {
		chunkSize = r.chunkSequence[r.currentChunk%len(r.chunkSequence)]
		r.currentChunk++
	} else if r.chunkSize > 0 {
		chunkSize = r.chunkSize
	}

	if chunkSize > remainingData {
		chunkSize = remainingData
	}
	if chunkSize > maxRead {
		chunkSize = maxRead
	}

	n = copy(p, r.data[r.pos:r.pos+chunkSize])
	r.pos += n

	if r.pos >= len(r.data) && r.err != nil {
		err = r.err
	}

	return n, err
}

func toUintPtr(n int) *uint {
	u := uint(n)
	return &u
}

func TestS3ProviderSignsWithConfiguredCredentials(t *testing.T) {
	const (
		staticKeyID = "AKIDSTATIC"
		roleKeyID   = "ASIAROLE"
		roleToken   = "role-session-token"
		roleArn     = "arn:aws:iam::123456789012:role/example-writer"
	)

	tests := map[string]struct {
		roleArn         string
		wantS3KeyID     string
		wantS3Token     string
		wantSTSRequests int
	}{
		"static keys without role_arn": {
			wantS3KeyID: staticKeyID,
		},
		"assumed role with role_arn": {
			roleArn:         roleArn,
			wantS3KeyID:     roleKeyID,
			wantS3Token:     roleToken,
			wantSTSRequests: 1,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var stsForms []url.Values
			var stsAuths []string
			stsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseForm(); err != nil {
					t.Errorf("parse STS form: %v", err)
				}
				mu.Lock()
				stsForms = append(stsForms, r.PostForm)
				stsAuths = append(stsAuths, r.Header.Get("Authorization"))
				mu.Unlock()
				w.Header().Set("Content-Type", "text/xml")
				fmt.Fprintf(w, `<AssumeRoleResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/">
  <AssumeRoleResult>
    <Credentials>
      <AccessKeyId>%s</AccessKeyId>
      <SecretAccessKey>role-secret</SecretAccessKey>
      <SessionToken>%s</SessionToken>
      <Expiration>%s</Expiration>
    </Credentials>
  </AssumeRoleResult>
</AssumeRoleResponse>`, roleKeyID, roleToken, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
			}))
			defer stsServer.Close()
			t.Setenv("AWS_ENDPOINT_URL_STS", stsServer.URL)

			var s3Auth, s3Token string
			s3Server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				s3Auth = r.Header.Get("Authorization")
				s3Token = r.Header.Get("X-Amz-Security-Token")
				mu.Unlock()
				w.Header().Set("Content-Length", "0")
			}))
			defer s3Server.Close()

			provider, err := newS3ObjectStoreProviderFromConfig(context.Background(), &ModuleConfig{
				BucketName:      "bucket",
				AccessKeyID:     staticKeyID,
				SecretAccessKey: "static-secret",
				BaseEndpoint:    s3Server.URL,
				Region:          "us-east-2",
				RoleArn:         tc.roleArn,
			})
			if err != nil {
				t.Fatalf("newS3ObjectStoreProviderFromConfig: %v", err)
			}
			if _, _, err := provider.ObjectExists(context.Background(), "bucket", "key"); err != nil {
				t.Fatalf("ObjectExists: %v", err)
			}

			mu.Lock()
			defer mu.Unlock()
			if !strings.Contains(s3Auth, "Credential="+tc.wantS3KeyID+"/") {
				t.Errorf("S3 Authorization = %q, want credential %s", s3Auth, tc.wantS3KeyID)
			}
			if s3Token != tc.wantS3Token {
				t.Errorf("S3 X-Amz-Security-Token = %q, want %q", s3Token, tc.wantS3Token)
			}
			if len(stsForms) != tc.wantSTSRequests {
				t.Fatalf("STS requests = %d, want %d", len(stsForms), tc.wantSTSRequests)
			}
			for i, form := range stsForms {
				if got := form.Get("Action"); got != "AssumeRole" {
					t.Errorf("STS Action = %q, want AssumeRole", got)
				}
				if got := form.Get("RoleArn"); got != roleArn {
					t.Errorf("STS RoleArn = %q, want %q", got, roleArn)
				}
				if got := form.Get("RoleSessionName"); got != "maestro-session" {
					t.Errorf("STS RoleSessionName = %q, want maestro-session", got)
				}
				if !strings.Contains(stsAuths[i], "Credential="+staticKeyID+"/") {
					t.Errorf("STS Authorization = %q, want credential %s", stsAuths[i], staticKeyID)
				}
			}
		})
	}
}
