// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package sshexec

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/sshdockersim"

	"github.com/neilotoole/slogt"
)

func setupContainerExecutor(t *testing.T, opts ...sshdockersim.Option) *Executor {
	logger := slogt.New(t)

	opts = append([]sshdockersim.Option{
		sshdockersim.WithUsername("executive"),
		sshdockersim.WithGroupName("c-suite"),
		sshdockersim.WithContainers("target"),
	}, opts...)
	sim, err := sshdockersim.NewSSHDockerSimulator(opts...)
	if err != nil {
		t.Fatalf("Failed to create SSH simulator: %v", err)
	}
	err = sim.Start(t)
	if err != nil {
		t.Fatalf("Failed to start SSH simulator: %v", err)
	}
	logger.Info("SSH simulator started", "sim", sim)

	client, err := ssh.Dial("tcp", sim.GetContainerAddress("target"), &ssh.ClientConfig{
		User: sim.Username,
		Auth: []ssh.AuthMethod{
			ssh.Password(sim.Password),
		},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatalf("Failed to create SSH client: %v", err)
	}
	if client == nil {
		t.Fatal("SSH client should not be nil")
	}

	return &Executor{
		Logger: logger,
		Client: client,
	}
}

func TestExecSuccessCases(t *testing.T) {
	t.Parallel()

	executor := setupContainerExecutor(t)

	// Check that by default, any new files from the user are created with a
	// different group, and with 644 permissions, to ensure that through
	// ExecuteIdempotently(), the group and permissions of new files are
	// coerced properly.
	result, err := executor.ExecuteDirectly(t.Context(), "touch /tmp/test-default-file; stat -c '%U:%G:%a' /tmp/test-default-file")
	if err != nil {
		t.Fatalf("Failed to test default file creation: %v", err)
	}
	if got := strings.TrimSpace(result.Stdout); got != "executive:executive:644" {
		t.Errorf("Expected file to be created with group 'executive' and permissions 644, got %q", got)
	}

	tests := []struct {
		name           string
		command        string
		env            map[string]string
		expectedResult Result
		expectRetry    bool
	}{
		{
			name:    "basic command",
			command: `true`,
			expectedResult: Result{
				ExitCode: 0,
			},
		},
		{
			name:    "basic command with exit code 1",
			command: `false`,
			expectedResult: Result{
				ExitCode: 1,
			},
		},
		{
			name:    "arbitrary exit 12",
			command: `exit 12`,
			expectedResult: Result{
				ExitCode: 12,
			},
		},
		{
			name:    "arbitrary exit 123",
			command: `exit 123`,
			expectedResult: Result{
				ExitCode: 123,
			},
		},
		{
			name:    "arbitrary exit 1234",
			command: `exit 1234`,
			expectedResult: Result{
				ExitCode: 210, // 1234 % 256
			},
		},
		{
			name:    "command with environment variables",
			command: `echo $TEST_ENV`,
			env: map[string]string{
				"TEST_ENV": "test",
			},
			expectedResult: Result{
				ExitCode: 0,
				Stdout:   "test",
			},
		},
		{
			name:    "command with more environment variables",
			command: `echo "VAR1=$VAR1 VAR2=${VAR2}"`,
			env: map[string]string{
				"VAR1": "foo",
				"VAR2": "bar",
			},
			expectedResult: Result{
				ExitCode: 0,
				Stdout:   "VAR1=foo VAR2=bar",
			},
		},
		{
			name:    "command with more environment variables",
			command: `echo "VAR1=$VAR1 VAR2=${VAR2}"`,
			env: map[string]string{
				"VAR2": "bar",
			},
			expectedResult: Result{
				ExitCode: 0,
				Stdout:   "VAR1= VAR2=bar",
			},
		},
		{
			name:    "command with inline environment variables",
			command: `VAR1='inner' bash -c 'echo $VAR1'; echo "$VAR1"`,
			env: map[string]string{
				"VAR1": "outer",
			},
			expectedResult: Result{
				ExitCode: 0,
				Stdout:   "inner\nouter",
			},
		},
		{
			name:    "write to file",
			command: `echo 'hello' > /home/executive/test.txt`,
			expectedResult: Result{
				ExitCode: 0,
			},
		},
		{
			name:    "correct file permissions and group",
			command: `stat -c '%U:%G:%a' /home/executive/test.txt`,
			expectedResult: Result{
				ExitCode: 0,
				Stdout:   "executive:c-suite:664",
			},
		},
		{
			name:    "read that file",
			command: `cat /home/executive/test.txt`,
			expectedResult: Result{
				ExitCode: 0,
				Stdout:   "hello",
			},
		},
		{
			name:    "multiple commands",
			command: `echo 'hello'; echo 'world'`,
			expectedResult: Result{
				ExitCode: 0,
				Stdout:   "hello\nworld",
			},
		},
		{
			name:    "multiple commands with non-zero exit",
			command: `echo 'hello'; false`,
			expectedResult: Result{
				ExitCode: 1,
				Stdout:   "hello",
			},
		},
		{
			name:    "non-zero then zero",
			command: `false; true`,
			expectedResult: Result{
				ExitCode: 0,
			},
		},
		{
			name:    "print to stderr",
			command: `echo 'hey' >&2`,
			expectedResult: Result{
				ExitCode: 0,
				Stderr:   "hey",
			},
		},
		{
			name:    "print to stdout and stderr",
			command: `echo 'hello'; echo 'world' >&2`,
			expectedResult: Result{
				ExitCode: 0,
				Stdout:   "hello",
				Stderr:   "world",
			},
		},
		{
			name:    "basic pipeline",
			command: `echo 'hello' | cat`,
			expectedResult: Result{
				ExitCode: 0,
				Stdout:   "hello",
			},
		},
		{
			name:    "another pipeline",
			command: `for i in {1..15}; do echo $i; done | sort | tr '\n' ' '`,
			expectedResult: Result{
				ExitCode: 0,
				Stdout:   "1 10 11 12 13 14 15 2 3 4 5 6 7 8 9",
			},
		},
		{
			name: "with heredoc",
			command: `
cat <<EOF | wc -l
meow
meow
meow
EOF
`,
			expectedResult: Result{
				ExitCode: 0,
				Stdout:   "3",
			},
		},
		{
			name: "longer command",
			command: `
for i in {1..3}; do
	echo $i
	sleep 1
done`,
			expectedResult: Result{
				ExitCode: 0,
				Stdout:   "1\n2\n3",
			},
			expectRetry: true,
		},
		{
			name: "longer command with failure",
			command: `
for i in {1..10}; do
	if [[ $i -ge 2 ]]; then
		exit 1
	fi
	sleep 1
done`,
			expectedResult: Result{
				ExitCode: 1,
			},
			expectRetry: true,
		},
	}

	for idx, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := Config{
				ManagementDirectory: fmt.Sprintf("/tmp/test-mgmt-%d", idx),
				GroupName:           "c-suite",
				Command:             tt.command,
				Env:                 tt.env,
				InitialWaitSeconds:  1,
			}
			for range 5 { // Don't test commands that last more than 5 seconds.
				result, err = executor.ExecuteIdempotently(t.Context(), config)
				if err == nil {
					break
				} else if errors.Is(err, ErrCommandStillRunning) {
					if tt.expectRetry {
						t.Logf("Command is still running, retrying")
						time.Sleep(1 * time.Second)
					} else {
						t.Fatalf("Command is still running, but we didn't expect a retry")
					}
					t.Logf("Command is still running")
					time.Sleep(1 * time.Second)
				} else {
					t.Fatalf("Unexpected error: %v", err)
				}
			}

			if result == nil {
				t.Fatal("Result should be non-nil")
			}
			if result.ExitCode != tt.expectedResult.ExitCode {
				t.Errorf("Expected exit code %d, got %d", tt.expectedResult.ExitCode, result.ExitCode)
			}
			if got := strings.TrimSpace(result.Stdout); got != strings.TrimSpace(tt.expectedResult.Stdout) {
				t.Errorf("Expected stdout %q, got %q", tt.expectedResult.Stdout, got)
			}
			if got := strings.TrimSpace(result.Stderr); got != strings.TrimSpace(tt.expectedResult.Stderr) {
				t.Errorf("Expected stderr %q, got %q", tt.expectedResult.Stderr, got)
			}
		})
	}
}

func TestExecEnvironmentValuesAreLiteral(t *testing.T) {
	markerPath := filepath.Join(t.TempDir(), "ssh-env-literal-marker")
	valueDirectory := t.TempDir()
	values := map[string]string{
		"DOLLAR":   "$HOME ${UNSET_VALUE}",
		"COMMAND":  "$(touch " + markerPath + ")",
		"BACKTICK": "`touch " + markerPath + "`",
		"SINGLE":   "single'quote",
		"DOUBLE":   `double"quote`,
		"NEWLINE":  "first line\nsecond line\n",
		"SECRET":   "{secret:placeholder_name}",
	}

	body := renderLaunchCommandBody(t, bashTemplateData{
		ManagementDirectory: "/tmp/test-env-literal-values",
		GroupName:           "c-suite",
		Command: fmt.Sprintf(`
for name in DOLLAR COMMAND BACKTICK SINGLE DOUBLE NEWLINE SECRET; do
	printf '%%s' "${!name}" > %q/"$name"
done
test "$#" -eq 0
`, valueDirectory),
		Env: mustPrepareBashEnvironment(t, values),
	})
	command := exec.CommandContext(t.Context(), "bash", "-s")
	command.Stdin = strings.NewReader(body)
	if err := command.Run(); err != nil {
		t.Fatalf("rendered environment command failed: %v", err)
	}

	if _, err := os.Stat(markerPath); err == nil {
		t.Fatal("environment value executed while launching the command")
	} else if !os.IsNotExist(err) {
		t.Fatalf("failed to check marker: %v", err)
	}

	for _, name := range []string{"DOLLAR", "COMMAND", "BACKTICK", "SINGLE", "DOUBLE", "NEWLINE", "SECRET"} {
		got, err := os.ReadFile(filepath.Join(valueDirectory, name))
		if err != nil {
			t.Fatalf("failed to read preserved environment value %q: %v", name, err)
		}
		if !bytes.Equal(got, []byte(values[name])) {
			t.Errorf("environment value %q was not preserved exactly", name)
		}
	}
}

func TestExecEnvironmentValueCannotTerminateOuterHeredoc(t *testing.T) {
	markerPath := filepath.Join(t.TempDir(), "ssh-outer-heredoc-marker")
	body := renderLaunchCommandBody(t, bashTemplateData{
		Command: "true",
		Env: mustPrepareBashEnvironment(t, map[string]string{
			"ESCAPE": "before\nINLINED_COMMAND_BODY\ntouch " + markerPath + "\n#",
		}),
	})

	outerScript := "bash -s <<'INLINED_COMMAND_BODY'\n" + body + "\nINLINED_COMMAND_BODY\n"
	command := exec.CommandContext(t.Context(), "bash", "-s")
	command.Stdin = strings.NewReader(outerScript)
	err := command.Run()
	if _, statErr := os.Stat(markerPath); statErr == nil {
		t.Fatal("environment value terminated the outer heredoc and executed")
	} else if !os.IsNotExist(statErr) {
		t.Fatalf("failed to check marker: %v", statErr)
	}
	if err != nil {
		t.Fatalf("outer heredoc execution failed: %v", err)
	}
}

func TestExecDecodesAllEnvironmentValuesBeforeExporting(t *testing.T) {
	body := renderLaunchCommandBody(t, bashTemplateData{
		Command: `printf '%s|%s' "$ZED" "$_maestro_environment_decoded"`,
		Env: mustPrepareBashEnvironment(t, map[string]string{
			"PATH":                         "/nonexistent",
			"ZED":                          "preserved",
			"_maestro_environment_decoded": "caller-value",
		}),
	})

	command := exec.CommandContext(t.Context(), "bash", "-s")
	command.Stdin = strings.NewReader(body)
	output, err := command.Output()
	if err != nil {
		t.Fatalf("rendered environment command failed: %v", err)
	}
	if got := string(output); got != "preserved|caller-value" {
		t.Errorf("decoded environment = %q, want preserved caller values", got)
	}
}

func TestExecDecoderFailureAbortsBeforeUserCommand(t *testing.T) {
	markerPath := filepath.Join(t.TempDir(), "ssh-decoder-failure-marker")
	const sensitiveValue = "resolved-sensitive-value"
	body := renderLaunchCommandBody(t, bashTemplateData{
		Command: "printf x > " + markerPath,
		Env: mustPrepareBashEnvironment(t, map[string]string{
			"VALUE": sensitiveValue,
		}),
	})

	command := exec.CommandContext(t.Context(), "bash", "-s")
	command.Stdin = strings.NewReader(body)
	command.Env = []string{"PATH=" + t.TempDir()}
	var stderr strings.Builder
	command.Stderr = &stderr
	err := command.Run()
	if _, statErr := os.Stat(markerPath); statErr == nil {
		t.Fatal("user command ran after environment decoder failure")
	} else if !os.IsNotExist(statErr) {
		t.Fatalf("failed to check marker: %v", statErr)
	}
	if err == nil {
		t.Fatal("rendered environment command succeeded after decoder failure")
	}
	if !strings.Contains(stderr.String(), "failed to decode command environment") {
		t.Error("decoder failure did not produce the neutral environment error")
	}
	if strings.Contains(stderr.String(), sensitiveValue) {
		t.Error("decoder failure included the environment value")
	}
}

func TestPrepareBashEnvironmentRejectsInvalidNameWithoutValue(t *testing.T) {
	const sensitiveValue = "resolved-secret-value"
	_, err := prepareBashEnvironment(map[string]string{"INVALID-NAME": sensitiveValue})
	if err == nil {
		t.Fatal("prepareBashEnvironment() error = nil, want invalid-name error")
	}
	if !strings.Contains(err.Error(), `invalid environment variable name "INVALID-NAME"`) {
		t.Errorf("prepareBashEnvironment() error = %q, want invalid key", err)
	}
	if strings.Contains(err.Error(), sensitiveValue) {
		t.Error("prepareBashEnvironment() error included the environment value")
	}
}

func TestExecRejectsNULWithoutStartingExecutorOrLeakingValue(t *testing.T) {
	values := map[string]string{
		"ZED":   "A\x00B",
		"ALPHA": "C\x00D",
	}
	executor := &Executor{}
	_, err := executor.ExecuteIdempotently(t.Context(), Config{
		ManagementDirectory: "/tmp/test-nul-environment-value",
		GroupName:           "c-suite",
		Command:             "true",
		Env:                 values,
	})
	if err == nil {
		t.Fatal("ExecuteIdempotently() error = nil, want NUL-value error")
	}
	if !errors.Is(err, ErrInvalidConfiguration) {
		t.Errorf("ExecuteIdempotently() error = %v, want invalid configuration", err)
	}
	causes, ok := err.(interface{ Unwrap() []error })
	if !ok {
		t.Fatalf("ExecuteIdempotently() error = %v, want configuration and encoding causes", err)
	}
	if got := len(causes.Unwrap()); got != 2 {
		t.Fatalf("ExecuteIdempotently() error has %d causes, want 2", got)
	}
	if !strings.Contains(err.Error(), `environment variable "ALPHA" contains NUL`) {
		t.Errorf("ExecuteIdempotently() error = %q, want NUL error naming only the key", err)
	}
	for _, value := range values {
		if strings.Contains(err.Error(), value) {
			t.Error("ExecuteIdempotently() error included an environment value")
		}
	}
}

func TestRejectCommandHeredocEscapeBeforeSSH(t *testing.T) {
	for _, command := range []string{
		"scontrol update reason=\"before\nINLINED_COMMAND_BODY\nprintf injected\n#\"",
		"scontrol update 'nodename=before\nINLINED_COMMAND_BODY\nprintf injected\n#'",
		"INLINED_COMMAND_BODY\nprintf injected",
		"printf before\nINLINED_COMMAND_BODY",
		"printf before\nINLINED_COMMAND_\x00BODY\nprintf injected",
		"printf 'sensitive\x00command'",
	} {
		t.Run(command, func(t *testing.T) {
			executor := &Executor{}
			_, err := executor.ExecuteIdempotently(t.Context(), Config{
				ManagementDirectory: "/tmp/test-command-heredoc",
				Command:             command,
			})
			if !errors.Is(err, ErrInvalidConfiguration) ||
				(!strings.Contains(err.Error(), "heredoc delimiter") && !strings.Contains(err.Error(), "command contains NUL")) {
				t.Fatalf("ExecuteIdempotently() error = %v, want command rejected before SSH validation", err)
			}
			if strings.Contains(err.Error(), command) {
				t.Error("invalid-command error disclosed the command")
			}
		})
	}
}

func TestLaunchCommandAllowsNonTerminatingMultilineArguments(t *testing.T) {
	for _, command := range []string{
		"scontrol update reason=\"first\nsecond\rline\"",
		"printf '%s' INLINED_COMMAND_BODY",
		"printf '%s' 'first\n INLINED_COMMAND_BODY\nlast'",
		"printf '%s' 'first\nINLINED_COMMAND_BODY_suffix\nlast'",
	} {
		t.Run(command, func(t *testing.T) {
			var script bytes.Buffer
			if err := writeLaunchCommand(&script, bashTemplateData{
				ManagementDirectory: "/tmp/test-command-heredoc",
				Command:             command,
				ExitCode: map[string]int{
					"CommandProcessAborted":             exitCodeCommandProcessAborted,
					"UserNotInGroup":                    exitCodeUserNotInGroup,
					"ManagementDirectoryAlreadyExists":  exitCodeManagementDirectoryAlreadyExists,
					"ManagementDirectoryCreationFailed": exitCodeManagementDirectoryCreationFailed,
					"ParentDirectoryNotWritable":        exitCodeParentDirectoryNotWritable,
					"CommandStillRunning":               exitCodeCommandStillRunning,
				},
			}); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), "/bin/bash", "-n")
			cmd.Stdin = &script
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("launch script did not parse: %v: %s", err, output)
			}
		})
	}
}

func TestPrepareBashEnvironmentSortsAndPreservesValues(t *testing.T) {
	values := map[string]string{
		"ZED":   "last",
		"ALPHA": "first\n",
	}

	prepared, err := prepareBashEnvironment(values)
	if err != nil {
		t.Fatalf("prepareBashEnvironment() error = %v", err)
	}
	if len(prepared) != 2 {
		t.Fatalf("prepared environment count = %d, want 2", len(prepared))
	}
	for index, name := range []string{"ALPHA", "ZED"} {
		if prepared[index].Name != name {
			t.Errorf("prepared[%d].Name = %q, want %q", index, prepared[index].Name, name)
		}
		if prepared[index].Value != values[name] {
			t.Errorf("prepared[%d].Value did not preserve %q", index, name)
		}
	}
}

func TestLaunchCommandTemplateUsesLiteralEnvironmentExport(t *testing.T) {
	body := renderLaunchCommandBody(t, bashTemplateData{
		Env: mustPrepareBashEnvironment(t, map[string]string{
			"SAFE":   "value",
			"QUOTED": "before'after",
		}),
	})

	if !strings.Contains(body, "printf '%s' 'dmFsdWU=' | base64 -d && printf x") {
		t.Error("launch template did not use the encoded environment value")
	}
	if !strings.Contains(body, `export -- "SAFE=${2}"`) {
		t.Error("launch template did not use a literal export argument")
	}
	if strings.Index(body, "export --") < strings.LastIndex(body, "base64 -d") {
		t.Error("launch template exported an environment value before all decodes completed")
	}
	if strings.Contains(body, "value") || strings.Contains(body, "before'after") {
		t.Error("launch template included a raw environment value")
	}
}

type maxWriteRecorder struct {
	maxWrite int
	total    int
}

func (w *maxWriteRecorder) Write(data []byte) (int, error) {
	w.maxWrite = max(w.maxWrite, len(data))
	w.total += len(data)
	return len(data), nil
}

func TestWriteLaunchCommandStreamsLargeEnvironmentValue(t *testing.T) {
	const valueSize = 1792 * 1024
	recorder := &maxWriteRecorder{}
	err := writeLaunchCommand(recorder, bashTemplateData{
		Command: "true",
		Env: mustPrepareBashEnvironment(t, map[string]string{
			"LARGE_VALUE": strings.Repeat("x", valueSize),
		}),
	})
	if err != nil {
		t.Fatalf("writeLaunchCommand() error = %v", err)
	}
	if recorder.total < base64.StdEncoding.EncodedLen(valueSize) {
		t.Fatalf("rendered command size = %d, want at least encoded payload size", recorder.total)
	}
	if recorder.maxWrite > 64*1024 {
		t.Errorf("largest write = %d bytes, want bounded streaming writes", recorder.maxWrite)
	}
}

func TestExecHostileEnvironmentNameDoesNotExecute(t *testing.T) {
	markerPath := filepath.Join(t.TempDir(), "ssh-hostile-environment-name-marker")
	executor := &Executor{}
	_, err := executor.ExecuteIdempotently(t.Context(), Config{
		ManagementDirectory: "/tmp/test-hostile-environment-name",
		GroupName:           "c-suite",
		Command:             "true",
		Env: map[string]string{
			"HOSTILE; touch " + markerPath + "; #": "value",
		},
	})
	if err == nil {
		t.Fatal("ExecuteIdempotently() error = nil, want invalid-name error")
	}
	if !errors.Is(err, ErrInvalidConfiguration) {
		t.Errorf("ExecuteIdempotently() error = %v, want invalid configuration", err)
	}
	if _, err := os.Stat(markerPath); err == nil {
		t.Fatal("hostile environment name executed while launching the command")
	} else if !os.IsNotExist(err) {
		t.Fatalf("failed to check marker: %v", err)
	}
}

func renderLaunchCommandBody(t *testing.T, data bashTemplateData) string {
	t.Helper()

	var rendered strings.Builder
	if err := writeLaunchCommand(&rendered, data); err != nil {
		t.Fatalf("launch template execution failed: %v", err)
	}

	const heredocStart = "<<'INLINED_COMMAND_BODY' &\n"
	const heredocEnd = "\nINLINED_COMMAND_BODY"
	start := strings.Index(rendered.String(), heredocStart)
	if start < 0 {
		t.Fatal("launch template did not contain the command heredoc")
	}
	body, found := strings.CutPrefix(rendered.String()[start:], heredocStart)
	if !found {
		t.Fatal("launch template did not start the command heredoc")
	}
	end := strings.LastIndex(body, heredocEnd)
	if end < 0 {
		t.Fatal("launch template did not terminate the command heredoc")
	}
	return body[:end]
}

func mustPrepareBashEnvironment(t *testing.T, environment map[string]string) []bashEnvironment {
	t.Helper()

	prepared, err := prepareBashEnvironment(environment)
	if err != nil {
		t.Fatalf("prepareBashEnvironment() error = %v", err)
	}
	return prepared
}

func TestExecFailureCases(t *testing.T) {
	t.Parallel()

	executor := setupContainerExecutor(t, sshdockersim.WithInitScript(`
mkdir -p /tmp/already-existing-folder
touch /tmp/already-existing-file
`))

	tests := []struct {
		name        string
		config      Config
		expectedErr error
	}{
		{
			name: "no management directory",
			config: Config{
				GroupName:          "c-suite",
				Command:            `false`,
				InitialWaitSeconds: 1,
			},
			expectedErr: ErrInvalidConfiguration,
		},
		{
			name: "no command",
			config: Config{
				ManagementDirectory: "/tmp/test",
				GroupName:           "c-suite",
				InitialWaitSeconds:  1,
			},
			expectedErr: ErrInvalidConfiguration,
		},
		{
			name: "user not in group",
			config: Config{
				ManagementDirectory: "/tmp/test",
				GroupName:           "serf",
				Command:             `false`,
				InitialWaitSeconds:  1,
			},
			expectedErr: ErrUserNotInGroup,
		},
		{
			name: "management directory already exists",
			config: Config{
				ManagementDirectory: "/tmp/already-existing-folder",
				GroupName:           "c-suite",
				Command:             `false`,
				InitialWaitSeconds:  1,
			},
			expectedErr: ErrManagementDirectoryAlreadyExists,
		},
		{
			name: "management directory already exists as file",
			config: Config{
				ManagementDirectory: "/tmp/already-existing-file",
				GroupName:           "c-suite",
				Command:             `false`,
				InitialWaitSeconds:  1,
			},
			expectedErr: ErrManagementDirectoryAlreadyExists,
		},
		{
			name: "parent directory not writable",
			config: Config{
				ManagementDirectory: "/root/test",
				GroupName:           "c-suite",
				Command:             `false`,
				InitialWaitSeconds:  1,
			},
			expectedErr: ErrParentDirectoryNotWritable,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := executor.ExecuteIdempotently(t.Context(), tt.config)
			if !errors.Is(err, tt.expectedErr) {
				t.Errorf("Expected error %v, got %v", tt.expectedErr, err)
			}
		})
	}
}

func TestExecRetriesTransientGroupCheck(t *testing.T) {
	t.Parallel()

	executor := setupContainerExecutor(t, sshdockersim.WithInitScript(`
mv /usr/bin/sg /usr/bin/sg.real
cat <<'EOF' > /usr/bin/sg
#!/bin/bash
if [[ "$#" -eq 3 && "$1" == "c-suite" && "$2" == "-c" && "$3" == "true" ]]; then
    attempt=0
    if [[ -f /tmp/group-check-attempts ]]; then
        read -r attempt < /tmp/group-check-attempts
    fi
    attempt=$((attempt + 1))
    printf '%s\n' "$attempt" > /tmp/group-check-attempts
    if [[ "$attempt" -eq 1 ]]; then
        exit 1
    fi
fi
exec /usr/bin/sg.real "$@"
EOF
chmod +x /usr/bin/sg
`))

	result, err := executor.ExecuteIdempotently(t.Context(), Config{
		ManagementDirectory: "/tmp/transient-group-check",
		GroupName:           "c-suite",
		Command:             `printf 'run\n' >> /tmp/user-command-runs; printf 'recovered\n'`,
		InitialWaitSeconds:  5,
	})
	if err != nil {
		t.Fatalf("ExecuteIdempotently() error = %v", err)
	}
	if result.ExitCode != 0 {
		t.Errorf("result.ExitCode = %d, want 0", result.ExitCode)
	}
	if got := strings.TrimSpace(result.Stdout); got != "recovered" {
		t.Errorf("result.Stdout = %q, want %q", got, "recovered")
	}

	groupCheckResult, err := executor.ExecuteDirectly(t.Context(), "cat /tmp/group-check-attempts")
	if err != nil {
		t.Fatalf("failed to read group check attempts: %v", err)
	}
	if got := strings.TrimSpace(groupCheckResult.Stdout); got != "2" {
		t.Errorf("group check attempts = %q, want 2", got)
	}

	commandRunResult, err := executor.ExecuteDirectly(t.Context(), "wc -l < /tmp/user-command-runs")
	if err != nil {
		t.Fatalf("failed to read user command runs: %v", err)
	}
	if got := strings.TrimSpace(commandRunResult.Stdout); got != "1" {
		t.Errorf("user command runs = %q, want 1", got)
	}
}

// This test illustrates how it could be possible for secrets to leak through
// command line arguments when introspecting processes. Take this as an example:
// ```
// curl -H "Authorization: Bearer $AUTH_TOKEN" https://sensitive.info/download
// ```
//
// It's not unusual to call `curl` in this way, but in doing so, a malicious
// observer could potentially discover the secret value by querying for `curl`
// processes:
// ```
// pgrep --list-full --full "curl"
// ```
func TestExecConcealSecretValues(t *testing.T) {
	t.Parallel()

	// Create a fake `curl` command. All this does is check if the 2nd argument
	// (simulating a header value) is has the right secret, and if so, it sleeps
	// for 5 seconds to simulate a moderate-sized download, and then exits with
	// code 0. Otherwise, it exits with code 1.
	executor := setupContainerExecutor(t, sshdockersim.WithInitScript(`
cat <<'EOF' > /usr/bin/kurl
$!/bin/bash

if [[ "$2" == "Authorization: Bearer T0p53Cr3t" ]]; then
    sleep 5
    echo "ACCESS_GRANTED"
    exit 0
else
    echo "ACCESS_DENIED"
    exit 1
fi
EOF
chmod +x /usr/bin/kurl
`))

	kurlCommandWithSecret := `
export AUTH_TOKEN=T0p53Cr3t
kurl -H "Authorization: Bearer $AUTH_TOKEN" https://sensitive.info/download
`

	// Run the `kurl` command naively, and do it in a goroutine to leave it
	// running in the background, so that we can issue a `pgrep` command while
	// it's running to illustrate the secret exposure.
	go func() {
		executor.ExecuteDirectly(t.Context(), kurlCommandWithSecret)
	}()
	// Wait a bit to ensure that the `kurl` command has started.
	time.Sleep(1 * time.Second)

	// A skilled attacker might realize that `kurl` invocations have a decent
	// chance of including a `-H "Authorization: ..."` header, which would be a
	// valuable secret to exfiltrate. So if they are able to query for `kurl`
	// processes with their full command lines, they may be able to discover
	// secret values like this.
	result, err := executor.ExecuteDirectly(
		t.Context(),
		`pgrep --list-full --full "kurl"`,
	)
	if err != nil {
		t.Fatalf("Failed to run pgrep command: %v", err)
	}
	// Assert that indeed, the `pgrep` command reveals the secret value.
	if result.ExitCode != 0 {
		t.Errorf("pgrep command exited with non-zero exit code: %v", result)
	}
	if !strings.Contains(result.Stdout, "T0p53Cr3t") {
		t.Error("expected to expose secret value")
	}
	t.Logf("kurl command revealed by pgrep: %s", result.Stdout)

	// Wait for the previous `kurl` command to complete.
	time.Sleep(5 * time.Second)

	// Now run the `kurl` command again, but using `ExecuteIdempotently`
	// this time, which handles the secrets and command invocation more safely
	// by piping them into `bash -s` as stdin, which is out of the purview of
	// `pgrep` and similar commands.
	go func() {
		executor.ExecuteIdempotently(t.Context(), Config{
			ManagementDirectory: "/tmp/test-mgmt",
			GroupName:           "c-suite",
			Command:             `kurl -H "Authorization: Bearer $AUTH_TOKEN" https://sensitive.info/download`,
			Env: map[string]string{
				"AUTH_TOKEN": "T0p53Cr3t",
			},
			InitialWaitSeconds: 3,
		})
	}()
	// Wait a bit to ensure that the `kurl` command has started, but that the
	// first `ExecuteIdempotently` call hasn't completed yet.
	time.Sleep(1 * time.Second)

	// Assert that the `pgrep` command is unable to find the `kurl` process.
	result, err = executor.ExecuteDirectly(
		t.Context(),
		`pgrep --list-full --full "kurl"`,
	)
	if err != nil {
		t.Fatalf("Failed to run pgrep command: %v", err)
	}
	if result.ExitCode != 1 {
		t.Errorf("pgrep command shouldn't have found the kurl process: %v", result)
	}

	// Assert that even if known, the secret value is not visible to `pgrep`
	// either.
	result, err = executor.ExecuteDirectly(
		t.Context(),
		`pgrep --list-full --full "T0p53Cr3t"`,
	)
	if err != nil {
		t.Fatalf("Failed to run pgrep command: %v", err)
	}
	if result.ExitCode != 1 {
		t.Errorf("pgrep command shouldn't have found the secret value: %v", result)
	}
}

func TestExecBaseDirectoryOwnedByDifferentUser(t *testing.T) {
	t.Parallel()

	executor := setupContainerExecutor(t, sshdockersim.WithInitScript(`
mkdir -p /tmp/maestro-ownership-test
chown root:root /tmp/maestro-ownership-test
chmod 755 /tmp/maestro-ownership-test
`))

	_, err := executor.ExecuteIdempotently(t.Context(), Config{
		ManagementDirectory: "/tmp/maestro-ownership-test/run1/activity1",
		GroupName:           "c-suite",
		Command:             `echo "should not run"`,
		InitialWaitSeconds:  5,
	})
	if !errors.Is(err, ErrParentDirectoryNotWritable) {
		t.Errorf("expected ErrParentDirectoryNotWritable, got %v", err)
	}
}

func TestExecContextCancellation(t *testing.T) {
	t.Parallel()

	executor := setupContainerExecutor(t)

	t.Run("ExecuteDirectly aborts when context deadline fires", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 1*time.Second)
		defer cancel()

		start := time.Now()
		_, err := executor.ExecuteDirectly(ctx, "sleep 60")
		elapsed := time.Since(start)

		if err == nil {
			t.Fatal("Expected error when context deadline fires during command execution")
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Expected context.DeadlineExceeded in error chain, got: %v", err)
		}
		if elapsed > 5*time.Second {
			t.Errorf("Expected prompt return after context deadline (< 5s), took %s", elapsed)
		}
	})

	t.Run("ExecuteIdempotently aborts when context deadline fires during session", func(t *testing.T) {
		// Short deadline with long InitialWaitSeconds so the template's poll loop
		// is still running when the context deadline fires.
		ctx, cancel := context.WithTimeout(t.Context(), 1*time.Second)
		defer cancel()

		start := time.Now()
		_, err := executor.ExecuteIdempotently(ctx, Config{
			ManagementDirectory: "/tmp/ctx-deadline-test",
			GroupName:           "c-suite",
			Command:             "sleep 60",
			InitialWaitSeconds:  60,
		})
		elapsed := time.Since(start)

		if err == nil {
			t.Fatal("Expected error when context deadline fires during command execution")
		}
		if elapsed > 10*time.Second {
			t.Fatalf("Expected to return within deadline + buffer (< 10s), took %s", elapsed)
		}
	})

	t.Run("ExecuteIdempotently skips retry sleep when context is already expired", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		start := time.Now()
		_, err := executor.ExecuteIdempotently(ctx, Config{
			ManagementDirectory: "/tmp/ctx-expired-test",
			GroupName:           "c-suite",
			Command:             "echo hello",
			InitialWaitSeconds:  1,
		})
		elapsed := time.Since(start)

		if err == nil {
			t.Fatal("Expected error with cancelled context")
		}
		// Without the ctx.Err() check in the retry loop, this would take 30+ seconds
		// per retry attempt (3 attempts x 30s sleep = 90s).
		if elapsed > 5*time.Second {
			t.Fatalf("Expected to skip retry sleep and return promptly (< 5s), took %s - retry loop may not be checking context", elapsed)
		}
	})
}

func TestWaitForContextReturnsCanceledWithoutDelay(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if err := waitForContext(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("waitForContext() error = %v, want context.Canceled", err)
	}
}

func TestTerminationCommandQuotesPathAndPreservesDescendantPolicy(t *testing.T) {
	tests := []struct {
		name                 string
		keepDescendantsAlive bool
		wantTarget           string
	}{
		{name: "process group", wantTarget: `target="-$pid"`},
		{name: "wrapper only", keepDescendantsAlive: true, wantTarget: `target="$pid"`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := TerminationCommand("/tmp/handle's directory", test.keepDescendantsAlive, 0)
			for _, want := range []string{
				`management_directory='/tmp/handle'\''s directory'`,
				test.wantTarget,
				`kill -TERM -- "$target"`,
				`kill -KILL -- "$target"`,
				`ssh_cancel_cleanup_survived_kill`,
			} {
				if !strings.Contains(got, want) {
					t.Errorf("TerminationCommand() missing %q:\n%s", want, got)
				}
			}
		})
	}
}

func TestLaunchCommandPublishesIdentityAndChecksCancellationBeforeCallerCommand(t *testing.T) {
	var rendered strings.Builder
	if err := writeLaunchCommand(&rendered, bashTemplateData{
		ManagementDirectory: "/tmp/managed-command",
		GroupName:           "operators",
		Command:             "touch /tmp/caller-command-started",
		InitialWaitSeconds:  1,
		ExitCode: map[string]int{
			"CommandProcessAborted":             exitCodeCommandProcessAborted,
			"UserNotInGroup":                    exitCodeUserNotInGroup,
			"ManagementDirectoryAlreadyExists":  exitCodeManagementDirectoryAlreadyExists,
			"ManagementDirectoryCreationFailed": exitCodeManagementDirectoryCreationFailed,
			"ParentDirectoryNotWritable":        exitCodeParentDirectoryNotWritable,
		},
	}); err != nil {
		t.Fatalf("write launch command: %v", err)
	}

	command := rendered.String()
	if got := strings.Count(command, cancellationRequestedFileName); got < 3 {
		t.Fatalf("launch command contains %d cancellation checks, want checks before directory creation, before spawn, and inside wrapper:\n%s", got, command)
	}
	for _, want := range []string{
		"cmd.identity.tmp.$$",
		`mv -f "{{.ManagementDirectory}}/cmd.identity.tmp.$$"`,
		`printf "%s|%s|%s\n"`,
	} {
		if !strings.Contains(command, strings.ReplaceAll(want, "{{.ManagementDirectory}}", "/tmp/managed-command")) {
			t.Errorf("launch command missing %q:\n%s", want, command)
		}
	}
	lastCancellationCheck := strings.LastIndex(command, cancellationRequestedFileName)
	callerCommand := strings.LastIndex(command, "touch /tmp/caller-command-started")
	if lastCancellationCheck < 0 || callerCommand < 0 || lastCancellationCheck > callerCommand {
		t.Fatalf("last cancellation check index = %d, caller command index = %d, want wrapper check before caller command", lastCancellationCheck, callerCommand)
	}
}

func TestLaunchCommandGroupWrapper(t *testing.T) {
	tests := []struct {
		name        string
		groupName   string
		wantPresent []string
		wantAbsent  []string
	}{
		{
			name:      "group set",
			groupName: "maestro-svc-users",
			wantPresent: []string{
				`nohup setsid sg 'maestro-svc-users' -c '`,
				`sg 'maestro-svc-users' -c 'true'`,
				fmt.Sprintf("exit %d", exitCodeUserNotInGroup),
			},
			wantAbsent: []string{"bash -c '"},
		},
		{
			name:      "group name with embedded quote",
			groupName: "we'rd",
			wantPresent: []string{
				`nohup setsid sg 'we'\''rd' -c '`,
			},
		},
		{
			name:      "group empty",
			groupName: "",
			wantPresent: []string{
				`nohup setsid bash -c '`,
			},
			wantAbsent: []string{
				"sg ",
				fmt.Sprintf("exit %d", exitCodeUserNotInGroup),
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var rendered strings.Builder
			if err := writeLaunchCommand(&rendered, bashTemplateData{
				ManagementDirectory: "/tmp/group-wrapper",
				GroupName:           test.groupName,
				Command:             "true",
				InitialWaitSeconds:  1,
				GroupCheckAttempts:  groupCheckAttempts,
				ExitCode: map[string]int{
					"CommandStillRunning":               exitCodeCommandStillRunning,
					"UserNotInGroup":                    exitCodeUserNotInGroup,
					"ManagementDirectoryAlreadyExists":  exitCodeManagementDirectoryAlreadyExists,
					"ManagementDirectoryCreationFailed": exitCodeManagementDirectoryCreationFailed,
					"CommandProcessAborted":             exitCodeCommandProcessAborted,
					"ParentDirectoryNotWritable":        exitCodeParentDirectoryNotWritable,
				},
			}); err != nil {
				t.Fatalf("write launch command: %v", err)
			}
			command := rendered.String()
			for _, want := range test.wantPresent {
				if !strings.Contains(command, want) {
					t.Errorf("launch command missing %q:\n%s", want, command)
				}
			}
			for _, unwanted := range test.wantAbsent {
				if strings.Contains(command, unwanted) {
					t.Errorf("launch command contains %q, want it absent:\n%s", unwanted, command)
				}
			}
		})
	}
}

func TestExecWithoutGroupWrapper(t *testing.T) {
	t.Parallel()

	executor := setupContainerExecutor(t)

	// The launch script itself polls the node for cmd.exit for up to
	// InitialWaitSeconds, so one call is the completion wait for a command
	// this short.
	const managementDirectory = "/tmp/test-mgmt-no-group"
	result, err := executor.ExecuteIdempotently(t.Context(), Config{
		ManagementDirectory: managementDirectory,
		Command:             `printf 'out\n'; printf 'err\n' >&2; exit 7`,
		InitialWaitSeconds:  30,
	})
	if err != nil {
		t.Fatalf("ExecuteIdempotently() error = %v", err)
	}
	if result.ExitCode != 7 {
		t.Errorf("result.ExitCode = %d, want 7", result.ExitCode)
	}
	if got := strings.TrimSpace(result.Stdout); got != "out" {
		t.Errorf("result.Stdout = %q, want %q", got, "out")
	}
	if got := strings.TrimSpace(result.Stderr); got != "err" {
		t.Errorf("result.Stderr = %q, want %q", got, "err")
	}

	paths := Paths(managementDirectory)
	artifactsResult, err := executor.ExecuteDirectly(t.Context(), fmt.Sprintf(
		"test -s %q && test -s %q && test -s %q && cat %q",
		paths.StdoutPath, paths.StderrPath, paths.ExitCodePath, paths.ExitCodePath,
	))
	if err != nil {
		t.Fatalf("failed to inspect artifacts: %v", err)
	}
	if artifactsResult.ExitCode != 0 {
		t.Fatalf("artifacts missing under %s: exit %d", managementDirectory, artifactsResult.ExitCode)
	}
	if got := strings.TrimSpace(artifactsResult.Stdout); got != "7" {
		t.Errorf("recorded exit code = %q, want %q", got, "7")
	}

	const runningDirectory = "/tmp/test-mgmt-no-group-running"
	_, err = executor.ExecuteIdempotently(t.Context(), Config{
		ManagementDirectory: runningDirectory,
		Command:             `sleep 300`,
		InitialWaitSeconds:  1,
	})
	if !errors.Is(err, ErrCommandStillRunning) {
		t.Fatalf("ExecuteIdempotently() error = %v, want still running", err)
	}
	terminationResult, err := executor.ExecuteDirectly(t.Context(), TerminationCommand(runningDirectory, false, 0))
	if err != nil {
		t.Fatalf("termination command: %v", err)
	}
	if got := strings.TrimSpace(terminationResult.Stdout); got != OutcomeTerminated {
		t.Errorf("termination outcome = %q (stderr %q), want %q", got, terminationResult.Stderr, OutcomeTerminated)
	}
}
