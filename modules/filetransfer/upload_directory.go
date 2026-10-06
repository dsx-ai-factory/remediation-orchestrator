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
	"encoding/base64"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/objectstore"
)

const (
	uploadDirectoryPostDuration   = time.Hour
	uploadDirectoryCommandTimeout = 30 * time.Minute

	uploadDirectoryTotalMetric    = "maestro_filetransfer_upload_directory_total"
	uploadDirectoryDurationMetric = "maestro_filetransfer_upload_directory_duration_seconds"
)

// Keeping shell programs as standalone files makes them reviewable and testable
// without duplicating their contents in Go command construction.
//
//go:embed upload_directory.sh
var uploadDirectoryScript string

//go:embed clear_uploaded_directory.sh
var clearUploadedDirectoryScript string

// UploadDirectoryArgs identifies a node-local directory and logical object
// prefix. ClearAfterSuccess removes the directory's children only after every
// regular file has uploaded successfully.
type UploadDirectoryArgs struct {
	NodeID            string
	Directory         string
	Prefix            string
	ClearAfterSuccess bool
}

// UploadDirectory uploads every regular file below a node-local directory.
func (m *Module) UploadDirectory(ctx workflow.Context, args UploadDirectoryArgs) error {
	startTime := workflow.Now(ctx)
	resultLabel := "failure"
	categoryLabel := "validation_error"
	defer func() {
		metricsHandler := workflow.GetMetricsHandler(ctx).WithTags(map[string]string{
			"result":   resultLabel,
			"category": categoryLabel,
		})
		metricsHandler.Counter(uploadDirectoryTotalMetric).Inc(1)
		metricsHandler.Timer(uploadDirectoryDurationMetric).Record(workflow.Now(ctx).Sub(startTime))
	}()

	nodeID, directory, prefix, err := validateUploadDirectoryArgs(m, args)
	if err != nil {
		return err
	}

	categoryLabel = "presign_error"
	post, err := m.objectstore.CreateWritePresignedPost(ctx, prefix+"/", uploadDirectoryPostDuration)
	if err != nil {
		return fmt.Errorf("failed to create presigned post: %w", err)
	}
	err = validatePresignedPost(post)
	if err != nil {
		return err
	}

	environment := buildUploadDirectoryEnvironment(directory, post)
	categoryLabel = "command_error"
	commandResult, err := m.command.ExecuteCommand(ctx, command.ExecuteCommandArgs{
		NodeID:      nodeID,
		Command:     uploadDirectoryScript,
		Environment: environment,
		Timeout:     uploadDirectoryCommandTimeout,
	})
	if err != nil {
		return fmt.Errorf("directory upload command failed: %w", err)
	}
	if commandResult == nil {
		return fmt.Errorf("directory upload command returned no result")
	}
	if commandResult.ExitCode != 0 {
		categoryLabel = "upload_error"
		return fmt.Errorf("directory upload command exited with exit code %d", commandResult.ExitCode)
	}

	resultLabel = "success"
	categoryLabel = "success"
	if args.ClearAfterSuccess && !clearUploadedDirectory(ctx, m.command, nodeID, directory) {
		categoryLabel = "cleanup_error"
	}
	return nil
}

func validateUploadDirectoryArgs(m *Module, args UploadDirectoryArgs) (string, string, string, error) {
	if m == nil {
		return "", "", "", fmt.Errorf("filetransfer module is required")
	}
	if m.command == nil {
		return "", "", "", fmt.Errorf("command module is not configured")
	}
	if m.objectstore == nil {
		return "", "", "", fmt.Errorf("objectstore module is not configured")
	}

	nodeID := strings.TrimSpace(args.NodeID)
	if nodeID == "" {
		return "", "", "", fmt.Errorf("node ID is required")
	}

	directoryInput := args.Directory
	if directoryInput == "" {
		return "", "", "", fmt.Errorf("directory is required")
	}
	if strings.ContainsRune(directoryInput, '\x00') {
		return "", "", "", fmt.Errorf("directory contains an invalid character")
	}
	if !path.IsAbs(directoryInput) {
		return "", "", "", fmt.Errorf("directory must be absolute")
	}
	directory := path.Clean(directoryInput)
	if directory == "/" {
		return "", "", "", fmt.Errorf("root directory cannot be uploaded")
	}
	if args.ClearAfterSuccess && path.Dir(directory) == "/" {
		return "", "", "", fmt.Errorf("directory is too broad to clear")
	}

	prefixInput := strings.Trim(args.Prefix, "/")
	if strings.ContainsRune(prefixInput, '\x00') {
		return "", "", "", fmt.Errorf("prefix contains an invalid character")
	}
	prefix := path.Clean(prefixInput)
	if prefix == "." {
		return "", "", "", fmt.Errorf("prefix is required")
	}
	if prefix == ".." || strings.HasPrefix(prefix, "../") {
		return "", "", "", fmt.Errorf("prefix must not traverse above its root")
	}

	return nodeID, directory, prefix, nil
}

func validatePresignedPost(post *objectstore.PresignedPost) error {
	if post == nil {
		return fmt.Errorf("presigned post is empty")
	}
	if post.URL == "" {
		return fmt.Errorf("presigned post URL is empty")
	}
	parsedURL, err := url.Parse(post.URL)
	if err != nil || parsedURL.Host == "" || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
		return fmt.Errorf("presigned post URL is invalid")
	}

	providerKey := post.Fields["key"]
	trimmedProviderKey := strings.TrimSuffix(providerKey, "/")
	if trimmedProviderKey == "" {
		return fmt.Errorf("presigned post key is empty")
	}
	if strings.ContainsRune(trimmedProviderKey, '\x00') {
		return fmt.Errorf("presigned post key is invalid")
	}
	cleanProviderKey := path.Clean(strings.TrimPrefix(trimmedProviderKey, "/"))
	if path.IsAbs(trimmedProviderKey) || cleanProviderKey == ".." || strings.HasPrefix(cleanProviderKey, "../") {
		return fmt.Errorf("presigned post key is invalid")
	}
	return nil
}

func buildUploadDirectoryEnvironment(directory string, post *objectstore.PresignedPost) map[string]string {
	environment := map[string]string{
		"MAESTRO_UPLOAD_DIRECTORY_B64": encodeEnvironmentValue(directory),
		"MAESTRO_UPLOAD_PREFIX_B64":    encodeEnvironmentValue(strings.TrimSuffix(post.Fields["key"], "/")),
		"MAESTRO_UPLOAD_URL_B64":       encodeEnvironmentValue(post.URL),
	}

	fieldIndex := 0
	for _, name := range workflow.DeterministicKeys(post.Fields) {
		if name == "key" {
			continue
		}
		index := strconv.Itoa(fieldIndex)
		environment["MAESTRO_UPLOAD_FIELD_"+index+"_NAME_B64"] = encodeEnvironmentValue(name)
		environment["MAESTRO_UPLOAD_FIELD_"+index+"_VALUE_B64"] = encodeEnvironmentValue(post.Fields[name])
		fieldIndex++
	}
	environment["MAESTRO_UPLOAD_FIELD_COUNT"] = strconv.Itoa(fieldIndex)
	return environment
}

func encodeEnvironmentValue(value string) string {
	return base64.StdEncoding.EncodeToString([]byte(value))
}

func clearUploadedDirectory(ctx workflow.Context, executor commandExecutor, nodeID, directory string) bool {
	result, err := executor.ExecuteCommand(ctx, command.ExecuteCommandArgs{
		NodeID:  nodeID,
		Command: clearUploadedDirectoryScript,
		Environment: map[string]string{
			"MAESTRO_UPLOAD_DIRECTORY_B64": encodeEnvironmentValue(directory),
		},
		Timeout: uploadDirectoryCommandTimeout,
	})
	return err == nil && result != nil && result.ExitCode == 0
}
