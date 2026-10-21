// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package filetransfer

import (
	_ "embed"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/objectstore"
)

const (
	verifiedGzipUploadDuration = time.Hour
	defaultMaxGzipSizeBytes    = int64(512 * 1024 * 1024)
	maximumMaxGzipSizeBytes    = int64(2 * 1024 * 1024 * 1024)
)

var uploadResultPattern = regexp.MustCompile(`^([0-9a-f]{64})\t([1-9][0-9]*)\n?$`)

//go:embed upload_verified_gzip.sh
var uploadVerifiedGzipScript string

// UploadVerifiedGzipArgs describes one create-only diagnostic archive upload.
type UploadVerifiedGzipArgs struct {
	NodeID          string
	SourceFile      string
	ObjectPath      string
	RequiredContent string
	MaxSizeBytes    int64
}

// UploadVerifiedGzip validates a gzip archive on the source node, uploads it
// with a create-only precondition, and reads the stored generation back to
// verify its SHA-256 before returning the provider URI.
func (m *Module) UploadVerifiedGzip(ctx workflow.Context, args UploadVerifiedGzipArgs) (*objectstore.VerifiedObject, error) {
	if err := validateVerifiedGzipArgs(m, &args); err != nil {
		return nil, err
	}

	request, err := m.objectstore.CreateImmutableWritePresignedURL(ctx, args.ObjectPath, verifiedGzipUploadDuration)
	if err != nil {
		return nil, fmt.Errorf("creating immutable upload request: %w", err)
	}
	if validationErr := validateImmutableWriteRequest(request); validationErr != nil {
		return nil, validationErr
	}

	environment := immutableUploadEnvironment(args, request)
	result, err := m.command.ExecuteCommand(ctx, command.ExecuteCommandArgs{
		NodeID:      args.NodeID,
		Command:     uploadVerifiedGzipScript,
		Environment: environment,
		Timeout:     uploadDirectoryCommandTimeout,
	})
	if err != nil {
		return nil, fmt.Errorf("verified gzip upload command failed: %w", err)
	}
	if result == nil {
		return nil, fmt.Errorf("verified gzip upload command returned no result")
	}
	if result.ExitCode != 0 {
		return nil, fmt.Errorf("verified gzip upload command exited with exit code %d", result.ExitCode)
	}

	match := uploadResultPattern.FindStringSubmatch(result.Stdout)
	if match == nil {
		return nil, fmt.Errorf("verified gzip upload command returned an invalid receipt")
	}
	size, err := strconv.ParseInt(match[2], 10, 64)
	if err != nil {
		return nil, fmt.Errorf("parsing verified gzip size: %w", err)
	}

	verified, err := m.objectstore.VerifyObject(ctx, args.ObjectPath, match[1], size)
	if err != nil {
		return nil, fmt.Errorf("verifying uploaded gzip object: %w", err)
	}
	return verified, nil
}

func validateVerifiedGzipArgs(m *Module, args *UploadVerifiedGzipArgs) error {
	if m == nil || m.command == nil {
		return fmt.Errorf("command module is not configured")
	}
	if m.objectstore == nil {
		return fmt.Errorf("objectstore module is not configured")
	}
	args.NodeID = strings.TrimSpace(args.NodeID)
	if args.NodeID == "" {
		return fmt.Errorf("node ID is required")
	}
	if !path.IsAbs(args.SourceFile) || path.Clean(args.SourceFile) == "/" || !strings.HasSuffix(args.SourceFile, ".gz") {
		return fmt.Errorf("source file must be an absolute .gz path")
	}
	if strings.ContainsRune(args.SourceFile, '\x00') {
		return fmt.Errorf("source file contains an invalid character")
	}

	objectPath := strings.Trim(args.ObjectPath, "/")
	if strings.ContainsRune(objectPath, '\x00') || path.Clean(objectPath) != objectPath || !strings.HasPrefix(objectPath, "provider-repair/") || !strings.HasSuffix(objectPath, ".log.gz") {
		return fmt.Errorf("object path must be a normalized provider-repair/.../*.log.gz path")
	}
	args.ObjectPath = objectPath

	if strings.TrimSpace(args.RequiredContent) == "" {
		return fmt.Errorf("required archive content marker is required")
	}
	if strings.ContainsRune(args.RequiredContent, '\x00') || strings.ContainsRune(args.RequiredContent, '\n') {
		return fmt.Errorf("required archive content marker contains an invalid character")
	}
	if args.MaxSizeBytes == 0 {
		args.MaxSizeBytes = defaultMaxGzipSizeBytes
	}
	if args.MaxSizeBytes < 1 || args.MaxSizeBytes > maximumMaxGzipSizeBytes {
		return fmt.Errorf("max size must be between 1 and %d bytes", maximumMaxGzipSizeBytes)
	}
	return nil
}

func validateImmutableWriteRequest(request *objectstore.PresignedRequest) error {
	if request == nil || request.URL == "" {
		return fmt.Errorf("immutable upload request is empty")
	}
	if request.Method != http.MethodPut {
		return fmt.Errorf("immutable upload request method must be PUT")
	}
	if values := request.SignedHeader["x-goog-if-generation-match"]; len(values) != 1 || values[0] != "0" {
		return fmt.Errorf("immutable upload request is missing the create-only precondition")
	}
	return nil
}

func immutableUploadEnvironment(args UploadVerifiedGzipArgs, request *objectstore.PresignedRequest) map[string]string {
	environment := map[string]string{
		"MAESTRO_MAX_SIZE_BYTES":       strconv.FormatInt(args.MaxSizeBytes, 10),
		"MAESTRO_REQUIRED_CONTENT_B64": encodeEnvironmentValue(args.RequiredContent),
		"MAESTRO_SOURCE_FILE_B64":      encodeEnvironmentValue(args.SourceFile),
		"MAESTRO_UPLOAD_METHOD_B64":    encodeEnvironmentValue(request.Method),
		"MAESTRO_UPLOAD_URL_B64":       encodeEnvironmentValue(request.URL),
	}

	headerIndex := 0
	for _, name := range workflow.DeterministicKeys(request.SignedHeader) {
		for _, value := range request.SignedHeader[name] {
			index := strconv.Itoa(headerIndex)
			environment["MAESTRO_UPLOAD_HEADER_"+index+"_NAME_B64"] = encodeEnvironmentValue(name)
			environment["MAESTRO_UPLOAD_HEADER_"+index+"_VALUE_B64"] = encodeEnvironmentValue(value)
			headerIndex++
		}
	}
	environment["MAESTRO_UPLOAD_HEADER_COUNT"] = strconv.Itoa(headerIndex)
	return environment
}
