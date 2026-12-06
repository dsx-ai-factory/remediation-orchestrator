// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package simcore

import (
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
	mcsrender "github.com/dsx-ai-factory/remediation-orchestrator/mcs/render"
)

// stubHandler returns configurable responses per node+command.
type stubHandler struct {
	responses map[string]*CommandResult
}

func (h *stubHandler) HandleCommand(nodeID, command string) *CommandResult {
	key := nodeID + ":" + command
	if resp, ok := h.responses[key]; ok {
		return resp
	}
	for k, resp := range h.responses {
		parts := strings.SplitN(k, ":", 2)
		if len(parts) == 2 && strings.Contains(command, parts[1]) {
			return resp
		}
	}
	return &CommandResult{Stdout: "unhandled: " + command, ExitCode: 0}
}

type recordingHandler struct {
	callCount int
	nodeID    string
	command   string
	result    *CommandResult
}

type hostnameHandler struct{}

func (*hostnameHandler) HandleCommand(nodeID, command string) *CommandResult {
	if command != "hostname" {
		return &CommandResult{Stderr: "unexpected command", ExitCode: 1}
	}
	return &CommandResult{Stdout: nodeID + "\n", ExitCode: 0}
}

func (h *recordingHandler) HandleCommand(nodeID, command string) *CommandResult {
	h.callCount++
	h.nodeID = nodeID
	h.command = command
	return h.result
}

func newTestSSHClient(t *testing.T, addr, user, password string) *ssh.Client {
	t.Helper()
	config := &ssh.ClientConfig{
		User:            user,
		Auth:            []ssh.AuthMethod{ssh.Password(password)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
	}
	client, err := ssh.Dial("tcp", addr, config)
	if err != nil {
		t.Fatalf("failed to dial SSH: %v", err)
	}
	return client
}

func runSSHCommand(t *testing.T, client *ssh.Client, command string) (string, string, int) {
	t.Helper()
	session, err := client.NewSession()
	if err != nil {
		t.Fatalf("failed to create session: %v", err)
	}
	defer session.Close()

	var stdout, stderr strings.Builder
	session.Stdout = &stdout
	session.Stderr = &stderr

	exitCode := 0
	if err := session.Run(command); err != nil {
		if exitErr, ok := err.(*ssh.ExitError); ok {
			exitCode = exitErr.ExitStatus()
		} else {
			t.Fatalf("ssh run failed: %v", err)
		}
	}
	return stdout.String(), stderr.String(), exitCode
}

func runSSHBashScript(t *testing.T, client *ssh.Client, script string) (string, string, int) {
	t.Helper()
	stdout, stderr, exitCode, err := executeSSHBashScript(client, script)
	if err != nil {
		t.Fatalf("ssh bash run failed: %v", err)
	}
	return stdout, stderr, exitCode
}

func executeSSHBashScript(client *ssh.Client, script string) (string, string, int, error) {
	session, err := client.NewSession()
	if err != nil {
		return "", "", 0, fmt.Errorf("creating session: %w", err)
	}
	defer session.Close()

	var stdout, stderr strings.Builder
	session.Stdout = &stdout
	session.Stderr = &stderr
	stdin, err := session.StdinPipe()
	if err != nil {
		return "", "", 0, fmt.Errorf("creating stdin pipe: %w", err)
	}
	writerStarted := make(chan struct{})
	writerResult := make(chan error, 1)
	go func() {
		close(writerStarted)
		_, writeErr := io.WriteString(stdin, script)
		closeErr := stdin.Close()
		if writeErr != nil {
			writerResult <- writeErr
			return
		}
		writerResult <- closeErr
	}()
	<-writerStarted

	exitCode := 0
	if err := session.Run("bash -s"); err != nil {
		if exitErr, ok := err.(*ssh.ExitError); ok {
			exitCode = exitErr.ExitStatus()
		} else {
			return "", "", 0, fmt.Errorf("running bash: %w", err)
		}
	}
	if err := <-writerResult; err != nil {
		return "", "", 0, fmt.Errorf("writing stdin: %w", err)
	}
	return stdout.String(), stderr.String(), exitCode, nil
}

func TestSSHBridge_StartAndConnect(t *testing.T) {
	handler := &stubHandler{responses: map[string]*CommandResult{}}
	bridge := NewSSHBridge(SSHBridgeConfig{
		Handler:  handler,
		User:     "test",
		Password: "test",
	})

	addr, err := bridge.Start()
	if err != nil {
		t.Fatalf("failed to start bridge: %v", err)
	}
	defer bridge.Stop()

	if addr == "" {
		t.Fatal("expected non-empty address")
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("failed to parse listener address: %v", err)
	}
	if !net.ParseIP(host).IsLoopback() {
		t.Fatalf("listener host = %q, want loopback", host)
	}

	client := newTestSSHClient(t, addr, "test", "test")
	defer client.Close()
}

func TestSSHBridge_Forwards(t *testing.T) {
	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	go func() {
		conn, acceptErr := target.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		io.Copy(conn, conn)
	}()
	// Without a handler the bridge only forwards.
	bridge := NewSSHBridge(SSHBridgeConfig{User: "test", Password: "test", Forwards: map[string]string{"node1:443": target.Addr().String()}})
	addr, err := bridge.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Stop()
	client := newTestSSHClient(t, addr, "test", "test")
	defer client.Close()

	conn, err := client.Dial("tcp", "node1:443")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 4)
	if _, err := io.ReadFull(conn, reply); err != nil || string(reply) != "ping" {
		t.Fatalf("got %q, %v", reply, err)
	}
	if _, err := client.Dial("tcp", "node2:443"); err == nil || !strings.Contains(err.Error(), "no forward for node2:443") {
		t.Fatalf("got %v, want a rejected channel", err)
	}
	if _, err := client.NewSession(); err == nil || !strings.Contains(err.Error(), "no command handler") {
		t.Fatalf("got %v, want a rejected session", err)
	}
}

func TestSSHBridge_BindAllInterfaces(t *testing.T) {
	handler := &stubHandler{responses: map[string]*CommandResult{}}
	bridge := NewSSHBridge(SSHBridgeConfig{
		Handler:     handler,
		BindAddress: "0.0.0.0",
		User:        "test",
		Password:    "test",
	})

	addr, err := bridge.Start()
	if err != nil {
		t.Fatalf("failed to start bridge: %v", err)
	}
	defer bridge.Stop()

	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("failed to parse listener address: %v", err)
	}
	if !net.ParseIP(host).IsUnspecified() {
		t.Fatalf("listener host = %q, want all interfaces", host)
	}

	client := newTestSSHClient(t, net.JoinHostPort("127.0.0.1", port), "test", "test")
	defer client.Close()
}

func TestSSHBridge_DirectCommand(t *testing.T) {
	handler := &stubHandler{
		responses: map[string]*CommandResult{
			"default:nvidia-smi": {
				Stdout:   "GPU default",
				ExitCode: 0,
			},
		},
	}
	bridge := NewSSHBridge(SSHBridgeConfig{
		Handler:  handler,
		User:     "test",
		Password: "test",
	})

	addr, err := bridge.Start()
	if err != nil {
		t.Fatalf("failed to start bridge: %v", err)
	}
	defer bridge.Stop()

	client := newTestSSHClient(t, addr, "test", "test")
	defer client.Close()

	stdout, _, exitCode := runSSHCommand(t, client, "nvidia-smi")
	if exitCode != 0 {
		t.Errorf("expected exit code 0, got %d", exitCode)
	}
	if !strings.Contains(stdout, "GPU default") {
		t.Errorf("expected stdout to contain 'GPU default', got %q", stdout)
	}
}

func TestSSHBridge_DirectClusterCommandIsNotTreatedAsNodePrefix(t *testing.T) {
	handler := &stubHandler{
		responses: map[string]*CommandResult{
			"default:scontrol show node --json --future": {
				Stdout:   `{"nodes":[]}`,
				ExitCode: 0,
			},
		},
	}
	bridge := NewSSHBridge(SSHBridgeConfig{
		Handler:  handler,
		User:     "test",
		Password: "test",
	})

	addr, err := bridge.Start()
	if err != nil {
		t.Fatalf("failed to start bridge: %v", err)
	}
	defer bridge.Stop()

	client := newTestSSHClient(t, addr, "test", "test")
	defer client.Close()

	stdout, _, exitCode := runSSHCommand(t, client, "scontrol show node --json --future")
	if exitCode != 0 {
		t.Errorf("expected exit code 0, got %d", exitCode)
	}
	if stdout != `{"nodes":[]}` {
		t.Errorf("expected cluster scontrol response, got %q", stdout)
	}
}

func TestSSHBridge_DirectCommandRunsOnEnvironmentTarget(t *testing.T) {
	bridge := NewSSHBridge(SSHBridgeConfig{
		Handler:  &hostnameHandler{},
		User:     "test",
		Password: "test",
	})

	addr, err := bridge.Start()
	if err != nil {
		t.Fatalf("failed to start bridge: %v", err)
	}
	defer bridge.Stop()

	client := newTestSSHClient(t, addr, "test", "test")
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		t.Fatalf("failed to create session: %v", err)
	}
	defer session.Close()
	if err = session.Setenv("MAESTRO_TARGET_NODE", "node-2"); err != nil {
		t.Fatalf("Setenv(MAESTRO_TARGET_NODE) error = %v", err)
	}
	if err = session.Setenv("OTHER", "value"); err != nil {
		t.Fatalf("Setenv(OTHER) error = %v", err)
	}
	stdout, err := session.Output("hostname")
	if err != nil {
		t.Fatalf("hostname error = %v", err)
	}
	if string(stdout) != "node-2\n" {
		t.Errorf("hostname = %q, want node-2", stdout)
	}
}

// a gzip pipeline reaches the handler as sent, and the shell runs it: the
// cluster answers the node query and the host's gzip compresses it
func TestSSHBridge_DirectGzipCommand(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		nodes         []string
	}{
		{
			name:    "unquoted node query",
			command: "bash -o pipefail -c 'scontrol show node --json --future | gzip -c'",
			nodes:   []string{"node-1", "node-2", "node-3"},
		},
		{
			name:    "quoted hostlist",
			command: `bash -o pipefail -c 'scontrol show node '\''node-[1-2]'\'' --json --future | gzip -c'`,
			nodes:   []string{"node-1", "node-2"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &recordingHandler{result: &CommandResult{}}
			if stdout, stderr, exitCode := runBridgeCommand(t, recorder, tc.command); exitCode != 0 || stdout != "" || stderr != "" {
				t.Fatalf("recorded command = stdout %q, stderr %q, exit %d", stdout, stderr, exitCode)
			}
			if recorder.nodeID != "default" || recorder.command != tc.command {
				t.Fatalf("handler = node %q, command %q, want the command as sent", recorder.nodeID, recorder.command)
			}

			cluster := mcs.NewClusterState("node-1", "node-2", "node-3")
			mcsrender.RegisterDefaults(cluster)
			stdout, stderr, exitCode := runBridgeCommand(t, NewClusterCommandHandler(cluster), tc.command)
			if exitCode != 0 || stderr != "" {
				t.Fatalf("gzip command = stderr %q, exit %d; want empty, 0", stderr, exitCode)
			}
			reader, err := gzip.NewReader(strings.NewReader(stdout))
			if err != nil {
				t.Fatalf("opening gzip output: %v", err)
			}
			decompressed, err := io.ReadAll(reader)
			if err != nil {
				t.Fatalf("reading gzip output: %v", err)
			}
			var shown struct{ Nodes []struct{ Name string } }
			if err := json.Unmarshal(decompressed, &shown); err != nil {
				t.Fatalf("decompressed output %q is not the node query's JSON: %v", decompressed, err)
			}
			var names []string
			for _, node := range shown.Nodes {
				names = append(names, node.Name)
			}
			slices.Sort(names)
			if !slices.Equal(names, tc.nodes) {
				t.Fatalf("shown nodes = %v, want %v", names, tc.nodes)
			}
		})
	}
}

// the exports of a management command reach the shell's environment on top of
// the SSH user's login environment
func TestSSHBridge_EncodedExportsReachTheShell(t *testing.T) {
	const activityDir = "/tmp/test-activity/exports"
	bridge := NewSSHBridge(SSHBridgeConfig{Handler: NewClusterCommandHandler(mcs.NewClusterState("node-0001")), User: "test", Password: "test"})
	addr, err := bridge.Start()
	if err != nil {
		t.Fatalf("failed to start bridge: %v", err)
	}
	defer bridge.Stop()
	client := newTestSSHClient(t, addr, "test", "test")
	defer client.Close()

	script := encodedPhase1Script(activityDir, `echo "$GREETING from $USER at $HOME"`, []testEnvironment{
		{name: "MAESTRO_TARGET_NODE", value: "node-0001"},
		{name: "GREETING", value: "hello  'there' $HOME"},
	})
	if stdout, stderr, exitCode := runSSHBashScript(t, client, script); exitCode != 0 || stderr != "" || stdout != "0" {
		t.Fatalf("phase one = stdout %q, stderr %q, exit %d", stdout, stderr, exitCode)
	}
	stdout, stderr, exitCode := runSSHBashScript(t, client, phase2Script(activityDir))
	if want := "hello  'there' $HOME from test at /home/test\n"; exitCode != 0 || stderr != "" || stdout != want {
		t.Fatalf("phase two = stdout %q, stderr %q, exit %d; want %q", stdout, stderr, exitCode, want)
	}
}

// runBridgeCommand runs command over SSH through a bridge for handler.
func runBridgeCommand(t *testing.T, handler CommandHandler, command string) (string, string, int) {
	t.Helper()
	bridge := NewSSHBridge(SSHBridgeConfig{Handler: handler, User: "test", Password: "test"})
	addr, err := bridge.Start()
	if err != nil {
		t.Fatalf("failed to start bridge: %v", err)
	}
	defer bridge.Stop()
	client := newTestSSHClient(t, addr, "test", "test")
	defer client.Close()
	return runSSHCommand(t, client, command)
}

func TestSSHBridge_WrongPassword(t *testing.T) {
	handler := &stubHandler{responses: map[string]*CommandResult{}}
	bridge := NewSSHBridge(SSHBridgeConfig{
		Handler:  handler,
		User:     "test",
		Password: "test",
	})

	addr, err := bridge.Start()
	if err != nil {
		t.Fatalf("failed to start bridge: %v", err)
	}
	defer bridge.Stop()

	config := &ssh.ClientConfig{
		User:            "test",
		Auth:            []ssh.AuthMethod{ssh.Password("wrong")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         2 * time.Second,
	}
	_, err = ssh.Dial("tcp", addr, config)
	if err == nil {
		t.Fatal("expected auth failure with wrong password")
	}
}

func TestSSHBridge_ExtractLegacyUserInvocation(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		want    userInvocation
		wantErr bool
	}{
		{
			name: "standard heredoc",
			body: `
nvidia-smi
`,
			want: userInvocation{command: "nvidia-smi", targetNode: "unknown"},
		},
		{
			name: "with exports",
			body: `
export FOO="bar"
export MAESTRO_TARGET_NODE="gpu-node-07"
dmesg | grep xid
`,
			want: userInvocation{command: "dmesg | grep xid", targetNode: "gpu-node-07"},
		},
		{
			name: "multiline shell block",
			body: `
if [ -f /tmp/ready ]; then
    echo ready
else
    echo not-ready
fi
`,
			want: userInvocation{command: "if [ -f /tmp/ready ]; then\n    echo ready\nelse\n    echo not-ready\nfi", targetNode: "unknown"},
		},
		{
			name:    "no heredoc",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			script := phaseOneMarker + "\n"
			if !tt.wantErr {
				script = phase1ScriptWithBody("/tmp/test-activity/legacy", tt.body)
			}
			request, err := parseManagementRequest(strings.NewReader(script))
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseManagementRequest() error = %v, wantErr %t", err, tt.wantErr)
			}
			if !reflect.DeepEqual(request.invocation, tt.want) {
				t.Errorf("invocation = %#v, want %#v", request.invocation, tt.want)
			}
		})
	}
}

func TestSSHBridge_EncodedLargeEnvironmentRoutesAndCachesOnlyInvocation(t *testing.T) {
	const (
		nodeID      = "node-0001"
		activityDir = "/tmp/test-activity/encoded-large"
	)
	handler := &recordingHandler{result: &CommandResult{Stdout: nodeID + "\n", ExitCode: 0}}
	bridge := NewSSHBridge(SSHBridgeConfig{Handler: handler, User: "test", Password: "test"})

	addr, err := bridge.Start()
	if err != nil {
		t.Fatalf("failed to start bridge: %v", err)
	}
	defer bridge.Stop()

	client := newTestSSHClient(t, addr, "test", "test")
	defer client.Close()

	largeValue := strings.Repeat("x", 1792*1024)
	script := encodedPhase1Script(activityDir, "hostname", []testEnvironment{
		{name: "MAESTRO_TARGET_NODE", value: nodeID},
		{name: "MCS_STRESS_PAYLOAD", value: largeValue},
	})
	stdout, stderr, exitCode := runSSHBashScript(t, client, script)
	if exitCode != 0 || stderr != "" || stdout != "0" {
		t.Fatalf("phase one = stdout %q, stderr %q, exit %d; want %q, empty, 0", stdout, stderr, exitCode, "0")
	}
	if handler.callCount != 1 || handler.nodeID != nodeID || handler.command != "hostname" {
		t.Fatalf("handler = calls %d, node %q, command %q", handler.callCount, handler.nodeID, handler.command)
	}

	bridge.mu.Lock()
	cachedCommand := bridge.lastExecutedCommand[activityDir]
	cachedNode := bridge.lastResolvedNode[activityDir]
	bridge.mu.Unlock()
	if cachedCommand != "hostname" || cachedNode != nodeID {
		t.Fatalf("cached invocation = command %q, node %q", cachedCommand, cachedNode)
	}
	if strings.Contains(cachedCommand, "_maestro_environment_decoded") || strings.Contains(cachedCommand, largeValue[:1024]) {
		t.Fatal("cached command retained encoded environment data")
	}

	stdout, stderr, exitCode = runSSHBashScript(t, client, phase2Script(activityDir))
	if exitCode != 0 || stderr != "" || stdout != nodeID+"\n" {
		t.Fatalf("phase two = stdout %q, stderr %q, exit %d", stdout, stderr, exitCode)
	}
}

func TestSSHBridge_StreamsEncodedInvocations(t *testing.T) {
	largeValue := strings.Repeat("x", 1792*1024)
	tests := []struct {
		name        string
		environment []testEnvironment
		mutate      func(string) string
		wantTarget  string
		wantErr     bool
	}{
		{
			name: "large value after target",
			environment: []testEnvironment{
				{name: "MAESTRO_TARGET_NODE", value: "node-0001"},
				{name: "MCS_STRESS_PAYLOAD", value: largeValue},
			},
			wantTarget: "node-0001",
		},
		{
			name: "large value before target",
			environment: []testEnvironment{
				{name: "MCS_STRESS_PAYLOAD", value: largeValue},
				{name: "MAESTRO_TARGET_NODE", value: "node-0001"},
			},
			wantTarget: "node-0001",
		},
		{
			name: "maximum target length",
			environment: []testEnvironment{
				{name: "MAESTRO_TARGET_NODE", value: strings.Repeat("n", maxTargetNodeBytes)},
			},
			wantTarget: strings.Repeat("n", maxTargetNodeBytes),
		},
		{
			name: "oversized target",
			environment: []testEnvironment{
				{name: "MAESTRO_TARGET_NODE", value: strings.Repeat("n", maxTargetNodeBytes+1)},
			},
			wantErr: true,
		},
		{
			name: "no target",
			environment: []testEnvironment{
				{name: "MCS_STRESS_PAYLOAD", value: largeValue},
			},
			wantTarget: "unknown",
		},
		{
			name: "invalid base64",
			environment: []testEnvironment{
				{name: "MAESTRO_TARGET_NODE", value: "node-0001"},
			},
			mutate: func(script string) string {
				return strings.Replace(script, base64.StdEncoding.EncodeToString([]byte("node-0001")), "!", 1)
			},
			wantErr: true,
		},
		{
			name: "line break in encoded value",
			environment: []testEnvironment{
				{name: "MAESTRO_TARGET_NODE", value: "node-0001"},
			},
			mutate: func(script string) string {
				encoded := base64.StdEncoding.EncodeToString([]byte("node-0001"))
				return strings.Replace(script, encoded, encoded[:4]+"\n"+encoded[4:], 1)
			},
			wantErr: true,
		},
		{
			name: "nul in unrelated value",
			environment: []testEnvironment{
				{name: "MAESTRO_TARGET_NODE", value: "node-0001"},
				{name: "INVALID", value: "before\x00after"},
			},
			wantErr: true,
		},
		{
			name: "duplicate export",
			environment: []testEnvironment{
				{name: "MAESTRO_TARGET_NODE", value: "node-0001"},
				{name: "OTHER", value: "value"},
			},
			mutate: func(script string) string {
				return strings.Replace(script, `export -- "OTHER=${2}"`, `export -- "MAESTRO_TARGET_NODE=${2}"`, 1)
			},
			wantErr: true,
		},
		{
			name: "truncated decoder cleanup",
			environment: []testEnvironment{
				{name: "MAESTRO_TARGET_NODE", value: "node-0001"},
			},
			mutate: func(script string) string {
				return strings.Replace(script, "\tunset _maestro_environment_decoded\n", "", 1)
			},
			wantErr: true,
		},
		{
			name: "missing heredoc terminator",
			environment: []testEnvironment{
				{name: "MAESTRO_TARGET_NODE", value: "node-0001"},
			},
			mutate: func(script string) string {
				return strings.TrimSuffix(script, inlinedCommandTerminator+"\n")
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			script := encodedPhase1Script("/tmp/test-activity/streaming", "hostname", tt.environment)
			if tt.mutate != nil {
				script = tt.mutate(script)
			}
			request, err := parseManagementRequest(strings.NewReader(script))
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseManagementRequest() error = %v, wantErr %t", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if request.invocation.targetNode != tt.wantTarget || request.invocation.command != "hostname" {
				t.Fatalf("invocation = %#v, want target %q and command hostname", request.invocation, tt.wantTarget)
			}
			if strings.Contains(request.invocation.command, largeValue[:1024]) || strings.Contains(request.invocation.targetNode, largeValue[:1024]) {
				t.Fatal("parsed request retained the large environment value")
			}
		})
	}
}

func TestSSHBridge_StreamingParserHandlesFragmentedInput(t *testing.T) {
	script := encodedPhase1Script("/tmp/test-activity/fragmented", "hostname", []testEnvironment{
		{name: "PAYLOAD", value: strings.Repeat("x", 4096)},
		{name: "MAESTRO_TARGET_NODE", value: "node-0001"},
	})
	for _, chunkSize := range []int{1, managementParserBufferSize, 997} {
		t.Run(fmt.Sprintf("chunk_%d", chunkSize), func(t *testing.T) {
			request, err := parseManagementRequest(&chunkedReader{data: []byte(script), chunkSize: chunkSize})
			if err != nil {
				t.Fatalf("parseManagementRequest() error = %v", err)
			}
			want := userInvocation{command: "hostname", targetNode: "node-0001", environment: []string{"PAYLOAD=" + strings.Repeat("x", 4096), "MAESTRO_TARGET_NODE=node-0001"}}
			if !reflect.DeepEqual(request.invocation, want) {
				t.Fatalf("invocation = %#v", request.invocation)
			}
		})
	}
}

func TestSSHBridge_StreamsLargeLegacyEnvironment(t *testing.T) {
	body := fmt.Sprintf("export LARGE=%q\nexport MAESTRO_TARGET_NODE=%q\nhostname\n", strings.Repeat("x", 1792*1024), "node-0001")
	request, err := parseManagementRequest(strings.NewReader(phase1ScriptWithBody("/tmp/test-activity/legacy-large", body)))
	if err != nil {
		t.Fatalf("parseManagementRequest() error = %v", err)
	}
	if !reflect.DeepEqual(request.invocation, userInvocation{command: "hostname", targetNode: "node-0001"}) {
		t.Fatalf("invocation = %#v", request.invocation)
	}
}

func TestSSHBridge_EncodedClusterCommandUsesUnknownTarget(t *testing.T) {
	const activityDir = "/tmp/test-activity/encoded-cluster"
	handler := &recordingHandler{result: &CommandResult{Stdout: "nodes", ExitCode: 0}}
	bridge := NewSSHBridge(SSHBridgeConfig{Handler: handler})

	request, err := parseManagementRequest(strings.NewReader(encodedPhase1Script(activityDir, "mcs-list-nodes", nil)))
	if err != nil {
		t.Fatalf("parseManagementRequest() error = %v", err)
	}
	resp := bridge.handlePhase1(request)
	if resp.ExitCode != 0 || resp.Stdout != "0" || resp.Stderr != "" {
		t.Fatalf("phase one = %#v", resp)
	}
	if handler.callCount != 1 || handler.nodeID != "unknown" || handler.command != "mcs-list-nodes" {
		t.Fatalf("handler = calls %d, node %q, command %q", handler.callCount, handler.nodeID, handler.command)
	}
}

func TestSSHBridge_RejectsMalformedEncodedInvocationWithoutState(t *testing.T) {
	const activityDir = "/tmp/test-activity/encoded-malformed"
	handler := &recordingHandler{result: &CommandResult{ExitCode: 0}}
	bridge := NewSSHBridge(SSHBridgeConfig{Handler: handler})

	script := encodedPhase1Script(activityDir, "hostname", []testEnvironment{{
		name:  "MAESTRO_TARGET_NODE",
		value: "node-0001",
	}})
	script = strings.Replace(script, `export -- "MAESTRO_TARGET_NODE=${1}"`, `export -- "MAESTRO_TARGET_NODE=${2}"`, 1)
	if _, err := parseManagementRequest(strings.NewReader(script)); err == nil {
		t.Fatal("parseManagementRequest() succeeded for a malformed export index")
	}
	if handler.callCount != 0 {
		t.Fatalf("handler calls = %d, want 0", handler.callCount)
	}
	if len(bridge.lastExecutedCommand) != 0 || len(bridge.lastResolvedNode) != 0 || len(bridge.lastResult) != 0 {
		t.Fatal("malformed invocation stored phase state")
	}
}

// disconnectOnceHandler drops the first command's session and answers later ones.
type disconnectOnceHandler struct {
	mu    sync.Mutex
	calls int
}

func (h *disconnectOnceHandler) HandleCommand(nodeID, command string) *CommandResult {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls++
	if h.calls == 1 {
		return &CommandResult{Stdout: "dropped", Disconnect: true}
	}
	return &CommandResult{Stdout: "ok\n", ExitCode: 3}
}

func TestSSHBridge_DisconnectDropsSessionWithoutExitStatus(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(client *ssh.Client) error
		want func(t *testing.T, client *ssh.Client)
	}{
		{
			name: "direct",
			run: func(client *ssh.Client) error {
				session, err := client.NewSession()
				if err != nil {
					return err
				}
				defer session.Close()
				return session.Run("hostname")
			},
			want: func(t *testing.T, client *ssh.Client) {
				if stdout, _, exitCode := runSSHCommand(t, client, "hostname"); stdout != "ok\n" || exitCode != 3 {
					t.Fatalf("retry = %q/%d, want ok/3", stdout, exitCode)
				}
			},
		},
		{
			name: "management",
			run: func(client *ssh.Client) error {
				_, _, _, err := executeSSHBashScript(client, phase1Script("node-01", "hostname", "/tmp/test-activity/disconnect"))
				return err
			},
			// The dropped launch is not cached, so the retried launch runs the command.
			want: func(t *testing.T, client *ssh.Client) {
				if stdout, _, _ := runSSHBashScript(t, client, phase1Script("node-01", "hostname", "/tmp/test-activity/disconnect")); stdout != "3" {
					t.Fatalf("retried phase 1 stdout = %q, want exit code marker 3", stdout)
				}
				if stdout, _, _ := runSSHBashScript(t, client, phase2Script("/tmp/test-activity/disconnect")); stdout != "ok\n" {
					t.Fatalf("phase 2 stdout = %q, want ok", stdout)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bridge := NewSSHBridge(SSHBridgeConfig{Handler: &disconnectOnceHandler{}, User: "test", Password: "test"})
			addr, err := bridge.Start()
			if err != nil {
				t.Fatalf("failed to start bridge: %v", err)
			}
			defer bridge.Stop()
			client := newTestSSHClient(t, addr, "test", "test")
			defer client.Close()

			var missing *ssh.ExitMissingError
			if err := tc.run(client); !errors.As(err, &missing) {
				t.Fatalf("first run error = %v, want a missing exit status", err)
			}
			tc.want(t, client)
		})
	}
}

func TestSSHBridge_MultipleNodes(t *testing.T) {
	handler := &stubHandler{
		responses: map[string]*CommandResult{
			"node-01:hostname": {Stdout: "node-01\n", ExitCode: 0},
			"node-02:hostname": {Stdout: "node-02\n", ExitCode: 0},
			"node-03:hostname": {Stdout: "node-03\n", ExitCode: 0},
		},
	}
	bridge := NewSSHBridge(SSHBridgeConfig{
		Handler:  handler,
		User:     "test",
		Password: "test",
	})

	addr, err := bridge.Start()
	if err != nil {
		t.Fatalf("failed to start bridge: %v", err)
	}
	defer bridge.Stop()

	client := newTestSSHClient(t, addr, "test", "test")
	defer client.Close()

	for _, nodeID := range []string{"node-01", "node-02", "node-03"} {
		activityDir := "/tmp/test-activity/" + nodeID
		phase1Stdout, _, phase1ExitCode := runSSHBashScript(t, client, phase1Script(nodeID, "hostname", activityDir))
		if phase1ExitCode != 0 {
			t.Errorf("node %s: phase 1 exit code = %d, want 0", nodeID, phase1ExitCode)
		}
		if phase1Stdout != "0" {
			t.Errorf("node %s: phase 1 stdout = %q, want exit code marker 0", nodeID, phase1Stdout)
		}

		stdout, _, _ := runSSHBashScript(t, client, phase2Script(activityDir))
		expected := nodeID + "\n"
		if stdout != expected {
			t.Errorf("node %s: expected %q, got %q", nodeID, expected, stdout)
		}
	}
}

func TestSSHBridge_ConcurrentLargeEncodedRequests(t *testing.T) {
	handler := &hostnameHandler{}
	bridge := NewSSHBridge(SSHBridgeConfig{
		Handler:  handler,
		User:     "test",
		Password: "test",
	})

	addr, err := bridge.Start()
	if err != nil {
		t.Fatalf("failed to start bridge: %v", err)
	}
	defer bridge.Stop()

	const sessionCount = 4
	sshClients := make([]*ssh.Client, sessionCount)
	for index := range sshClients {
		sshClients[index] = newTestSSHClient(t, addr, "test", "test")
		defer sshClients[index].Close()
	}
	start := make(chan struct{})
	results := make(chan error, sessionCount)
	var sessions sync.WaitGroup
	for clientIndex, client := range sshClients {
		index := clientIndex + 1
		client := client
		sessions.Add(1)
		go func() {
			defer sessions.Done()
			<-start

			nodeID := fmt.Sprintf("node-%04d", index)
			activityDir := fmt.Sprintf("/tmp/test-activity/concurrent-%d", index)
			script := encodedPhase1Script(activityDir, "hostname", []testEnvironment{
				{name: "MAESTRO_TARGET_NODE", value: nodeID},
				{name: "MCS_STRESS_PAYLOAD", value: strings.Repeat("x", 1792*1024)},
			})
			stdout, stderr, exitCode, err := executeSSHBashScript(client, script)
			if err != nil {
				results <- err
				return
			}
			if stdout != "0" || stderr != "" || exitCode != 0 {
				results <- fmt.Errorf("phase one = stdout %q, stderr %q, exit %d", stdout, stderr, exitCode)
				return
			}
			stdout, stderr, exitCode, err = executeSSHBashScript(client, phase2Script(activityDir))
			if err != nil {
				results <- err
				return
			}
			if stdout != nodeID+"\n" || stderr != "" || exitCode != 0 {
				results <- fmt.Errorf("phase two = stdout %q, stderr %q, exit %d", stdout, stderr, exitCode)
				return
			}
			results <- nil
		}()
	}
	close(start)
	sessions.Wait()
	for range sessionCount {
		if err := <-results; err != nil {
			t.Errorf("management session failed: %v", err)
		}
	}
}

func TestSSHBridge_ClosesSilentHandshake(t *testing.T) {
	bridge := NewSSHBridge(SSHBridgeConfig{
		Handler:  &stubHandler{},
		User:     "test",
		Password: "test",
	})
	bridge.idleTimeout = 1 * time.Second

	addr, err := bridge.Start()
	if err != nil {
		t.Fatalf("failed to start bridge: %v", err)
	}
	defer bridge.Stop()

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("failed to dial: %v", err)
	}
	defer conn.Close()

	// Never send the SSH client banner; the bridge must close the connection
	// once the idle deadline fires instead of blocking in the handshake.
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.ReadAll(conn); err != nil {
		t.Fatalf("bridge did not close the silent connection: %v", err)
	}

	client := newTestSSHClient(t, addr, "test", "test")
	defer client.Close()
}

func TestSSHBridge_ClosesAbandonedConnection(t *testing.T) {
	bridge := NewSSHBridge(SSHBridgeConfig{
		Handler:  &stubHandler{},
		User:     "test",
		Password: "test",
	})
	bridge.idleTimeout = 1 * time.Second

	addr, err := bridge.Start()
	if err != nil {
		t.Fatalf("failed to start bridge: %v", err)
	}
	defer bridge.Stop()

	client := newTestSSHClient(t, addr, "test", "test")
	defer client.Close()

	// Stop using the connection without closing it; Wait returns once the
	// bridge tears it down server-side.
	done := make(chan error, 1)
	go func() { done <- client.Wait() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("bridge did not close the abandoned connection")
	}
}

// scriptedListener feeds acceptLoop a fixed sequence of accept errors.
type scriptedListener struct {
	errs  []error
	calls int
}

func (l *scriptedListener) Accept() (net.Conn, error) {
	l.calls++
	if l.calls > len(l.errs) {
		return nil, net.ErrClosed
	}
	return nil, l.errs[l.calls-1]
}

func (l *scriptedListener) Close() error   { return nil }
func (l *scriptedListener) Addr() net.Addr { return &net.TCPAddr{} }

func TestSSHBridge_AcceptLoopRetriesTransientErrors(t *testing.T) {
	ln := &scriptedListener{errs: []error{errors.New("accept: too many open files"), net.ErrClosed}}
	bridge := NewSSHBridge(SSHBridgeConfig{Handler: &stubHandler{}})

	done := make(chan struct{})
	go func() {
		bridge.acceptLoop(ln, nil)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("accept loop did not exit after the listener closed")
	}
	if ln.calls != 2 {
		t.Fatalf("accept calls = %d, want 2 (retry after transient error, exit on closed)", ln.calls)
	}
}

func phase1Script(nodeID, command, activityDir string) string {
	return `#!/bin/bash
# If the cmd.pid file doesn't exist, then the command hasn't been launched yet.
mkdir -p "` + activityDir + `"
nohup setsid sg maestro -c 'stat=$(cat "/proc/$pid/stat"); bash -s; echo $? > "` + activityDir + `/cmd.exit"' > "` + activityDir + `/cmd.out" 2> "` + activityDir + `/cmd.err" <<'INLINED_COMMAND_BODY' &
export MAESTRO_TARGET_NODE="` + nodeID + `"
` + command + `
INLINED_COMMAND_BODY
	`
}

type testEnvironment struct {
	name  string
	value string
}

type chunkedReader struct {
	data      []byte
	offset    int
	chunkSize int
}

func (r *chunkedReader) Read(dst []byte) (int, error) {
	if r.offset == len(r.data) {
		return 0, io.EOF
	}
	size := min(len(dst), r.chunkSize, len(r.data)-r.offset)
	copy(dst, r.data[r.offset:r.offset+size])
	r.offset += size
	return size, nil
}

func phase1ScriptWithBody(activityDir, body string) string {
	return phaseOneMarker + `
mkdir -p "` + activityDir + `"
cat <<'INLINED_COMMAND_BODY' > "` + activityDir + `/cmd.sh"
` + body + `INLINED_COMMAND_BODY
`
}

func encodedPhase1Script(activityDir, command string, environment []testEnvironment) string {
	var script strings.Builder
	fmt.Fprintf(&script, "# If the cmd.pid file doesn't exist, then the command hasn't been launched yet.\nmkdir -p %q\ncat <<'INLINED_COMMAND_BODY' > %q\nset --\n", activityDir, activityDir+"/cmd.sh")
	for _, variable := range environment {
		fmt.Fprintf(&script, `
if ! _maestro_environment_decoded="$(printf '%%s' '%s' | base64 -d && printf x)"; then
	unset _maestro_environment_decoded
	set --
	printf '%%s\n' 'failed to decode command environment' >&2
	exit 1
fi
set -- "$@" "${_maestro_environment_decoded%%x}"
`, base64.StdEncoding.EncodeToString([]byte(variable.value)))
	}
	script.WriteString(`
unset _maestro_environment_decoded
# Export only after every decode succeeds so caller-controlled variables cannot
# change decoder lookup or process behavior.
`)
	for i, variable := range environment {
		fmt.Fprintf(&script, "\nexport -- %q\n", fmt.Sprintf("%s=${%d}", variable.name, i+1))
	}
	fmt.Fprintf(&script, "\nset --\n%s\nINLINED_COMMAND_BODY\n", command)
	return script.String()
}

func phase2Script(activityDir string) string {
	return `#!/bin/bash
# Print the stdout and stderr.
cat "` + activityDir + `/cmd.out"
cat "` + activityDir + `/cmd.err" >&2
`
}
