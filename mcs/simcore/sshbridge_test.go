// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package simcore

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func environmentScript(directory string, values map[string]string, encoded bool) string {
	var body strings.Builder
	if encoded {
		body.WriteString("set --\n")
		index := 1
		var exports strings.Builder
		for name, value := range values {
			body.WriteString(encodedEnvironmentDecoderStart)
			body.WriteString(base64.StdEncoding.EncodeToString([]byte(value)))
			body.WriteByte('\'')
			body.WriteString(encodedEnvironmentDecoderEnd)
			body.WriteString("\tunset _maestro_environment_decoded\n\tset --\n\tprintf '%s\\n' 'failed to decode command environment' >&2\n\texit 1\nfi\n")
			body.WriteString("set -- \"$@\" \"${_maestro_environment_decoded%x}\"\n")
			fmt.Fprintf(&exports, "export -- \"%s=${%d}\"\n", name, index)
			index++
		}
		body.WriteString("unset _maestro_environment_decoded\n")
		body.WriteString("# Export only after every decode succeeds so caller-controlled variables cannot\n# change decoder lookup or process behavior.\n")
		body.WriteString(exports.String())
		body.WriteString("set --\n")
	} else {
		for name, value := range values {
			fmt.Fprintf(&body, "export %s=%q\n", name, value)
		}
	}
	fmt.Fprintf(&body, "env-probe\n%s\n", inlinedCommandTerminator)
	return fmt.Sprintf("%s\nmkdir -p %q\ncat <<'%s' > %q\n%s", phaseOneMarker, directory, inlinedCommandTerminator, directory+"/cmd.sh", body.String())
}

func TestManagementCommandEnvironmentCapture(t *testing.T) {
	values := map[string]string{"MAESTRO_TARGET_NODE": "node-1", "CONFIG": "quoted '\" 日本語\nlast line\n", "EMPTY": ""}
	for _, encoded := range []bool{false, true} {
		t.Run(fmt.Sprint("encoded=", encoded), func(t *testing.T) {
			script := environmentScript("/tmp/env-case", values, encoded)
			request, err := parseManagementRequest(strings.NewReader(script), true)
			if err != nil {
				t.Fatal(err)
			}
			if request.invocation.targetNode != "node-1" || request.invocation.command != "env-probe" || !reflect.DeepEqual(request.environment, values) {
				t.Fatalf("invocation = %+v, environment = %q", request.invocation, request.environment)
			}
			request, err = parseManagementRequest(strings.NewReader(script))
			if err != nil || request.environment != nil || request.invocation.targetNode != "node-1" {
				t.Fatalf("ordinary streaming request = %+v, error = %v", request, err)
			}
		})
	}
}

func TestManagementCommandEnvironmentLimits(t *testing.T) {
	for _, encoded := range []bool{false, true} {
		t.Run(fmt.Sprint("encoded=", encoded), func(t *testing.T) {
			values := map[string]string{"CONFIG": strings.Repeat("x", maxCommandEnvironmentBytes+1)}
			script := environmentScript("/tmp/env-limit", values, encoded)
			if _, err := parseManagementRequest(strings.NewReader(script), true); err == nil || !strings.Contains(err.Error(), "command environment exceeds") {
				t.Fatalf("oversized environment error = %v", err)
			}
			if _, err := parseManagementRequest(strings.NewReader(script)); err != nil {
				t.Fatalf("ordinary handler retained an unused value: %v", err)
			}
		})
	}
}

type environmentHandler struct{}

func (environmentHandler) NeedsCommandEnvironment() bool { return true }

func (environmentHandler) HandleCommand(_, _ string) *CommandResult {
	return &CommandResult{Stderr: "environment-aware path was bypassed", ExitCode: 1}
}

func (environmentHandler) HandleCommandWithEnvironment(target, command string, values map[string]string) *CommandResult {
	data, err := json.Marshal(struct {
		Target      string
		Command     string
		Environment map[string]string
	}{target, command, values})
	if err != nil {
		return &CommandResult{Stderr: err.Error(), ExitCode: 1}
	}
	return &CommandResult{Stdout: string(data)}
}

func environmentSSHClient(t *testing.T) *ssh.Client {
	t.Helper()
	bridge := NewSSHBridge(SSHBridgeConfig{Handler: environmentHandler{}, User: "test", Password: "test"})
	address, err := bridge.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bridge.Stop)
	client, err := ssh.Dial("tcp", address, &ssh.ClientConfig{
		User: "test", Auth: []ssh.AuthMethod{ssh.Password("test")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestSSHCommandEnvironmentsAreSessionScoped(t *testing.T) {
	client := environmentSSHClient(t)
	for index := range 8 {
		value := fmt.Sprint("request-", index)
		t.Run(value, func(t *testing.T) {
			t.Parallel()
			session, err := client.NewSession()
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			if setErr := session.Setenv("CONFIG", value); setErr != nil {
				t.Fatal(setErr)
			}
			result, err := session.Output("env-probe")
			if err != nil {
				t.Fatal(err)
			}
			var response struct{ Environment map[string]string }
			if decodeErr := json.Unmarshal(result, &response); decodeErr != nil {
				t.Fatal(decodeErr)
			}
			if !reflect.DeepEqual(response.Environment, map[string]string{"CONFIG": value}) {
				t.Fatalf("environment = %q", response.Environment)
			}
		})
	}
}

func TestSSHManagedExportsOverrideSessionEnvironment(t *testing.T) {
	client := environmentSSHClient(t)
	session, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for name, value := range map[string]string{"CONFIG": "session", "SESSION_ONLY": "preserved"} {
		if setErr := session.Setenv(name, value); setErr != nil {
			t.Fatal(setErr)
		}
	}
	values := map[string]string{"CONFIG": "request\n", "MAESTRO_TARGET_NODE": "node-2"}
	session.Stdin = strings.NewReader(environmentScript("/tmp/env-merge", values, true))
	if result, launchErr := session.Output("bash -s"); launchErr != nil || string(result) != "0" {
		t.Fatalf("launch result = %q, error = %v", result, launchErr)
	}
	collect, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer collect.Close()
	collect.Stdin = strings.NewReader(phaseTwoMarker + "\ncat \"/tmp/env-merge/cmd.out\"\n")
	result, err := collect.Output("bash -s")
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		Target      string
		Environment map[string]string
	}
	if decodeErr := json.Unmarshal(result, &response); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	values["SESSION_ONLY"] = "preserved"
	if response.Target != "node-2" || !reflect.DeepEqual(response.Environment, values) {
		t.Fatalf("managed response = %+v", response)
	}
}
