// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package ociobjectstorage

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oracle/oci-go-sdk/v65/objectstorage"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker/workertest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/oci"
)

type fakeObjectStorageClient struct {
	request objectstorage.CreatePreauthenticatedRequestRequest
	result  objectstorage.CreatePreauthenticatedRequestResponse
	err     error
	calls   int
}

func (c *fakeObjectStorageClient) CreatePreauthenticatedRequest(ctx context.Context, request objectstorage.CreatePreauthenticatedRequestRequest) (objectstorage.CreatePreauthenticatedRequestResponse, error) {
	c.calls++
	c.request = request
	return c.result, c.err
}

func TestNewModuleDoesNotInitializeObjectStorageClient(t *testing.T) {
	module, err := NewModule(&ModuleConfig{
		BaseModuleConfig: oci.BaseModuleConfig{
			UserOCID:    "user",
			TenancyOCID: "tenancy",
			Region:      "us-ashburn-1",
			Fingerprint: "fingerprint",
		},
		Namespace: "namespace",
	}, worker.NewMockWorker())
	if err != nil {
		t.Fatalf("NewModule returned error: %v", err)
	}
	if module == nil {
		t.Fatal("expected module")
	}
}

func TestCreatePreauthenticatedRequestURLUsesRuntimeClient(t *testing.T) {
	fullPath := "https://objectstorage.example/par" // oss-allow: private-surface (grandfathered)
	client := &fakeObjectStorageClient{
		result: objectstorage.CreatePreauthenticatedRequestResponse{
			PreauthenticatedRequest: objectstorage.PreauthenticatedRequest{
				AccessUri: ptr("/p/access"), // oss-allow: private-surface (grandfathered)
				FullPath:  &fullPath,
			},
		},
	}
	activity := newOCIObjectStorageActivity(oci.BaseModuleConfig{}, "namespace", "")
	activity.client = client

	result, err := executeCreatePreauthenticatedRequestURLActivity(t, activity, createPreauthenticatedRequestURLArgs{
		Name:         "test-par",
		BucketName:   "bucket",
		ObjectPrefix: "prefix",
		AccessType:   string(objectstorage.CreatePreauthenticatedRequestDetailsAccessTypeObjectread),
	})
	if err != nil {
		t.Fatalf("createPreauthenticatedRequestURL returned error: %v", err)
	}
	if result.PreauthenticatedRequestURL != fullPath {
		t.Fatalf("PreauthenticatedRequestURL = %q, want %q", result.PreauthenticatedRequestURL, fullPath)
	}
	if client.calls != 1 {
		t.Fatalf("client calls = %d, want 1", client.calls)
	}
	if client.request.NamespaceName == nil || *client.request.NamespaceName != "namespace" {
		t.Fatalf("namespace = %v, want namespace", client.request.NamespaceName)
	}
	if client.request.BucketName == nil || *client.request.BucketName != "bucket" {
		t.Fatalf("bucket = %v, want bucket", client.request.BucketName)
	}
	if client.request.ObjectName == nil || *client.request.ObjectName != "prefix" {
		t.Fatalf("object name = %v, want prefix", client.request.ObjectName)
	}
}

func TestCreatePreauthenticatedRequestURLReturnsErrorWithoutFullPath(t *testing.T) {
	activity := newOCIObjectStorageActivity(oci.BaseModuleConfig{}, "namespace", "")
	activity.client = &fakeObjectStorageClient{
		result: objectstorage.CreatePreauthenticatedRequestResponse{
			PreauthenticatedRequest: objectstorage.PreauthenticatedRequest{
				AccessUri: ptr("/p/access"), // oss-allow: private-surface (grandfathered)
			},
		},
	}

	_, err := executeCreatePreauthenticatedRequestURLActivity(t, activity, createPreauthenticatedRequestURLArgs{
		Name:         "test-par",
		BucketName:   "bucket",
		ObjectPrefix: "prefix",
		AccessType:   string(objectstorage.CreatePreauthenticatedRequestDetailsAccessTypeObjectread),
	})

	if err == nil || !strings.Contains(err.Error(), "full path is nil") {
		t.Fatalf("error = %v, want full path is nil", err)
	}
}

func TestCreatePreauthenticatedRequestURLReturnsRuntimeInitError(t *testing.T) {
	activity := newOCIObjectStorageActivity(oci.BaseModuleConfig{}, "namespace", "")

	_, err := executeCreatePreauthenticatedRequestURLActivity(t, activity, createPreauthenticatedRequestURLArgs{
		Name:         "test-par",
		BucketName:   "bucket",
		ObjectPrefix: "prefix",
		AccessType:   string(objectstorage.CreatePreauthenticatedRequestDetailsAccessTypeObjectread),
	})

	if err == nil {
		t.Fatal("expected runtime init error")
	}
	if !strings.Contains(err.Error(), "initialize OCI object storage client") {
		t.Fatalf("error %q does not contain runtime client context", err.Error())
	}
	if !strings.Contains(err.Error(), "private_key_file_path is required") {
		t.Fatalf("error %q does not contain missing key context", err.Error())
	}
	assertNonRetryableApplicationError(t, err, errorTypeInvalidOCIConfig)
}

func TestCreatePreauthenticatedRequestURLReturnsNonRetryableInvalidAccessType(t *testing.T) {
	client := &fakeObjectStorageClient{}
	activity := newOCIObjectStorageActivity(oci.BaseModuleConfig{}, "namespace", "")
	activity.client = client

	_, err := executeCreatePreauthenticatedRequestURLActivity(t, activity, createPreauthenticatedRequestURLArgs{
		Name:         "test-par",
		BucketName:   "bucket",
		ObjectPrefix: "prefix",
		AccessType:   "invalid",
	})

	if err == nil {
		t.Fatal("expected invalid access type error")
	}
	if !strings.Contains(err.Error(), "invalid value specified for access type: invalid") {
		t.Fatalf("error %q does not contain invalid access type context", err.Error())
	}
	assertNonRetryableApplicationError(t, err, errorTypeInvalidAccessType)
	if client.calls != 0 {
		t.Fatalf("client calls = %d, want 0", client.calls)
	}
}

func TestCreatePreauthenticatedRequestURLReturnsRetryableServiceError(t *testing.T) {
	client := &fakeObjectStorageClient{
		err: errors.New("service unavailable"),
	}
	activity := newOCIObjectStorageActivity(oci.BaseModuleConfig{}, "namespace", "")
	activity.client = client

	_, err := executeCreatePreauthenticatedRequestURLActivity(t, activity, createPreauthenticatedRequestURLArgs{
		Name:         "test-par",
		BucketName:   "bucket",
		ObjectPrefix: "prefix",
		AccessType:   string(objectstorage.CreatePreauthenticatedRequestDetailsAccessTypeObjectread),
	})

	if err == nil {
		t.Fatal("expected service error")
	}
	if !strings.Contains(err.Error(), "failed to create preauthenticated request") {
		t.Fatalf("error %q does not contain service call context", err.Error())
	}
	var appErr *temporal.ApplicationError
	if errors.As(err, &appErr) && appErr.NonRetryable() {
		t.Fatalf("expected retryable service error, got non-retryable application error type %q", appErr.Type())
	}
	if client.calls != 1 {
		t.Fatalf("client calls = %d, want 1", client.calls)
	}
}

func TestObjectStorageActivityCachesSuccessfulClient(t *testing.T) {
	activity := newOCIObjectStorageActivity(validOCIBaseModuleConfig(t), "namespace", "")

	first, err := activity.objectStorageClient()
	if err != nil {
		t.Fatalf("first objectStorageClient returned error: %v", err)
	}
	activity.config = oci.BaseModuleConfig{}
	second, err := activity.objectStorageClient()
	if err != nil {
		t.Fatalf("second objectStorageClient returned error: %v", err)
	}

	if first == nil || second == nil {
		t.Fatal("activity returned nil client")
	}
}

func TestObjectStorageActivityAppliesEndpointOverride(t *testing.T) {
	endpoint := "http://127.0.0.1:8080"
	activity := newOCIObjectStorageActivity(validOCIBaseModuleConfig(t), "namespace", endpoint)

	got, err := activity.objectStorageClient()
	if err != nil {
		t.Fatalf("objectStorageClient returned error: %v", err)
	}
	client, ok := got.(objectstorage.ObjectStorageClient)
	if !ok {
		t.Fatalf("objectStorageClient returned %T, want objectstorage.ObjectStorageClient", got)
	}
	if client.Host != endpoint {
		t.Fatalf("client host = %q, want %q", client.Host, endpoint)
	}
}

func TestObjectStorageActivityDoesNotCacheFailedClientInitialization(t *testing.T) {
	activity := newOCIObjectStorageActivity(oci.BaseModuleConfig{}, "namespace", "")

	_, err := activity.objectStorageClient()
	if err == nil || !strings.Contains(err.Error(), "private_key_file_path is required") {
		t.Fatalf("first objectStorageClient error = %v, want missing private key", err)
	}
	activity.config = validOCIBaseModuleConfig(t)
	got, err := activity.objectStorageClient()
	if err != nil {
		t.Fatalf("second objectStorageClient returned error: %v", err)
	}

	if got == nil {
		t.Fatal("activity returned nil client")
	}
}

func validOCIBaseModuleConfig(t *testing.T) oci.BaseModuleConfig {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatalf("failed to generate RSA key: %v", err)
	}
	privateKey := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	})
	privateKeyPath := filepath.Join(t.TempDir(), "oci_private_key.pem")
	if err := os.WriteFile(privateKeyPath, privateKey, 0o600); err != nil {
		t.Fatalf("failed to write OCI private key: %v", err)
	}

	return oci.BaseModuleConfig{
		UserOCID:           "user",
		TenancyOCID:        "tenancy",
		Region:             "us-ashburn-1",
		Fingerprint:        "fingerprint",
		PrivateKeyFilePath: privateKeyPath,
	}
}

func ptr[T any](v T) *T {
	return &v
}

func TestNewModuleRegistersCanonicalAndLegacyActivities(t *testing.T) {
	w := workertest.NewRecordingWorker()
	_, err := NewModule(&ModuleConfig{
		BaseModuleConfig: oci.BaseModuleConfig{
			UserOCID:    "user",
			TenancyOCID: "tenancy",
			Region:      "us-ashburn-1",
			Fingerprint: "fingerprint",
		},
		Namespace: "namespace",
	}, w)
	if err != nil {
		t.Fatalf("NewModule returned error: %v", err)
	}

	if _, ok := w.Activities["ociobjectstorage/"+activityCreatePreauthenticatedRequestURL]; !ok {
		t.Errorf("missing canonical activity registration")
	}
	if _, ok := w.Activities["oci_object_storage/"+activityCreatePreauthenticatedRequestURL]; !ok {
		t.Errorf("missing legacy activity registration")
	}
}

func executeCreatePreauthenticatedRequestURLActivity(t *testing.T, activity *ociObjectStorageActivities, args createPreauthenticatedRequestURLArgs) (*createPreauthenticatedRequestURLResult, error) {
	t.Helper()

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(activity.createPreauthenticatedRequestURL)

	value, err := env.ExecuteActivity(activity.createPreauthenticatedRequestURL, args)
	if err != nil {
		return nil, err
	}

	var result createPreauthenticatedRequestURLResult
	if err := value.Get(&result); err != nil {
		t.Fatalf("failed to decode result: %v", err)
	}
	return &result, nil
}

func assertNonRetryableApplicationError(t *testing.T, err error, wantType string) {
	t.Helper()

	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) {
		t.Fatalf("error = %T, want Temporal application error", err)
	}
	if !appErr.NonRetryable() {
		t.Fatalf("application error type %q is retryable", appErr.Type())
	}
	if appErr.Type() != wantType {
		t.Fatalf("application error type = %q, want %q", appErr.Type(), wantType)
	}
}
