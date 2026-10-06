// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package enroot

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/filetransfer"
)

func TestRunAppliesUploadCleanupPolicy(t *testing.T) {
	tests := []struct {
		name         string
		uploadErr    error
		wantMessage  string
		wantCommands int
	}{
		{name: "cleans after upload", wantCommands: 2},
		{name: "retains after upload failure", uploadErr: errors.New("temporary upload failure"), wantMessage: "container log upload failed", wantCommands: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			executor := &recordingCommandExecutor{results: []*command.ExecuteCommandResult{
				{Stdout: statusPrefix + "complete:ok:0\n"},
				{ExitCode: 0},
			}}
			uploader := &recordingDirectoryUploader{err: test.uploadErr}
			request := validRunRequest()
			request.Command = []string{"/bin/check", "literal argument"}
			request.LogUploadPrefix = "runs/example/logs"
			result, err := runTestWorkflow(t, mustNewTestModule(t, executor, uploader), request, nil)
			if err != nil {
				t.Fatalf("Run() workflow error = %v", err)
			}
			if result.Result != ResultPass || result.Category != CategorySuccess || len(result.Attempts) != 1 || result.Attempts[0].Number != 1 {
				t.Fatalf("Run() result = %#v, want one PASS/success attempt", result)
			}
			if !result.LogUpload.Attempted || result.LogUpload.Message != test.wantMessage || len(uploader.requests) != 1 {
				t.Fatalf("Run() upload = %#v, requests = %d", result.LogUpload, len(uploader.requests))
			}
			if uploader.requests[0].Prefix != request.LogUploadPrefix {
				t.Fatalf("UploadDirectory().Prefix = %q, want %q", uploader.requests[0].Prefix, request.LogUploadPrefix)
			}
			if len(executor.commands) != test.wantCommands {
				t.Fatalf("ExecuteCommand() calls = %d, want %d", len(executor.commands), test.wantCommands)
			}
		})
	}
}

func TestRunReportsLogUploadWithoutFiletransferAfterExecution(t *testing.T) {
	executor := &recordingCommandExecutor{results: []*command.ExecuteCommandResult{{
		Stdout: statusPrefix + "complete:ok:0\n",
	}}}
	request := validRunRequest()
	request.LogUploadPrefix = "runs/example/logs"
	logger := &recordingWorkflowLogger{}
	result, err := runTestWorkflow(t, mustNewTestModule(t, executor, (*filetransfer.Module)(nil)), request, logger)
	if err != nil {
		t.Fatalf("Run() workflow error = %v", err)
	}
	if result.Result != ResultPass || !result.LogUpload.Attempted || result.LogUpload.Message != "filetransfer module is not configured" {
		t.Fatalf("Run() result = %#v, want PASS with missing-filetransfer upload warning", result)
	}
	if len(executor.commands) != 1 {
		t.Fatalf("ExecuteCommand() calls = %d, want execution without cleanup", len(executor.commands))
	}
	if len(logger.warnings) != 1 || logger.warnings[0].message != "Container logs were not uploaded" {
		t.Fatalf("workflow warnings = %#v, want one upload warning", logger.warnings)
	}
}

func TestRunPreparesRootOutputBeforeUpload(t *testing.T) {
	executor := &recordingCommandExecutor{results: []*command.ExecuteCommandResult{
		{Stdout: statusPrefix + "complete:ok:0\n"},
		{ExitCode: 0},
		{ExitCode: 0},
	}}
	uploader := &recordingDirectoryUploader{}
	request := validRunRequest()
	request.RunAsRoot = true
	request.LogUploadPrefix = "runs/example/logs"
	result, err := runTestWorkflow(t, mustNewTestModule(t, executor, uploader), request, nil)
	if err != nil {
		t.Fatalf("Run() workflow error = %v", err)
	}
	if result.LogUpload.Message != "" || len(uploader.requests) != 1 {
		t.Fatalf("Run() upload = %#v, requests = %d", result.LogUpload, len(uploader.requests))
	}
	if len(executor.commands) != 3 || executor.commands[1].Environment["MAESTRO_CONTAINER_LOG_DIRECTORY"] == "" {
		t.Fatalf("ExecuteCommand() calls = %#v, want attempt, root-output handoff, cleanup", executor.commands)
	}
}

func TestRunRetainsRootOutputWhenUploadHandoffFails(t *testing.T) {
	executor := &recordingCommandExecutor{results: []*command.ExecuteCommandResult{
		{Stdout: statusPrefix + "complete:ok:0\n"},
		{ExitCode: 73},
	}}
	uploader := &recordingDirectoryUploader{}
	request := validRunRequest()
	request.RunAsRoot = true
	request.LogUploadPrefix = "runs/example/logs"
	result, err := runTestWorkflow(t, mustNewTestModule(t, executor, uploader), request, nil)
	if err != nil {
		t.Fatalf("Run() workflow error = %v", err)
	}
	if result.Result != ResultPass || !result.LogUpload.Attempted || result.LogUpload.Message != "container log preparation failed" {
		t.Fatalf("Run() result = %#v, want PASS with retained log-preparation warning", result)
	}
	if len(uploader.requests) != 0 || len(executor.commands) != 2 {
		t.Fatalf("upload requests = %d, commands = %d, want retained logs without upload or cleanup", len(uploader.requests), len(executor.commands))
	}
}

func TestUploadHandoffScriptMakesRootOutputReadableWithoutFollowingLinks(t *testing.T) {
	root := t.TempDir()
	binDirectory := filepath.Join(root, "bin")
	if err := os.Mkdir(binDirectory, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestExecutable(t, binDirectory, "timeout", passthroughTimeoutScript)
	writeTestExecutable(t, binDirectory, "mountpoint", "#!/bin/bash\nexit 1\n")
	writeTestExecutable(t, binDirectory, "sudo", `#!/bin/bash
set -euo pipefail
printf 'SUDO' >>"$FAKE_ENROOT_CAPTURE"
for argument in "$@"; do printf '\t%s' "$argument" >>"$FAKE_ENROOT_CAPTURE"; done
printf '\n' >>"$FAKE_ENROOT_CAPTURE"
while [[ "${1:-}" == --* ]]; do shift; done
exec "$@"
`)

	runDirectory := filepath.Join(root, "run-0123456789abcdef")
	logDirectory := filepath.Join(runDirectory, "logs")
	nestedDirectory := filepath.Join(logDirectory, "attempt-1", "container", "nested")
	if err := os.MkdirAll(nestedDirectory, 0o755); err != nil {
		t.Fatal(err)
	}
	rootOutput := filepath.Join(nestedDirectory, "root.log")
	if err := os.WriteFile(rootOutput, []byte("root output"), 0o600); err != nil {
		t.Fatal(err)
	}
	externalTarget := filepath.Join(root, "external.log")
	if err := os.WriteFile(externalTarget, []byte("external"), 0o000); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(externalTarget, filepath.Join(nestedDirectory, "external-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(rootOutput, 0o000); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(nestedDirectory, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(nestedDirectory, 0o700)
		_ = os.Chmod(rootOutput, 0o600)
		_ = os.Chmod(externalTarget, 0o600)
	})

	paths := runPaths{identifier: "0123456789abcdef", logDirectory: logDirectory}
	args := uploadHandoffCommandArgs("node-1", paths)
	capturePath := filepath.Join(root, "sudo-calls")
	command := exec.Command("bash", "-c", args.Command)
	command.Env = append(os.Environ(), "PATH="+binDirectory+":/usr/sbin:/usr/bin:/bin:"+os.Getenv("PATH"), "FAKE_ENROOT_CAPTURE="+capturePath)
	for name, value := range args.Environment {
		command.Env = append(command.Env, name+"="+value)
	}
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("upload handoff script error = %v\n%s", err, output)
	}

	fileInfo, err := os.Stat(rootOutput)
	if err != nil {
		t.Fatal(err)
	}
	directoryInfo, err := os.Stat(nestedDirectory)
	if err != nil {
		t.Fatal(err)
	}
	targetInfo, err := os.Stat(externalTarget)
	if err != nil {
		t.Fatal(err)
	}
	if fileInfo.Mode().Perm()&0o400 == 0 || directoryInfo.Mode().Perm()&0o500 != 0o500 {
		t.Fatalf("handed-off modes = file %o, directory %o", fileInfo.Mode().Perm(), directoryInfo.Mode().Perm())
	}
	if targetInfo.Mode().Perm() != 0 {
		t.Fatalf("symlink target mode = %o, want unchanged", targetInfo.Mode().Perm())
	}
	captured, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(captured), "SUDO\t--non-interactive\tbash\t-c") {
		t.Fatalf("privileged handoff call = %q", captured)
	}
}

func TestUploadHandoffScriptRejectsHardlinkedFiles(t *testing.T) {
	root := t.TempDir()
	binDirectory := filepath.Join(root, "bin")
	if err := os.Mkdir(binDirectory, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestExecutable(t, binDirectory, "timeout", passthroughTimeoutScript)
	writeTestExecutable(t, binDirectory, "mountpoint", "#!/bin/bash\nexit 1\n")
	writeTestExecutable(t, binDirectory, "sudo", "#!/bin/bash\nset -euo pipefail\nwhile [[ \"${1:-}\" == --* ]]; do shift; done\nexec \"$@\"\n")

	runDirectory := filepath.Join(root, "run-0123456789abcdef")
	logDirectory := filepath.Join(runDirectory, "logs")
	if err := os.MkdirAll(logDirectory, 0o755); err != nil {
		t.Fatal(err)
	}
	externalTarget := filepath.Join(root, "external.log")
	if err := os.WriteFile(externalTarget, []byte("external"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(externalTarget, filepath.Join(logDirectory, "linked.log")); err != nil {
		t.Fatal(err)
	}

	paths := runPaths{identifier: "0123456789abcdef", logDirectory: logDirectory}
	args := uploadHandoffCommandArgs("node-1", paths)
	command := exec.Command("bash", "-c", args.Command)
	command.Env = append(os.Environ(), "PATH="+binDirectory+":/usr/sbin:/usr/bin:/bin:"+os.Getenv("PATH"))
	for name, value := range args.Environment {
		command.Env = append(command.Env, name+"="+value)
	}
	output, err := command.CombinedOutput()
	exitErr, ok := err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 73 {
		t.Fatalf("upload handoff hardlink error = %v, output = %s, want exit 73", err, output)
	}
	targetInfo, err := os.Stat(externalTarget)
	if err != nil {
		t.Fatal(err)
	}
	if targetInfo.Mode().Perm() != 0o600 {
		t.Fatalf("hardlink target mode = %o, want unchanged", targetInfo.Mode().Perm())
	}
}

func TestUploadHandoffScriptRevalidatesAfterPrivilegeBoundary(t *testing.T) {
	root := t.TempDir()
	binDirectory := filepath.Join(root, "bin")
	if err := os.Mkdir(binDirectory, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestExecutable(t, binDirectory, "timeout", passthroughTimeoutScript)
	writeTestExecutable(t, binDirectory, "mountpoint", "#!/bin/bash\nexit 1\n")
	writeTestExecutable(t, binDirectory, "sudo", `#!/bin/bash
set -euo pipefail
rm -rf -- "$FAKE_LOG_DIRECTORY"
ln -s "$FAKE_EXTERNAL_DIRECTORY" "$FAKE_LOG_DIRECTORY"
while [[ "${1:-}" == --* ]]; do shift; done
exec "$@"
`)

	runDirectory := filepath.Join(root, "run-0123456789abcdef")
	logDirectory := filepath.Join(runDirectory, "logs")
	if err := os.MkdirAll(logDirectory, 0o755); err != nil {
		t.Fatal(err)
	}
	externalDirectory := filepath.Join(root, "external")
	if err := os.Mkdir(externalDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	externalFile := filepath.Join(externalDirectory, "external.log")
	if err := os.WriteFile(externalFile, []byte("external"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(externalFile, 0o600) })

	paths := runPaths{identifier: "0123456789abcdef", logDirectory: logDirectory}
	args := uploadHandoffCommandArgs("node-1", paths)
	command := exec.Command("bash", "-c", args.Command)
	command.Env = append(os.Environ(),
		"PATH="+binDirectory+":/usr/sbin:/usr/bin:/bin:"+os.Getenv("PATH"),
		"FAKE_LOG_DIRECTORY="+logDirectory,
		"FAKE_EXTERNAL_DIRECTORY="+externalDirectory,
	)
	for name, value := range args.Environment {
		command.Env = append(command.Env, name+"="+value)
	}
	output, err := command.CombinedOutput()
	exitErr, ok := err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 73 {
		t.Fatalf("upload handoff replacement error = %v, output = %s, want exit 73", err, output)
	}
	targetInfo, err := os.Stat(externalFile)
	if err != nil {
		t.Fatal(err)
	}
	if targetInfo.Mode().Perm() != 0 {
		t.Fatalf("replacement target mode = %o, want unchanged", targetInfo.Mode().Perm())
	}
}
