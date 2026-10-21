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
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/objectstore"
)

const testArchiveSHA256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func writeTestGzip(t *testing.T, contents string) (string, []byte) {
	t.Helper()
	archivePath := filepath.Join(t.TempDir(), "report.log.gz")
	archive, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	compressor := gzip.NewWriter(archive)
	_, err = compressor.Write([]byte(contents))
	if err != nil {
		t.Fatal(err)
	}
	err = compressor.Close()
	if err != nil {
		t.Fatal(err)
	}
	err = archive.Close()
	if err != nil {
		t.Fatal(err)
	}
	compressed, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	return archivePath, compressed
}

func installVerifiedGzipTestTools(t *testing.T) string {
	t.Helper()
	binDirectory := t.TempDir()
	tools := map[string]string{
		"stat": `#!/usr/bin/env bash
set -euo pipefail
target="${@: -1}"
wc -c <"$target" | tr -d ' '
`,
		"sha256sum": `#!/usr/bin/env bash
set -euo pipefail
printf '%s  %s\n' '` + testArchiveSHA256 + `' "${@: -1}"
`,
		"sleep": `#!/usr/bin/env bash
exit 0
`,
	}
	for name, contents := range tools {
		if err := os.WriteFile(filepath.Join(binDirectory, name), []byte(contents), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return binDirectory
}

func verifiedGzipScriptEnvironment(sourceFile, requiredContent, uploadURL, binDirectory string, maxSize int64) []string {
	return append(os.Environ(),
		"MAESTRO_MAX_SIZE_BYTES="+strconv.FormatInt(maxSize, 10),
		"MAESTRO_REQUIRED_CONTENT_B64="+encodeEnvironmentValue(requiredContent),
		"MAESTRO_SOURCE_FILE_B64="+encodeEnvironmentValue(sourceFile),
		"MAESTRO_UPLOAD_METHOD_B64="+encodeEnvironmentValue(http.MethodPut),
		"MAESTRO_UPLOAD_URL_B64="+encodeEnvironmentValue(uploadURL),
		"MAESTRO_UPLOAD_HEADER_COUNT=1",
		"MAESTRO_UPLOAD_HEADER_0_NAME_B64="+encodeEnvironmentValue("x-goog-if-generation-match"),
		"MAESTRO_UPLOAD_HEADER_0_VALUE_B64="+encodeEnvironmentValue("0"),
		"PATH="+binDirectory+":"+os.Getenv("PATH"),
	)
}

func TestUploadVerifiedGzipScriptValidatesMarkerAndCreateOnlyUpload(t *testing.T) {
	t.Parallel()
	archivePath, compressed := writeTestGzip(t, "Starting GPU MST dump\n"+strings.Repeat("diagnostic data\n", 1<<19))

	type upload struct {
		method              string
		generationMatch     string
		compressedArchive   []byte
		readCompressedError error
	}
	uploaded := make(chan upload, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		uploaded <- upload{
			method:              r.Method,
			generationMatch:     r.Header.Get("x-goog-if-generation-match"),
			compressedArchive:   body,
			readCompressedError: err,
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cmd := exec.Command("bash", "-c", uploadVerifiedGzipScript)
	cmd.Env = verifiedGzipScriptEnvironment(archivePath, "Starting GPU MST dump", server.URL, installVerifiedGzipTestTools(t), int64(len(compressed)))
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("verified gzip script failed: %v\n%s", err, output)
	}
	wantReceipt := testArchiveSHA256 + "\t" + strconv.Itoa(len(compressed)) + "\n"
	if string(output) != wantReceipt {
		t.Errorf("upload receipt = %q, want %q", output, wantReceipt)
	}

	request := <-uploaded
	if request.readCompressedError != nil {
		t.Fatal(request.readCompressedError)
	}
	if request.method != http.MethodPut || request.generationMatch != "0" {
		t.Errorf("upload request = %s generation %q, want PUT generation 0", request.method, request.generationMatch)
	}
	if string(request.compressedArchive) != string(compressed) {
		t.Error("uploaded archive differs from the validated source archive")
	}
}

func TestUploadVerifiedGzipScriptRecoversCommittedUploadAfterLostResponse(t *testing.T) {
	t.Parallel()
	archivePath, compressed := writeTestGzip(t, "Starting GPU MST dump\ndiagnostic data\n")

	var mu sync.Mutex
	attempts := 0
	var committed []byte
	var handlerFailure string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			mu.Lock()
			handlerFailure = err.Error()
			mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
			return
		}

		mu.Lock()
		attempts++
		attempt := attempts
		if attempt == 1 {
			committed = append([]byte(nil), body...)
		}
		mu.Unlock()

		if attempt == 1 {
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				mu.Lock()
				handlerFailure = "response writer does not support connection hijacking"
				mu.Unlock()
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			conn, _, err := hijacker.Hijack()
			if err != nil {
				mu.Lock()
				handlerFailure = err.Error()
				mu.Unlock()
				return
			}
			_ = conn.Close()
			return
		}

		w.WriteHeader(http.StatusPreconditionFailed)
	}))
	defer server.Close()

	cmd := exec.Command("bash", "-c", uploadVerifiedGzipScript)
	cmd.Env = verifiedGzipScriptEnvironment(archivePath, "Starting GPU MST dump", server.URL, installVerifiedGzipTestTools(t), int64(len(compressed)))
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("verified gzip script failed after committed upload lost its response: %v", err)
	}
	wantReceipt := testArchiveSHA256 + "\t" + strconv.Itoa(len(compressed)) + "\n"
	if string(output) != wantReceipt {
		t.Errorf("upload receipt = %q, want %q", output, wantReceipt)
	}

	mu.Lock()
	defer mu.Unlock()
	if handlerFailure != "" {
		t.Fatalf("upload handler failed: %s", handlerFailure)
	}
	if attempts != 2 {
		t.Errorf("upload attempts = %d, want 2", attempts)
	}
	if string(committed) != string(compressed) {
		t.Error("committed archive differs from the validated source archive")
	}
}

func TestUploadVerifiedGzipScriptRejectsInvalidArchives(t *testing.T) {
	t.Parallel()
	validArchive, compressed := writeTestGzip(t, "ordinary diagnostics without the required marker")
	corruptArchive := filepath.Join(t.TempDir(), "corrupt.log.gz")
	if err := os.WriteFile(corruptArchive, []byte("not gzip data"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name           string
		archive        string
		requiredMarker string
		maxSize        int64
	}{
		{name: "missing marker", archive: validArchive, requiredMarker: "Starting GPU MST dump", maxSize: int64(len(compressed))},
		{name: "corrupt gzip", archive: corruptArchive, requiredMarker: "Starting GPU MST dump", maxSize: 1024},
		{name: "oversized archive", archive: validArchive, requiredMarker: "Starting GPU MST dump", maxSize: int64(len(compressed) - 1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			cmd := exec.Command("bash", "-c", uploadVerifiedGzipScript)
			cmd.Env = verifiedGzipScriptEnvironment(test.archive, test.requiredMarker, "http://127.0.0.1:1", installVerifiedGzipTestTools(t), test.maxSize)
			if output, err := cmd.CombinedOutput(); err == nil {
				t.Fatalf("verified gzip script accepted invalid archive\n%s", output)
			}
		})
	}
}

func TestUploadVerifiedGzipVerifiesObject(t *testing.T) {
	t.Parallel()
	objectPath := "provider-repair/workflow/node/signature/20261006T120000Z.log.gz"
	uri := "gs://repair-logs/tenant/" + objectPath
	store := &fakeWritePresignedPostCreator{
		immutableRequest: &objectstore.PresignedRequest{
			URL:          "https://uploads.example.test/signed",
			Method:       "PUT",
			SignedHeader: map[string][]string{"x-goog-if-generation-match": {"0"}},
		},
		verifiedObject: &objectstore.VerifiedObject{
			URI:        uri,
			ObjectPath: "tenant/" + objectPath,
			Generation: 77,
			SHA256:     testArchiveSHA256,
			Size:       1234,
		},
	}
	executor := &recordingCommandExecutor{results: []*command.ExecuteCommandResult{{
		ExitCode: 0,
		Stdout:   testArchiveSHA256 + "\t1234\n",
	}}}
	module := &Module{command: executor, objectstore: store}

	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()
	var got *objectstore.VerifiedObject
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		var err error
		got, err = module.UploadVerifiedGzip(ctx, UploadVerifiedGzipArgs{
			NodeID:          "node-1",
			SourceFile:      "/var/log/diagnostics/nvidia-bug-report.log.gz",
			ObjectPath:      objectPath,
			RequiredContent: "Starting GPU MST dump",
		})
		return err
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("UploadVerifiedGzip() error = %v", err)
	}
	if got.URI != uri || got.Generation != 77 || got.SHA256 != testArchiveSHA256 {
		t.Fatalf("verified object = %#v", got)
	}
	if store.verifyCalls != 1 {
		t.Fatalf("verify calls = %d, want 1", store.verifyCalls)
	}
	if store.verifiedSHA256 != testArchiveSHA256 || store.verifiedSize != 1234 {
		t.Errorf("verification receipt = %q/%d", store.verifiedSHA256, store.verifiedSize)
	}
	if len(executor.calls) != 1 {
		t.Fatalf("command calls = %d, want 1", len(executor.calls))
	}
	call := executor.calls[0]
	if strings.Contains(call.Command, "uploads.example.test") {
		t.Error("command text contains signed upload URL")
	}
	if got := decodeBase64(t, call.Environment["MAESTRO_REQUIRED_CONTENT_B64"]); got != "Starting GPU MST dump" {
		t.Errorf("required content = %q", got)
	}
	if got := decodeBase64(t, call.Environment["MAESTRO_UPLOAD_HEADER_0_NAME_B64"]); got != "x-goog-if-generation-match" {
		t.Errorf("upload header name = %q", got)
	}
}

func TestUploadVerifiedGzipRejectsUnsafeOrUnverifiableArchives(t *testing.T) {
	t.Parallel()
	valid := UploadVerifiedGzipArgs{
		NodeID:          "node-1",
		SourceFile:      "/var/log/diagnostics/report.log.gz",
		ObjectPath:      "provider-repair/workflow/node/signature/report.log.gz",
		RequiredContent: "Starting GPU MST dump",
	}
	tests := []struct {
		name    string
		mutate  func(*UploadVerifiedGzipArgs)
		wantErr string
	}{
		{name: "non gzip source", mutate: func(args *UploadVerifiedGzipArgs) { args.SourceFile = "/var/log/report.txt" }, wantErr: "absolute .gz"},
		{name: "wrong object prefix", mutate: func(args *UploadVerifiedGzipArgs) { args.ObjectPath = "wfrun/report.log.gz" }, wantErr: "provider-repair"},
		{name: "missing content marker", mutate: func(args *UploadVerifiedGzipArgs) { args.RequiredContent = "" }, wantErr: "content marker"},
		{name: "oversized limit", mutate: func(args *UploadVerifiedGzipArgs) { args.MaxSizeBytes = maximumMaxGzipSizeBytes + 1 }, wantErr: "max size"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args := valid
			test.mutate(&args)
			module := &Module{command: &recordingCommandExecutor{}, objectstore: &fakeWritePresignedPostCreator{}}
			err := validateVerifiedGzipArgs(module, &args)
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("validateVerifiedGzipArgs() error = %v, want containing %q", err, test.wantErr)
			}
		})
	}
}
