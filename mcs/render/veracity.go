// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package render

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
)

var (
	veracityRunIDRE                 = regexp.MustCompile(`--run-id\s+('[^']*'|"[^"]*"|[^\s'"]+)`)
	veracityStatusRunIDPositionalRE = regexp.MustCompile(`\bstatus\s+('[^']*'|"[^"]*"|[^\s'"]+)`)
	veracityUploadPolicyRE          = regexp.MustCompile(`--upload-policy\s+('[^']*'|"[^"]*"|[^\s]+)`)
	veracityFindResultPathRE        = regexp.MustCompile(`\*/['"]?([^/'"]+)['"]?/result\.json`)
	veracityCatResultPathRE         = regexp.MustCompile(`/runs/([^/'"]+)/.*result\.json`)
	veracityFindRunPathRE           = regexp.MustCompile(`\*/['"]?([^/'"]+)['"]?/run\.json`)
	veracityCatRunPathRE            = regexp.MustCompile(`/runs/(?:[^/'"]+/)?([^/'"]+)/run\.json`)
	veracityDotRunRE                = regexp.MustCompile(`\.\.+`)
)

const veracityShard = "202606"

type veracityUploadPolicy struct {
	URL    string            `json:"url"`
	Fields map[string]string `json:"fields"`
}

func veracity(ctx mcs.RenderContext) (mcs.CommandResponse, bool, error) {
	lower := strings.ToLower(ctx.Event.Command)
	switch {
	case strings.Contains(lower, "veracity-linux-universal") ||
		strings.Contains(lower, "setup init") && strings.Contains(lower, "veracity"):
		return mcs.CommandResponse{Stdout: "veracity installed\n"}, true, nil
	case strings.Contains(lower, "assets provision") && strings.Contains(lower, "veracity"):
		return mcs.CommandResponse{Stdout: "veracity assets provisioned\n"}, true, nil
	case strings.Contains(lower, "veracity") && strings.Contains(lower, " validate ") &&
		(strings.Contains(lower, "--results-format maestro2.0") || strings.Contains(lower, "--detach")):
		runID := stripQuotes(regexFirst(veracityRunIDRE, ctx.Event.Command))
		if runID == "" {
			runID = "mcs-veracity-run"
		}
		result, err := veracityResultJSON(ctx, runID)
		if err != nil {
			return mcs.CommandResponse{}, true, err
		}
		uploadPolicy, hasUploadPolicy, err := parseVeracityUploadPolicy(ctx.Event.Command)
		if err != nil {
			return mcs.CommandResponse{Stderr: err.Error() + "\n", ExitCode: 1}, true, nil
		}
		if hasUploadPolicy {
			objectKey, err := uploadVeracityResult(uploadPolicy, veracityObjectStoreResultKey(runID), []byte(result.JSON))
			if err != nil {
				return mcs.CommandResponse{Stderr: err.Error() + "\n", ExitCode: 1}, true, nil
			}
			ctx.RecordVeracityUpload(runID, mcs.VeracityUploadRecord{ObjectKey: objectKey, OverallStatus: result.OverallStatus, ExitCode: result.ExitCode, Uploaded: true})
			return mcs.CommandResponse{Stdout: fmt.Sprintf("veracity validate complete; run_id=%s; uploaded_result_key=%s\n", runID, objectKey)}, true, nil
		}
		// This branch handles submit commands with no --upload-policy: the
		// real veracity CLI would upload autonomously here, which MCS can't
		// intercept over SSH. If an object store uploader is configured
		// (mcs start --rustfs-config, or its defaults), MCS writes the
		// result directly instead, so the deterministic key it always
		// records is actually fetchable.
		objectKey := veracityObjectStoreResultKey(runID)
		uploadErr := ctx.UploadToObjectStore(objectKey, []byte(result.JSON))
		if uploadErr != nil && !errors.Is(uploadErr, mcs.ErrObjectStoreUploaderNotConfigured) {
			return mcs.CommandResponse{Stderr: uploadErr.Error() + "\n", ExitCode: 1}, true, nil
		}
		ctx.RecordVeracityUpload(runID, mcs.VeracityUploadRecord{ObjectKey: objectKey, OverallStatus: result.OverallStatus, ExitCode: result.ExitCode, Uploaded: uploadErr == nil})
		return mcs.CommandResponse{Stdout: fmt.Sprintf("veracity validate complete; run_id=%s\n", runID)}, true, nil
	case strings.Contains(lower, "veracity") && strings.Contains(lower, " status ") && strings.Contains(lower, "--format json"):
		runID := stripQuotes(regexFirst(veracityRunIDRE, ctx.Event.Command))
		if runID == "" {
			runID = stripQuotes(regexFirst(veracityStatusRunIDPositionalRE, ctx.Event.Command))
		}
		if runID == "" {
			runID = "mcs-veracity-run"
		}
		record, hasRecord := ctx.LookupVeracityUpload(runID)
		if !hasRecord {
			stdout, err := json.Marshal(map[string]any{"state": "submitted", "terminal": false})
			if err != nil {
				return mcs.CommandResponse{}, true, err
			}
			return mcs.CommandResponse{Stdout: string(stdout) + "\n"}, true, nil
		}
		stdout, err := json.Marshal(map[string]any{
			"state":          "done",
			"terminal":       true,
			"overall_status": record.OverallStatus,
			"exit_code":      record.ExitCode,
			"result_key":     record.ObjectKey,
			"should_retry":   false,
			"upload_ok":      record.Uploaded,
		})
		if err != nil {
			return mcs.CommandResponse{}, true, err
		}
		return mcs.CommandResponse{Stdout: string(stdout) + "\n"}, true, nil
	case strings.Contains(lower, "run.json") && strings.Contains(lower, "cat"):
		runID := regexFirst(veracityCatRunPathRE, ctx.Event.Command)
		if runID == "" {
			runID = regexFirst(veracityFindRunPathRE, ctx.Event.Command)
		}
		if runID == "" {
			runID = "mcs-veracity-run"
		}
		stdout, err := veracityRunJSON(runID)
		if err != nil {
			return mcs.CommandResponse{}, true, err
		}
		return mcs.CommandResponse{Stdout: stdout + "\n"}, true, nil
	case strings.Contains(lower, "find ") && strings.Contains(lower, "/runs") && strings.Contains(lower, "run.json"):
		runID := regexFirst(veracityFindRunPathRE, ctx.Event.Command)
		if runID == "" {
			runID = "mcs-veracity-run"
		}
		return mcs.CommandResponse{Stdout: fmt.Sprintf("/cm/shared/veracity/runs/%s/%s/run.json\n", veracityShard, runID)}, true, nil
	case strings.Contains(lower, "result.json") && strings.Contains(lower, "cat") && strings.Contains(lower, "/runs"):
		runID := regexFirst(veracityCatResultPathRE, ctx.Event.Command)
		if runID == "" {
			runID = regexFirst(veracityFindResultPathRE, ctx.Event.Command)
		}
		if runID == "" {
			runID = "mcs-veracity-run"
		}
		result, err := veracityResultJSON(ctx, runID)
		if err != nil {
			return mcs.CommandResponse{}, true, err
		}
		return mcs.CommandResponse{Stdout: result.JSON + "\n"}, true, nil
	case strings.Contains(lower, "find ") && strings.Contains(lower, "/runs") && strings.Contains(lower, "result.json"):
		runID := regexFirst(veracityFindResultPathRE, ctx.Event.Command)
		if runID == "" {
			runID = "mcs-veracity-run"
		}
		return mcs.CommandResponse{Stdout: fmt.Sprintf("/cm/shared/veracity/runs/%s/screen/result.json\n", runID)}, true, nil
	default:
		return mcs.CommandResponse{}, false, nil
	}
}

// veracityResult is the payload of a simulated veracity validate run: the
// serialized result JSON itself, plus the fields callers need without
// re-parsing it back out.
type veracityResult struct {
	JSON          string
	OverallStatus string
	ExitCode      int
}

func veracityResultJSON(ctx mcs.RenderContext, runID string) (veracityResult, error) {
	node := veracityResultNode(ctx)
	fault, hasFault := firstFault(node)
	status := "PASS"
	overallStatus := "PASS"
	exitCode := 0
	hostsPassed := 1
	hostsFailed := 0
	message := "MCS simulated veracity validation passed"
	if hasFault {
		status = "FAIL"
		overallStatus = "FAIL"
		exitCode = 1
		hostsPassed = 0
		hostsFailed = 1
		message = veracityFailureMessage(fault)
	}

	testName := faultMetadata(fault, "screentest_test_name", "fast-nccl")
	testType := faultMetadata(fault, "screentest_test_type", "MNST")
	timestamp := faultMetadata(fault, "screentest_timestamp", "2026-06-16T22:00:00Z")
	resultKey := veracityResultKey(runID)

	test := map[string]any{
		"test_name": testName,
		"status":    status,
	}
	if message != "" {
		test["message"] = message
	}
	if hasFault {
		test["error"] = map[string]any{
			"category": veracityErrorCategory(fault),
			"message":  message,
		}
	}
	if metric := veracityMetric(fault); metric != nil {
		test["metrics"] = []map[string]any{metric}
	}

	payload := map[string]any{
		"schema_version": "2.0.0",
		"test_id":        runID,
		"cluster_id":     ctx.ClusterID,
		"test_type":      testType,
		"timestamp":      timestamp,
		"result_summary": map[string]any{
			"overall_status": overallStatus,
			"should_retry":   false,
			"hosts_passed":   hostsPassed,
			"hosts_failed":   hostsFailed,
			"hosts_excluded": 0,
		},
		"execution_summary": map[string]any{
			"hosts_targeted": 1,
			"hosts_tested":   1,
		},
		"extensions": map[string]any{
			"upload": map[string]any{
				"result_key": resultKey,
			},
		},
		"environment": map[string]any{
			"hosts": []map[string]any{{
				"hostname": node.ID,
			}},
		},
		"results": map[string]any{
			"tests": []map[string]any{test},
		},
	}
	out, err := json.Marshal(payload)
	if err != nil {
		return veracityResult{}, fmt.Errorf("marshal veracity result: %w", err)
	}
	return veracityResult{JSON: string(out), OverallStatus: overallStatus, ExitCode: exitCode}, nil
}

// sanitizeRunIDForKey makes runID safe to use as an object-store key
// segment: ".." segments could write outside the intended key prefix, and
// embedded "/" could introduce new segments, so both are stripped.
func sanitizeRunIDForKey(runID string) string {
	runID = strings.Trim(runID, "/")
	runID = veracityDotRunRE.ReplaceAllString(runID, "")
	runID = strings.ReplaceAll(runID, "/", "_")
	if runID == "" {
		runID = "mcs-veracity-run"
	}
	return runID
}

func veracityResultKey(runID string) string {
	runID = sanitizeRunIDForKey(runID)
	return runID + "/screen/result.json"
}

func veracityObjectStoreResultKey(runID string) string {
	runID = sanitizeRunIDForKey(runID)
	return "2026-06/" + runID + "/result.json"
}

func veracityRunJSON(runID string) (string, error) {
	runID = sanitizeRunIDForKey(runID)
	out, err := json.Marshal(map[string]any{
		"shard":  veracityShard,
		"run_id": runID,
	})
	if err != nil {
		return "", fmt.Errorf("marshal veracity run metadata: %w", err)
	}
	return string(out), nil
}

func veracityErrorCategory(fault mcs.Fault) string {
	switch faultMetadata(fault, "screentest_failure_category", "other_error") {
	case "setup", "setup_error":
		return "setup_error"
	case "execution", "execution_error":
		return "execution_error"
	case "infrastructure", "infrastructure_error":
		return "infrastructure_error"
	case "timeout", "timeout_error":
		return "timeout_error"
	case "configuration", "configuration_error":
		return "configuration_error"
	case "resource", "resource_error":
		return "resource_error"
	case "network", "network_error":
		return "network_error"
	case "permission", "permission_error":
		return "permission_error"
	case "unknown", "unknown_error":
		return "unknown_error"
	case "other", "validation", "other_error":
		return "other_error"
	default:
		return "other_error"
	}
}

func parseVeracityUploadPolicy(command string) (veracityUploadPolicy, bool, error) {
	matches := veracityUploadPolicyRE.FindStringSubmatch(command)
	if len(matches) < 2 {
		return veracityUploadPolicy{}, false, nil
	}
	raw := strings.TrimSpace(matches[1])
	if len(raw) >= 2 && ((raw[0] == '\'' && raw[len(raw)-1] == '\'') || (raw[0] == '"' && raw[len(raw)-1] == '"')) {
		raw = raw[1 : len(raw)-1]
	}
	decoded, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return veracityUploadPolicy{}, true, fmt.Errorf("decode veracity upload policy: %w", err)
	}
	var policy veracityUploadPolicy
	if err := json.Unmarshal(decoded, &policy); err != nil {
		return veracityUploadPolicy{}, true, fmt.Errorf("parse veracity upload policy: %w", err)
	}
	if policy.URL == "" {
		return veracityUploadPolicy{}, true, fmt.Errorf("veracity upload policy missing url")
	}
	if policy.Fields == nil {
		policy.Fields = map[string]string{}
	}
	return policy, true, nil
}

func uploadVeracityResult(policy veracityUploadPolicy, resultKey string, resultJSON []byte) (string, error) {
	objectKey, keyErr := veracityUploadObjectKey(policy.Fields, resultKey)
	if keyErr != nil {
		return "", keyErr
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for k, v := range policy.Fields {
		if k == "key" {
			v = objectKey
		}
		if err := writer.WriteField(k, v); err != nil {
			return "", fmt.Errorf("build veracity upload form field %q: %w", k, err)
		}
	}
	if _, ok := policy.Fields["key"]; !ok {
		if err := writer.WriteField("key", objectKey); err != nil {
			return "", fmt.Errorf("build veracity upload form key: %w", err)
		}
	}
	part, err := writer.CreateFormFile("file", "result.json")
	if err != nil {
		return "", fmt.Errorf("build veracity upload file part: %w", err)
	}
	if _, writeErr := part.Write(resultJSON); writeErr != nil {
		return "", fmt.Errorf("write veracity upload file part: %w", writeErr)
	}
	if closeErr := writer.Close(); closeErr != nil {
		return "", fmt.Errorf("finalize veracity upload form: %w", closeErr)
	}

	req, err := http.NewRequest(http.MethodPost, policy.URL, &body)
	if err != nil {
		return "", fmt.Errorf("create veracity upload request: %w", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("upload veracity result.json to objectstore: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusBadRequest {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return "", fmt.Errorf("upload veracity result.json to objectstore: status %s: %s", resp.Status, strings.TrimSpace(string(respBody)))
	}
	return objectKey, nil
}

func veracityUploadObjectKey(fields map[string]string, resultKey string) (string, error) {
	prefix := fieldValue(fields, "key")
	if prefix == "" {
		var err error
		prefix, err = veracityPolicyKeyPrefix(fieldValue(fields, "policy"))
		if err != nil {
			return "", err
		}
	}
	return joinObjectKey(prefix, resultKey), nil
}

func fieldValue(fields map[string]string, name string) string {
	for k, v := range fields {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

func veracityPolicyKeyPrefix(encodedPolicy string) (string, error) {
	if encodedPolicy == "" {
		return "", nil
	}
	decoded, err := base64.StdEncoding.DecodeString(encodedPolicy)
	if err != nil {
		return "", fmt.Errorf("decode veracity upload POST policy: %w", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(decoded, &doc); err != nil {
		return "", fmt.Errorf("parse veracity upload POST policy: %w", err)
	}
	conditions, _ := doc["conditions"].([]any)
	for _, condition := range conditions {
		if exact, ok := condition.(map[string]any); ok {
			if key, ok := exact["key"].(string); ok {
				return key, nil
			}
			continue
		}
		parts, ok := condition.([]any)
		if !ok || len(parts) < 3 {
			continue
		}
		op, _ := parts[0].(string)
		field, _ := parts[1].(string)
		prefix, _ := parts[2].(string)
		if op == "starts-with" && field == "$key" {
			return prefix, nil
		}
	}
	return "", nil
}

func joinObjectKey(prefix, resultKey string) string {
	prefix = strings.Trim(prefix, "/")
	resultKey = strings.Trim(resultKey, "/")
	if prefix == "" {
		return resultKey
	}
	if resultKey == "" {
		return prefix
	}
	return prefix + "/" + resultKey
}

func veracityResultNode(ctx mcs.RenderContext) mcs.NodeState {
	if len(ctx.Node.Faults) > 0 {
		return ctx.Node
	}
	nodes := append([]mcs.NodeState(nil), ctx.Nodes()...)
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	for _, node := range nodes {
		if len(node.Faults) > 0 {
			return node
		}
	}
	return ctx.Node
}

func firstFault(node mcs.NodeState) (mcs.Fault, bool) {
	if len(node.Faults) == 0 {
		return mcs.Fault{}, false
	}
	ids := make([]string, 0, len(node.Faults))
	for id := range node.Faults {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return node.Faults[ids[0]], true
}

func veracityFailureMessage(fault mcs.Fault) string {
	if msg := faultMetadata(fault, "screentest_error_message", ""); msg != "" {
		return msg
	}
	if busbw := fault.Metadata["busbw_gbps"]; busbw != "" {
		expected := fault.Metadata["expected_gbps"]
		if expected == "" {
			expected = "350.0"
		}
		return fmt.Sprintf("network fabric bandwidth below threshold: busbw %s GB/s, expected >= %s GB/s", busbw, expected)
	}
	if fault.ID != "" {
		return "simulated veracity failure for " + fault.ID
	}
	return "simulated veracity failure"
}

func veracityMetric(fault mcs.Fault) map[string]any {
	busbw := fault.Metadata["busbw_gbps"]
	expected := fault.Metadata["expected_gbps"]
	if busbw == "" || expected == "" {
		return nil
	}
	busbwValue, err := strconv.ParseFloat(busbw, 64)
	if err != nil {
		return nil
	}
	expectedValue, err := strconv.ParseFloat(expected, 64)
	if err != nil {
		return nil
	}
	return map[string]any{
		"name":  faultMetadata(fault, "screentest_metric_name", "busbw"),
		"value": busbwValue,
		"unit":  "GB/s",
		"pass_criteria": map[string]any{
			"min": expectedValue,
		},
	}
}

func faultMetadata(fault mcs.Fault, key string, fallback string) string {
	if fault.Metadata == nil {
		return fallback
	}
	if value := strings.TrimSpace(fault.Metadata[key]); value != "" {
		return value
	}
	return fallback
}

func regexFirst(re *regexp.Regexp, value string) string {
	matches := re.FindStringSubmatch(value)
	if len(matches) < 2 {
		return ""
	}
	return matches[1]
}

func stripQuotes(value string) string {
	if len(value) >= 2 && ((value[0] == '\'' && value[len(value)-1] == '\'') || (value[0] == '"' && value[len(value)-1] == '"')) {
		return value[1 : len(value)-1]
	}
	return value
}
