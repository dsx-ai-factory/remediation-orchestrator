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
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func encodedEnvironment(values map[string]string) []string {
	environment := make([]string, 0, len(values))
	for name, value := range values {
		environment = append(environment, name+"="+base64.StdEncoding.EncodeToString([]byte(value)))
	}
	return environment
}

func TestUploadDirectoryScriptPreservesLiteralFieldsAndRegularFileLayout(t *testing.T) {
	t.Parallel()

	var (
		mu           sync.Mutex
		uploads      = make(map[string]string)
		fields       = make(map[string]string)
		uploadErrors []error
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			mu.Lock()
			uploadErrors = append(uploadErrors, err)
			mu.Unlock()
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			mu.Lock()
			uploadErrors = append(uploadErrors, err)
			mu.Unlock()
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer file.Close()
		content, err := io.ReadAll(file)
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			uploadErrors = append(uploadErrors, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		uploads[r.FormValue("key")] = string(content)
		fields["policy"] = r.FormValue("policy")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	directory := filepath.Join(t.TempDir(), "source\n\n")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	nestedDirectory := filepath.Join(directory, "nested dir")
	if err := os.Mkdir(nestedDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	fileName := ".diagnostics,part;one.txt"
	if err := os.WriteFile(filepath.Join(nestedDirectory, fileName), []byte("diagnostics"), 0o600); err != nil {
		t.Fatal(err)
	}
	secondNestedDirectory := filepath.Join(directory, "second", "deeper")
	if err := os.MkdirAll(secondNestedDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secondNestedDirectory, "report.txt"), []byte("report"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(directory, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	externalFile := filepath.Join(t.TempDir(), "external.txt")
	if err := os.WriteFile(externalFile, []byte("external"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(externalFile, filepath.Join(directory, "linked.txt")); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("bash", "-c", uploadDirectoryScript)
	cmd.Env = append(os.Environ(), encodedEnvironment(map[string]string{
		"MAESTRO_UPLOAD_DIRECTORY_B64":     directory,
		"MAESTRO_UPLOAD_FIELD_0_NAME_B64":  "policy",
		"MAESTRO_UPLOAD_FIELD_0_VALUE_B64": "signed $value `literal` 'quoted' with spaces\n\n",
		"MAESTRO_UPLOAD_PREFIX_B64":        "tenant/uploads/diagnostics",
		"MAESTRO_UPLOAD_URL_B64":           server.URL,
	})...)
	cmd.Env = append(cmd.Env, "MAESTRO_UPLOAD_FIELD_COUNT=1")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("upload command failed: %v\n%s", err, output)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(uploadErrors) > 0 {
		t.Fatalf("uploaded multipart form is invalid: %v", uploadErrors)
	}
	wantUploads := map[string]string{
		"tenant/uploads/diagnostics/nested dir/" + fileName:   "diagnostics",
		"tenant/uploads/diagnostics/second/deeper/report.txt": "report",
	}
	if !reflect.DeepEqual(uploads, wantUploads) {
		t.Errorf("uploaded files = %v, want %v", uploads, wantUploads)
	}
	if fields["policy"] != "signed $value `literal` 'quoted' with spaces\n\n" {
		t.Errorf("policy field = %q", fields["policy"])
	}
}

func TestUploadDirectoryScriptAttemptsEveryFileAndRetries(t *testing.T) {
	t.Parallel()

	var (
		mu       sync.Mutex
		attempts = make(map[string]int)
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.FormValue("key")
		mu.Lock()
		attempts[key]++
		mu.Unlock()
		if strings.HasSuffix(key, "/failure.txt") {
			http.Error(w, "rejected", http.StatusInternalServerError)
			return
		}
		if strings.HasSuffix(key, "/not-found.txt") {
			http.Error(w, "missing", http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	directory := t.TempDir()
	for _, name := range []string{"failure.txt", "not-found.txt", "success.txt"} {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	cmd := exec.Command("bash", "-c", uploadDirectoryScript)
	cmd.Env = append(os.Environ(), encodedEnvironment(map[string]string{
		"MAESTRO_UPLOAD_DIRECTORY_B64": directory,
		"MAESTRO_UPLOAD_PREFIX_B64":    "tenant/uploads/diagnostics",
		"MAESTRO_UPLOAD_URL_B64":       server.URL,
	})...)
	cmd.Env = append(cmd.Env, "MAESTRO_UPLOAD_FIELD_COUNT=0")
	if output, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("upload command succeeded, want failure\n%s", output)
	}

	mu.Lock()
	defer mu.Unlock()
	if attempts["tenant/uploads/diagnostics/failure.txt"] != 4 {
		t.Errorf("failure attempts = %d, want 4", attempts["tenant/uploads/diagnostics/failure.txt"])
	}
	if attempts["tenant/uploads/diagnostics/not-found.txt"] != 1 {
		t.Errorf("not-found attempts = %d, want 1", attempts["tenant/uploads/diagnostics/not-found.txt"])
	}
	if attempts["tenant/uploads/diagnostics/success.txt"] != 1 {
		t.Errorf("success attempts = %d, want 1", attempts["tenant/uploads/diagnostics/success.txt"])
	}
}

func TestUploadDirectoryScriptRetriesCompleteFileContent(t *testing.T) {
	t.Parallel()

	var (
		mu       sync.Mutex
		attempts int
		bodies   []string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file, _, err := r.FormFile("file")
		if err != nil {
			http.Error(w, "missing file", http.StatusBadRequest)
			return
		}
		defer file.Close()
		body, err := io.ReadAll(file)
		if err != nil {
			http.Error(w, "invalid file", http.StatusBadRequest)
			return
		}

		mu.Lock()
		attempts++
		attempt := attempts
		bodies = append(bodies, string(body))
		mu.Unlock()
		if attempt < 3 {
			http.Error(w, "retry", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "diagnostics.txt"), []byte("complete diagnostics"), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("bash", "-c", uploadDirectoryScript)
	cmd.Env = append(os.Environ(), encodedEnvironment(map[string]string{
		"MAESTRO_UPLOAD_DIRECTORY_B64": directory,
		"MAESTRO_UPLOAD_PREFIX_B64":    "uploads",
		"MAESTRO_UPLOAD_URL_B64":       server.URL,
	})...)
	cmd.Env = append(cmd.Env, "MAESTRO_UPLOAD_FIELD_COUNT=0")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("upload command failed: %v\n%s", err, output)
	}

	mu.Lock()
	defer mu.Unlock()
	if attempts != 3 {
		t.Fatalf("upload attempts = %d, want 3", attempts)
	}
	for i, body := range bodies {
		if body != "complete diagnostics" {
			t.Errorf("attempt %d body = %q, want complete file content", i+1, body)
		}
	}
}

func TestUploadDirectoryScriptStreamsFileThroughDescriptor(t *testing.T) {
	t.Parallel()

	binDirectory := t.TempDir()
	capturePath := filepath.Join(t.TempDir(), "curl-invocation")
	fakeCurl := `#!/bin/bash
set -euo pipefail
if [[ "${1:-}" != "--disable" ]]; then
	exit 90
fi
found_file_form=0
for argument in "$@"; do
	if [[ "$argument" == "file=@/proc/self/fd/3;filename=payload" || "$argument" == "file=@/dev/fd/3;filename=payload" ]]; then
		found_file_form=1
	fi
done
if [[ "$found_file_form" != "1" ]]; then
	exit 91
fi
if [[ "$(cat <&3)" != "complete diagnostics" ]]; then
	exit 92
fi
if [[ -n "$(cat)" ]]; then
	exit 93
fi
printf 'streamed\n' >"$CURL_CAPTURE_PATH"
`
	if err := os.WriteFile(filepath.Join(binDirectory, "curl"), []byte(fakeCurl), 0o700); err != nil {
		t.Fatal(err)
	}

	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "diagnostics.txt"), []byte("complete diagnostics"), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("bash", "-c", uploadDirectoryScript)
	cmd.Env = encodedEnvironment(map[string]string{
		"MAESTRO_UPLOAD_DIRECTORY_B64": directory,
		"MAESTRO_UPLOAD_PREFIX_B64":    "uploads",
		"MAESTRO_UPLOAD_URL_B64":       "https://unused.example.test",
	})
	cmd.Env = append(cmd.Env,
		"CURL_CAPTURE_PATH="+capturePath,
		"MAESTRO_UPLOAD_FIELD_COUNT=0",
		"PATH="+binDirectory+":"+os.Getenv("PATH"),
	)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("upload command failed: %v\n%s", err, output)
	}
	if captured, err := os.ReadFile(capturePath); err != nil || string(captured) != "streamed\n" {
		t.Fatalf("curl capture = %q, %v", captured, err)
	}
}

func TestUploadDirectoryScriptAcceptsEmptyDirectory(t *testing.T) {
	t.Parallel()

	cmd := exec.Command("bash", "-c", uploadDirectoryScript)
	cmd.Env = append(os.Environ(), encodedEnvironment(map[string]string{
		"MAESTRO_UPLOAD_DIRECTORY_B64": t.TempDir(),
		"MAESTRO_UPLOAD_PREFIX_B64":    "uploads",
		"MAESTRO_UPLOAD_URL_B64":       "https://unused.example.test",
	})...)
	cmd.Env = append(cmd.Env, "MAESTRO_UPLOAD_FIELD_COUNT=0")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("empty-directory upload failed: %v\n%s", err, output)
	}
}

func TestUploadDirectoryScriptRejectsNonDirectorySource(t *testing.T) {
	t.Parallel()

	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requestCount++
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	file := filepath.Join(t.TempDir(), "diagnostics.txt")
	if err := os.WriteFile(file, []byte("diagnostics"), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("bash", "-c", uploadDirectoryScript)
	cmd.Env = append(os.Environ(), encodedEnvironment(map[string]string{
		"MAESTRO_UPLOAD_DIRECTORY_B64": file,
		"MAESTRO_UPLOAD_PREFIX_B64":    "uploads",
		"MAESTRO_UPLOAD_URL_B64":       server.URL,
	})...)
	cmd.Env = append(cmd.Env, "MAESTRO_UPLOAD_FIELD_COUNT=0")
	if output, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("non-directory upload succeeded, want failure\n%s", output)
	}
	if requestCount != 0 {
		t.Fatalf("upload request count = %d, want 0", requestCount)
	}
}

func TestClearUploadedDirectoryScriptRemovesAllChildren(t *testing.T) {
	t.Parallel()

	directory := filepath.Join(t.TempDir(), "source\n\n")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"visible", ".hidden"} {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", "-c", clearUploadedDirectoryScript)
	cmd.Env = append(os.Environ(), encodedEnvironment(map[string]string{
		"MAESTRO_UPLOAD_DIRECTORY_B64": directory,
	})...)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("clear command failed: %v\n%s", err, output)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatalf("ReadDir(): %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("directory entries after clear = %v, want none", entries)
	}
	if _, err := os.Stat(directory); err != nil {
		t.Errorf("source directory was removed: %v", err)
	}
}

func TestSourceSymlinkIsRejectedByUploadAndClear(t *testing.T) {
	t.Parallel()

	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requestCount++
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	targetDirectory := filepath.Join(t.TempDir(), "target")
	if err := os.Mkdir(targetDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(targetDirectory, "diagnostics.txt")
	if err := os.WriteFile(targetFile, []byte("diagnostics"), 0o600); err != nil {
		t.Fatal(err)
	}
	sourceLink := filepath.Join(t.TempDir(), "source")
	if err := os.Symlink(targetDirectory, sourceLink); err != nil {
		t.Fatal(err)
	}

	uploadCommand := exec.Command("bash", "-c", uploadDirectoryScript)
	uploadCommand.Env = append(os.Environ(), encodedEnvironment(map[string]string{
		"MAESTRO_UPLOAD_DIRECTORY_B64": sourceLink,
		"MAESTRO_UPLOAD_PREFIX_B64":    "uploads",
		"MAESTRO_UPLOAD_URL_B64":       server.URL,
	})...)
	uploadCommand.Env = append(uploadCommand.Env, "MAESTRO_UPLOAD_FIELD_COUNT=0")
	if output, err := uploadCommand.CombinedOutput(); err == nil {
		t.Fatalf("source-symlink upload succeeded, want failure\n%s", output)
	}
	if requestCount != 0 {
		t.Fatalf("upload request count = %d, want 0", requestCount)
	}

	cmd := exec.Command("bash", "-c", clearUploadedDirectoryScript)
	cmd.Env = append(os.Environ(), encodedEnvironment(map[string]string{
		"MAESTRO_UPLOAD_DIRECTORY_B64": sourceLink,
	})...)
	if output, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("source-symlink clear succeeded, want failure\n%s", output)
	}
	if _, err := os.Stat(targetFile); err != nil {
		t.Fatalf("source symlink target was modified: %v", err)
	}
}

func TestClearUploadedDirectoryScriptRejectsTopLevelDirectory(t *testing.T) {
	t.Parallel()

	for _, directory := range []string{"/unsafe", "/tmp/", "//tmp", "/tmp/.", "/tmp/.."} {
		t.Run(directory, func(t *testing.T) {
			binDirectory := t.TempDir()
			findMarker := filepath.Join(t.TempDir(), "find-called")
			fakeFind := filepath.Join(binDirectory, "find")
			if err := os.WriteFile(fakeFind, []byte("#!/bin/sh\ntouch \"$FIND_MARKER\"\nexit 0\n"), 0o700); err != nil {
				t.Fatal(err)
			}

			cmd := exec.Command("bash", "-c", clearUploadedDirectoryScript)
			cmd.Env = append(os.Environ(), encodedEnvironment(map[string]string{
				"MAESTRO_UPLOAD_DIRECTORY_B64": directory,
			})...)
			cmd.Env = append(cmd.Env, "FIND_MARKER="+findMarker, "PATH="+binDirectory+":"+os.Getenv("PATH"))
			if output, err := cmd.CombinedOutput(); err == nil {
				t.Fatalf("top-level clear succeeded, want failure\n%s", output)
			}
			if _, err := os.Stat(findMarker); !os.IsNotExist(err) {
				t.Fatalf("find was invoked for unsafe clear target: %v", err)
			}
		})
	}
}
