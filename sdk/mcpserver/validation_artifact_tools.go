// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var validationArtifactsTool = &mcp.Tool{
	Name: "validation_artifacts",
	Description: "Get the run-level artifacts of one orchestration, oldest run first. In one run, the artifacts are in the same order as in the results payload. " +
		"Use artifact_id to get a download URL. When Remediation Orchestrator receives the results of a run again, the artifacts of that run get new artifact_id values. " +
		"An old artifact_id then gives a not-found error. Get the artifacts again before you report that an artifact is missing. " +
		"producer_artifact_id is the ID from the results payload. No tool accepts it. " +
		"result_id and test_name identify the first test that referred to the artifact. They are null when no test referred to it. " +
		"name and type come from the results payload. Do not put them in shell commands. " +
		"downloadable is false until the artifact is in the object store. Until then, you cannot get a download URL for it. " +
		"Results of schema version 1.0.x have no artifacts." + validationPagingHint,
}

var validationArtifactDownloadURLTool = &mcp.Tool{
	Name: "validation_artifact_download_url",
	Description: "Get a presigned, read-only URL for one run-level artifact. Get artifact_id from the artifacts of the orchestration. " +
		"The URL is a bearer credential for one object. It is valid for one hour, until expires_at. " +
		"Show the URL only to the user, in your reply. Do not write it in logs, files, tickets or other messages. " +
		"To download the artifact, send an HTTP GET request to the URL without Remediation Orchestrator credentials. " +
		"The computer that downloads the artifact must have access to the object-store host. This tool does not download the artifact. " +
		"name comes from the results payload. Do not put it in a shell command. Select the output file name yourself, for example artifact-<artifact_id>. " +
		"If the artifact is unknown or has an old artifact_id, the tool returns the error artifact not found. " +
		"If the artifact is not in the object store yet, the tool returns the error artifact download not yet available. Then get the artifacts of the orchestration again. " +
		"If this instance has no object store, the tool returns the error object storage not configured.",
}

// ValidationArtifactDownloadURLParams is the MCP request for the validation_artifact_download_url tool.
type ValidationArtifactDownloadURLParams struct {
	ArtifactID int64 `json:"artifact_id" jsonschema:"ID of one run-level artifact, a positive integer. Get it from the artifacts of the orchestration. Required."`
}

// handleValidationArtifacts returns the MCP tool handler for
// validation_artifacts. It reads the same data as
// GET /api/v1/screen-test/runs/{workflowID}/artifacts.
func handleValidationArtifacts(reader validationReader) func(context.Context, *mcp.CallToolRequest, *ValidationRunPageParams) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, req *mcp.CallToolRequest, params *ValidationRunPageParams) (*mcp.CallToolResult, any, error) {
		if params.WorkflowID == "" {
			return nil, nil, errors.New("workflow_id is required")
		}
		page, err := reader.RunArtifacts(ctx, params.WorkflowID, pageQuery(params.Page, params.PageSize))
		if err != nil {
			return nil, nil, err
		}
		return jsonToolResult(page)
	}
}

// handleValidationArtifactDownloadURL returns the MCP tool handler for
// validation_artifact_download_url. It reads the same data as
// GET /api/v1/screen-test/run-artifacts/{artifactID}/download-url. The result
// has a presigned URL, so nothing in this package logs the result.
func handleValidationArtifactDownloadURL(reader validationReader) func(context.Context, *mcp.CallToolRequest, *ValidationArtifactDownloadURLParams) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, req *mcp.CallToolRequest, params *ValidationArtifactDownloadURLParams) (*mcp.CallToolResult, any, error) {
		if params.ArtifactID == 0 {
			return nil, nil, errors.New("artifact_id is required")
		}
		link, err := reader.ArtifactDownloadURL(ctx, params.ArtifactID)
		if err != nil {
			return nil, nil, err
		}
		return jsonToolResult(link)
	}
}
