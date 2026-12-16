// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package simcore

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	cryptorand "crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	// connIdleTimeout reclaims connections with no bytes moving in either
	// direction. A peer that vanishes without closing keeps the connection
	// established (its kernel still ACKs, so TCP keepalive never fires) and
	// would hold transport goroutines and buffers forever; the longest
	// legitimate quiet period on a healthy connection is the 10s stdin read.
	connIdleTimeout = 5 * time.Minute

	// acceptRetryDelay paces retries after transient accept errors such as
	// fd exhaustion, which fail instantly and would otherwise spin the loop.
	acceptRetryDelay = 100 * time.Millisecond

	// Match Remediation Orchestrator's writer chunk and the SSH transport's maximum packet size.
	managementParserBufferSize = 32 * 1024
	// Simulated target nodes follow Remediation Orchestrator's Slurm identifier length limit.
	maxTargetNodeBytes = 253
	// Renderer environments are per-command input, never process-wide state.
	maxCommandEnvironmentBytes = 1 << 20
	// A Go-quoted byte may occupy four bytes, plus the surrounding quotes.
	maxLegacyTargetValueBytes = 2 + 4*maxTargetNodeBytes

	// defaultTargetNode is the target of a direct command that names no node,
	// and unknownTargetNode that of a managed command that names none.
	defaultTargetNode = "default"
	unknownTargetNode = "unknown"
)

// CommandResult is the output of a simulated command execution.
type CommandResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
	// Disconnect drops the session without output or an exit status, as a
	// lost connection would.
	Disconnect bool
}

// CommandHandler resolves a command for a target node and returns simulated output.
// Implementations can read from a state engine, scenario library, or return static responses.
type CommandHandler interface {
	HandleCommand(nodeID, command string) *CommandResult
}

// Environment-aware handlers opt into bounded capture. Ordinary handlers retain
// the streaming parser that discards non-target environment values.
type commandEnvironmentHandler interface {
	NeedsCommandEnvironment() bool
	HandleCommandWithEnvironment(nodeID, command string, environment map[string]string) *CommandResult
}

type userInvocation struct {
	command    string
	targetNode string
}

type managementPhase uint8

const (
	managementPhaseUnknown managementPhase = iota
	managementPhaseLaunch
	managementPhaseCollect
)

type managementRequest struct {
	environment map[string]string
	phase       managementPhase
	activityDir string
	invocation  userInvocation
}

// SSHBridge is a standalone SSH server that routes commands through a CommandHandler.
// It implements Remediation Orchestrator's two-phase SSH execution protocol:
//   - Phase 1 (Launch): extract the command, resolve the target node, return exit code
//   - Phase 2 (Collect): return the cached stdout/stderr for the command
type SSHBridge struct {
	mu       sync.Mutex
	handler  CommandHandler
	listener net.Listener
	Address  string
	logger   *slog.Logger

	bindAddress string
	port        int
	user        string
	password    string
	idleTimeout time.Duration
	forwards    map[string]string

	lastExecutedCommand map[string]string
	lastResolvedNode    map[string]string
	lastResult          map[string]*CommandResult
}

// SSHBridgeConfig holds configuration for starting the SSH bridge.
type SSHBridgeConfig struct {
	// Handler runs commands. Without one the bridge rejects sessions.
	Handler     CommandHandler
	BindAddress string
	Port        int
	User        string
	Password    string
	Logger      *slog.Logger
	// Forwards maps each host:port a client may open a direct-tcpip channel
	// to onto the local address that serves it. Other targets are rejected.
	Forwards map[string]string
}

// NewSSHBridge creates a new SSH bridge wired to the given command handler.
func NewSSHBridge(cfg SSHBridgeConfig) *SSHBridge {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	user := cfg.User
	if user == "" {
		user = "testuser"
	}
	password := cfg.Password
	if password == "" {
		password = "testpassword"
	}
	bindAddress := cfg.BindAddress
	if bindAddress == "" {
		bindAddress = "127.0.0.1"
	}
	return &SSHBridge{
		handler:             cfg.Handler,
		logger:              logger,
		bindAddress:         bindAddress,
		port:                cfg.Port,
		user:                user,
		password:            password,
		idleTimeout:         connIdleTimeout,
		forwards:            cfg.Forwards,
		lastExecutedCommand: make(map[string]string),
		lastResolvedNode:    make(map[string]string),
		lastResult:          make(map[string]*CommandResult),
	}
}

// Start launches the SSH server and returns the address it's listening on.
func (b *SSHBridge) Start() (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.listener != nil {
		return b.Address, nil
	}

	hostKey, err := generateSSHHostKey()
	if err != nil {
		return "", fmt.Errorf("generating host key: %w", err)
	}

	config := &ssh.ServerConfig{
		PasswordCallback: func(conn ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if conn.User() == b.user && string(pass) == b.password {
				return nil, nil
			}
			return nil, fmt.Errorf("password rejected")
		},
	}
	config.AddHostKey(hostKey)

	addr := net.JoinHostPort(b.bindAddress, fmt.Sprintf("%d", b.resolvePort()))
	b.listener, err = net.Listen("tcp", addr)
	if err != nil {
		return "", fmt.Errorf("listening on %s: %w", addr, err)
	}
	b.Address = b.listener.Addr().String()
	b.logger.Info("Maestro Cluster Simulator SSH bridge listening", "address", b.Address)

	go b.acceptLoop(b.listener, config)
	return b.Address, nil
}

// Stop shuts down the SSH server.
func (b *SSHBridge) Stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.listener != nil {
		b.listener.Close()
		b.listener = nil
	}
}

func (b *SSHBridge) resolvePort() int {
	if b.listener != nil {
		return b.listener.Addr().(*net.TCPAddr).Port
	}
	return b.port // 0 means auto-assign
}

func (b *SSHBridge) acceptLoop(ln net.Listener, config *ssh.ServerConfig) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			b.logger.Warn("accept failed", "error", err)
			time.Sleep(acceptRetryDelay)
			continue
		}
		go b.handleConnection(&idleTimeoutConn{Conn: conn, timeout: b.idleTimeout}, config)
	}
}

// idleTimeoutConn advances an absolute deadline on every read and write so a
// blocked SSH transport read eventually fails and tears down the connection's
// handshake, channel, and session goroutines through their existing defers.
type idleTimeoutConn struct {
	net.Conn
	timeout time.Duration
}

func (c *idleTimeoutConn) Read(p []byte) (int, error) {
	c.SetDeadline(time.Now().Add(c.timeout))
	return c.Conn.Read(p)
}

func (c *idleTimeoutConn) Write(p []byte) (int, error) {
	c.SetDeadline(time.Now().Add(c.timeout))
	return c.Conn.Write(p)
}

func (b *SSHBridge) handleConnection(conn net.Conn, config *ssh.ServerConfig) {
	defer conn.Close()

	sshConn, chans, reqs, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	defer sshConn.Close()
	go ssh.DiscardRequests(reqs)

	for newChannel := range chans {
		switch newChannel.ChannelType() {
		case "direct-tcpip":
			go b.forward(newChannel)
		case "session":
			if b.handler == nil {
				newChannel.Reject(ssh.Prohibited, "the bridge has no command handler")
				continue
			}
			channel, requests, err := newChannel.Accept()
			if err != nil {
				continue
			}
			go b.handleSession(channel, requests)
		default:
			newChannel.Reject(ssh.UnknownChannelType, "unsupported channel type")
		}
	}
}

// forward connects a direct-tcpip channel to the local address serving its
// target.
func (b *SSHBridge) forward(newChannel ssh.NewChannel) {
	var target struct {
		Host       string
		Port       uint32
		OriginHost string
		OriginPort uint32
	}
	if err := ssh.Unmarshal(newChannel.ExtraData(), &target); err != nil {
		newChannel.Reject(ssh.ConnectionFailed, "malformed direct-tcpip request")
		return
	}
	address := net.JoinHostPort(target.Host, strconv.FormatUint(uint64(target.Port), 10))
	local, ok := b.forwards[address]
	if !ok {
		newChannel.Reject(ssh.Prohibited, fmt.Sprintf("no forward for %s", address))
		return
	}
	conn, err := net.Dial("tcp", local)
	if err != nil {
		newChannel.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	defer conn.Close()
	channel, requests, err := newChannel.Accept()
	if err != nil {
		return
	}
	defer channel.Close()
	go ssh.DiscardRequests(requests)
	go func() {
		io.Copy(conn, channel)
		conn.(*net.TCPConn).CloseWrite()
	}()
	io.Copy(channel, conn)
}

func (b *SSHBridge) handleSession(channel ssh.Channel, requests <-chan *ssh.Request) {
	defer channel.Close()

	// Direct commands run on the node named by a MAESTRO_TARGET_NODE env
	// request, which clients such as ssh.execute send before exec.
	targetNode := defaultTargetNode
	environmentHandler, supportsEnvironment := b.handler.(commandEnvironmentHandler)
	captureEnvironment := supportsEnvironment && environmentHandler.NeedsCommandEnvironment()
	environment := map[string]string{}
	environmentBytes := 0
	for req := range requests {
		if req.Type == "env" {
			var env struct{ Name, Value string }
			if ssh.Unmarshal(req.Payload, &env) == nil {
				if env.Name == "MAESTRO_TARGET_NODE" {
					targetNode = env.Value
				}
				if captureEnvironment {
					environmentBytes += len(env.Name) + len(env.Value)
					if environmentBytes > maxCommandEnvironmentBytes {
						b.sendExit(channel, 1)
						return
					}
					environment[env.Name] = env.Value
				}
			}
			if req.WantReply {
				req.Reply(true, nil)
			}
			continue
		}
		if req.Type != "exec" {
			if req.WantReply {
				req.Reply(false, nil)
			}
			continue
		}

		var msg struct{ Command string }
		if err := ssh.Unmarshal(req.Payload, &msg); err != nil {
			if req.WantReply {
				req.Reply(false, nil)
			}
			return
		}
		managementSession := msg.Command == "bash -s"
		if req.WantReply {
			req.Reply(true, nil)
		}

		var resp *CommandResult
		if managementSession {
			parsedRequest, err := readManagementRequestWithTimeout(channel, 10*time.Second, captureEnvironment)
			if err != nil {
				b.logger.Warn("stdin read failed", "error", err)
				b.sendExit(channel, 1)
				return
			}
			if captureEnvironment && parsedRequest.phase == managementPhaseLaunch {
				// Explicit exports override session values, as in a real shell.
				for name, value := range environment {
					if _, exists := parsedRequest.environment[name]; !exists {
						parsedRequest.environment[name] = value
					}
				}
				size := 0
				for name, value := range parsedRequest.environment {
					size += len(name) + len(value)
				}
				if size > maxCommandEnvironmentBytes {
					b.sendExit(channel, 1)
					return
				}
			}
			resp = b.handleManagementRequest(parsedRequest)
		} else {
			resp = b.handleDirectCommand(targetNode, msg.Command, environment)
		}
		if resp.Disconnect {
			return
		}

		if resp.Stdout != "" {
			channel.Write([]byte(resp.Stdout))
		}
		if resp.Stderr != "" {
			channel.Stderr().Write([]byte(resp.Stderr))
		}
		b.sendExit(channel, resp.ExitCode)
		channel.CloseWrite()
		return
	}
}

func (b *SSHBridge) handleManagementRequest(request managementRequest) *CommandResult {
	switch request.phase {
	case managementPhaseLaunch:
		return b.handlePhase1(request)
	case managementPhaseCollect:
		return b.handlePhase2(request)
	default:
		return &CommandResult{Stderr: "unknown management script", ExitCode: 1}
	}
}

func (b *SSHBridge) handlePhase1(request managementRequest) *CommandResult {
	b.mu.Lock()
	if existing := b.lastResult[request.activityDir]; existing != nil {
		b.mu.Unlock()
		return &CommandResult{
			Stdout:   fmt.Sprintf("%d", existing.ExitCode),
			ExitCode: 0,
		}
	}
	b.mu.Unlock()

	b.logger.Debug("phase 1", "node", request.invocation.targetNode, "command", request.invocation.command)

	resp := b.command(request.invocation.targetNode, request.invocation.command, request.environment)
	if resp.Disconnect {
		return resp
	}

	b.mu.Lock()
	if b.lastResult[request.activityDir] == nil {
		b.lastExecutedCommand[request.activityDir] = request.invocation.command
		b.lastResolvedNode[request.activityDir] = request.invocation.targetNode
		b.lastResult[request.activityDir] = resp
	}
	b.mu.Unlock()

	return &CommandResult{
		Stdout:   fmt.Sprintf("%d", resp.ExitCode),
		ExitCode: 0,
	}
}

func (b *SSHBridge) handlePhase2(request managementRequest) *CommandResult {
	b.mu.Lock()
	resp := b.lastResult[request.activityDir]
	delete(b.lastExecutedCommand, request.activityDir)
	delete(b.lastResolvedNode, request.activityDir)
	delete(b.lastResult, request.activityDir)
	b.mu.Unlock()

	if resp == nil {
		return &CommandResult{ExitCode: 0}
	}

	return &CommandResult{
		Stdout:   resp.Stdout,
		Stderr:   resp.Stderr,
		ExitCode: 0, // SSH session succeeds; actual exit code was in phase 1
	}
}

func (b *SSHBridge) command(target, command string, environment map[string]string) *CommandResult {
	if handler, ok := b.handler.(commandEnvironmentHandler); ok {
		return handler.HandleCommandWithEnvironment(target, command, environment)
	}
	return b.handler.HandleCommand(target, command)
}

func (b *SSHBridge) handleDirectCommand(targetNode, command string, environments ...map[string]string) *CommandResult {
	var environment map[string]string
	if len(environments) > 0 {
		environment = environments[0]
	}
	command = strings.TrimSpace(command)
	command, compressOutput := unwrapGzipPipeline(command)
	resp := b.command(targetNode, command, environment)
	if !compressOutput || resp.Disconnect {
		return resp
	}

	var stdout bytes.Buffer
	writer := gzip.NewWriter(&stdout)
	if _, err := writer.Write([]byte(resp.Stdout)); err != nil {
		return &CommandResult{Stderr: fmt.Sprintf("compressing command output: %v", err), ExitCode: 1}
	}
	if err := writer.Close(); err != nil {
		return &CommandResult{Stderr: fmt.Sprintf("compressing command output: %v", err), ExitCode: 1}
	}

	return &CommandResult{
		Stdout:   stdout.String(),
		Stderr:   resp.Stderr,
		ExitCode: resp.ExitCode,
	}
}

func unwrapGzipPipeline(command string) (string, bool) {
	const (
		prefix = "bash -o pipefail -c '"
		suffix = " | gzip -c'"
	)
	if !strings.HasPrefix(command, prefix) || !strings.HasSuffix(command, suffix) {
		return command, false
	}

	inner := strings.TrimSuffix(strings.TrimPrefix(command, prefix), suffix)
	if inner == "" {
		return command, false
	}
	// Bash removes this outer quote escaping before interpreting the command.
	return strings.ReplaceAll(inner, `'\''`, "'"), true
}

func readManagementRequestWithTimeout(r io.Reader, timeout time.Duration, captureEnvironment ...bool) (managementRequest, error) {
	type result struct {
		request managementRequest
		err     error
	}
	ch := make(chan result, 1)
	go func() {
		request, err := parseManagementRequest(r, captureEnvironment...)
		ch <- result{request: request, err: err}
	}()
	select {
	case res := <-ch:
		if res.err != nil {
			return managementRequest{}, res.err
		}
		return res.request, nil
	case <-time.After(timeout):
		return managementRequest{}, fmt.Errorf("stdin read timed out after %s (client may not have closed stdin)", timeout)
	}
}

func (b *SSHBridge) sendExit(channel ssh.Channel, code int) {
	channel.SendRequest("exit-status", false, ssh.Marshal(&struct{ uint32 }{uint32(code)}))
}

const (
	phaseOneMarker                 = "# If the cmd.pid file doesn't exist, then the command hasn't been launched yet."
	phaseTwoMarker                 = "# Print the stdout and stderr."
	inlinedCommandMarker           = "<<'INLINED_COMMAND_BODY'"
	inlinedCommandTerminator       = "INLINED_COMMAND_BODY"
	encodedEnvironmentStart        = "set --"
	encodedEnvironmentDecoderStart = `if ! _maestro_environment_decoded="$(printf '%s' '`
	encodedEnvironmentDecoderEnd   = ` | base64 -d && printf x)"; then
`
)

var encodedEnvironmentExportPattern = regexp.MustCompile(`^export -- "([A-Za-z_][A-Za-z0-9_]*)=\$\{([1-9][0-9]*)\}"$`)

type managementScriptParser struct {
	reader           *bufio.Reader
	environment      map[string]string
	environmentBytes int
}

type targetCandidate struct {
	value     []byte
	oversized bool
}

func parseManagementRequest(r io.Reader, captureEnvironment ...bool) (managementRequest, error) {
	parser := managementScriptParser{reader: bufio.NewReaderSize(r, managementParserBufferSize)}
	if len(captureEnvironment) > 0 && captureEnvironment[0] {
		parser.environment = map[string]string{}
	}
	request := managementRequest{activityDir: "unknown_activity_dir"}

	for {
		line, err := parser.readStructuralLine()
		if errors.Is(err, io.EOF) {
			if request.phase == managementPhaseCollect {
				return request, nil
			}
			return managementRequest{}, fmt.Errorf("unknown management script")
		}
		if err != nil {
			return managementRequest{}, fmt.Errorf("reading management script: %w", err)
		}

		switch {
		case strings.Contains(line, phaseOneMarker):
			if request.phase != managementPhaseUnknown && request.phase != managementPhaseLaunch {
				return managementRequest{}, fmt.Errorf("conflicting management phases")
			}
			request.phase = managementPhaseLaunch
		case strings.Contains(line, phaseTwoMarker):
			if request.phase != managementPhaseUnknown && request.phase != managementPhaseCollect {
				return managementRequest{}, fmt.Errorf("conflicting management phases")
			}
			request.phase = managementPhaseCollect
		}

		if activityDir, ok := extractActivityDirFromLine(line); ok {
			request.activityDir = activityDir
		}
		if !strings.Contains(line, inlinedCommandMarker) {
			continue
		}
		if request.phase != managementPhaseLaunch {
			return managementRequest{}, fmt.Errorf("inlined command in unknown management script")
		}

		invocation, err := parser.parseUserInvocation()
		if err != nil {
			return managementRequest{}, err
		}
		if _, err := io.Copy(io.Discard, parser.reader); err != nil {
			return managementRequest{}, fmt.Errorf("draining management script: %w", err)
		}
		request.invocation = invocation
		request.environment = parser.environment
		return request, nil
	}
}

func (p *managementScriptParser) parseUserInvocation() (userInvocation, error) {
	encoded, err := p.hasPrefix(encodedEnvironmentStart + "\n")
	if err != nil {
		return userInvocation{}, fmt.Errorf("reading inlined command: %w", err)
	}
	if encoded {
		return p.parseEncodedUserInvocation()
	}
	return p.parseLegacyUserInvocation()
}

func (p *managementScriptParser) parseEncodedUserInvocation() (userInvocation, error) {
	if err := p.expectLine(encodedEnvironmentStart); err != nil {
		return userInvocation{}, err
	}

	var candidates []targetCandidate
	for {
		if err := p.skipEmptyLines(); err != nil {
			return userInvocation{}, err
		}
		decoder, err := p.hasPrefix(encodedEnvironmentDecoderStart)
		if err != nil {
			return userInvocation{}, err
		}
		if !decoder {
			break
		}

		candidate, err := p.readEncodedEnvironmentValue()
		if err != nil {
			return userInvocation{}, err
		}
		candidates = append(candidates, candidate)
		for _, line := range []string{
			"\tunset _maestro_environment_decoded",
			"\tset --",
			"\tprintf '%s\\n' 'failed to decode command environment' >&2",
			"\texit 1",
			"fi",
			`set -- "$@" "${_maestro_environment_decoded%x}"`,
		} {
			if err := p.expectLine(line); err != nil {
				return userInvocation{}, fmt.Errorf("malformed encoded environment decoder: %w", err)
			}
		}
	}

	for _, line := range []string{
		"unset _maestro_environment_decoded",
		"# Export only after every decode succeeds so caller-controlled variables cannot",
		"# change decoder lookup or process behavior.",
	} {
		if err := p.expectLine(line); err != nil {
			return userInvocation{}, fmt.Errorf("malformed encoded environment export header: %w", err)
		}
	}

	targetValueIndex := -1
	seenNames := make(map[string]struct{}, len(candidates))
	exportCount := 0
	for {
		if err := p.skipEmptyLines(); err != nil {
			return userInvocation{}, err
		}
		line, err := p.readStructuralLine()
		if err != nil {
			return userInvocation{}, fmt.Errorf("malformed encoded environment export section: %w", err)
		}
		if line == encodedEnvironmentStart {
			break
		}

		match := encodedEnvironmentExportPattern.FindStringSubmatch(line)
		if match == nil {
			return userInvocation{}, fmt.Errorf("malformed encoded environment export")
		}
		valueIndex, err := strconv.Atoi(match[2])
		if err != nil || valueIndex != exportCount+1 {
			return userInvocation{}, fmt.Errorf("malformed encoded environment export index")
		}
		if _, exists := seenNames[match[1]]; exists {
			return userInvocation{}, fmt.Errorf("duplicate encoded environment export")
		}
		seenNames[match[1]] = struct{}{}
		if p.environment != nil {
			p.environmentBytes += len(match[1])
			if p.environmentBytes > maxCommandEnvironmentBytes {
				return userInvocation{}, fmt.Errorf("command environment exceeds %d bytes", maxCommandEnvironmentBytes)
			}
			if valueIndex > len(candidates) {
				return userInvocation{}, fmt.Errorf("malformed encoded environment export index")
			}
			candidate := candidates[valueIndex-1]
			if candidate.oversized {
				return userInvocation{}, fmt.Errorf("command environment exceeds %d bytes", maxCommandEnvironmentBytes)
			}
			p.environment[match[1]] = string(candidate.value)
		}
		if match[1] == "MAESTRO_TARGET_NODE" {
			targetValueIndex = valueIndex - 1
		}
		exportCount++
	}
	if exportCount != len(candidates) {
		return userInvocation{}, fmt.Errorf("malformed encoded environment export section")
	}

	command, err := p.readUserCommand()
	if err != nil {
		return userInvocation{}, fmt.Errorf("empty encoded user command: %w", err)
	}

	targetNode := unknownTargetNode
	if targetValueIndex >= 0 {
		candidate := candidates[targetValueIndex]
		if candidate.oversized || len(candidate.value) > maxTargetNodeBytes {
			return userInvocation{}, fmt.Errorf("encoded target node exceeds %d bytes", maxTargetNodeBytes)
		}
		if len(candidate.value) > 0 {
			targetNode = string(candidate.value)
		}
	}
	return userInvocation{command: command, targetNode: targetNode}, nil
}

func (p *managementScriptParser) readEncodedEnvironmentValue() (targetCandidate, error) {
	if err := p.consumeExact(encodedEnvironmentDecoderStart); err != nil {
		return targetCandidate{}, fmt.Errorf("malformed encoded environment decoder: %w", err)
	}

	token := &quotedTokenReader{reader: p.reader}
	sink := targetCandidateSink{limit: maxTargetNodeBytes}
	if p.environment != nil {
		sink.limit = maxCommandEnvironmentBytes - p.environmentBytes
	}
	decoder := base64.NewDecoder(base64.StdEncoding, token)
	if _, err := io.Copy(&sink, decoder); err != nil {
		return targetCandidate{}, fmt.Errorf("malformed encoded environment value: %w", err)
	}
	if err := p.consumeExact(encodedEnvironmentDecoderEnd); err != nil {
		return targetCandidate{}, fmt.Errorf("malformed encoded environment decoder: %w", err)
	}
	if p.environment != nil {
		if sink.candidate.oversized {
			return targetCandidate{}, fmt.Errorf("command environment exceeds %d bytes", maxCommandEnvironmentBytes)
		}
		p.environmentBytes += len(sink.candidate.value)
	}
	return sink.candidate, nil
}

type quotedTokenReader struct {
	reader  *bufio.Reader
	pending []byte
	done    bool
	err     error
}

func (r *quotedTokenReader) Read(dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	for len(r.pending) == 0 {
		if r.err != nil {
			return 0, r.err
		}
		if r.done {
			return 0, io.EOF
		}

		fragment, err := r.reader.ReadSlice('\'')
		if bytes.ContainsAny(fragment, "\r\n") {
			r.err = fmt.Errorf("encoded environment value crossed a line boundary")
			continue
		}
		switch {
		case err == nil:
			r.done = true
			r.pending = fragment[:len(fragment)-1]
		case errors.Is(err, bufio.ErrBufferFull):
			r.pending = fragment
		case errors.Is(err, io.EOF):
			r.err = io.ErrUnexpectedEOF
		default:
			r.err = err
		}
	}

	written := copy(dst, r.pending)
	r.pending = r.pending[written:]
	return written, nil
}

type targetCandidateSink struct {
	candidate targetCandidate
	limit     int
}

func (s *targetCandidateSink) Write(decoded []byte) (int, error) {
	if bytes.IndexByte(decoded, 0) >= 0 {
		return 0, fmt.Errorf("encoded environment value contains NUL")
	}
	if !s.candidate.oversized {
		retain := min(len(decoded), s.limit+1-len(s.candidate.value))
		s.candidate.value = append(s.candidate.value, decoded[:retain]...)
		if len(s.candidate.value) > s.limit {
			s.candidate.value = nil
			s.candidate.oversized = true
		}
	}
	return len(decoded), nil
}

func (p *managementScriptParser) parseLegacyUserInvocation() (userInvocation, error) {
	targetNode := unknownTargetNode
	for {
		if err := p.skipEmptyLines(); err != nil {
			return userInvocation{}, err
		}
		if err := p.skipHorizontalSpace(); err != nil {
			return userInvocation{}, err
		}
		blank, err := p.consumeBlankLine()
		if err != nil {
			return userInvocation{}, err
		}
		if blank {
			continue
		}

		exported, err := p.hasPrefix("export ")
		if err != nil {
			return userInvocation{}, err
		}
		if !exported {
			break
		}
		name, value, oversized, err := p.readLegacyExport()
		if err != nil {
			return userInvocation{}, err
		}
		if p.environment != nil {
			if oversized {
				return userInvocation{}, fmt.Errorf("command environment exceeds %d bytes", maxCommandEnvironmentBytes)
			}
			text := string(value)
			if unquoted, err := strconv.Unquote(text); err == nil {
				text = unquoted
			}
			p.environmentBytes += len(name) + len(text)
			if p.environmentBytes > maxCommandEnvironmentBytes {
				return userInvocation{}, fmt.Errorf("command environment exceeds %d bytes", maxCommandEnvironmentBytes)
			}
			p.environment[name] = text
		}
		if name != "MAESTRO_TARGET_NODE" {
			continue
		}
		if oversized {
			return userInvocation{}, fmt.Errorf("legacy target node exceeds %d bytes", maxTargetNodeBytes)
		}
		target := strings.TrimSpace(string(value))
		if unquoted, err := strconv.Unquote(target); err == nil {
			target = unquoted
		}
		if len(target) > maxTargetNodeBytes || strings.IndexByte(target, 0) >= 0 {
			return userInvocation{}, fmt.Errorf("unsupported legacy target node")
		}
		if target != "" {
			targetNode = target
		}
	}

	command, err := p.readUserCommand()
	if err != nil {
		return userInvocation{}, fmt.Errorf("empty legacy user command: %w", err)
	}
	return userInvocation{command: command, targetNode: targetNode}, nil
}

func (p *managementScriptParser) readLegacyExport() (string, []byte, bool, error) {
	if err := p.consumeExact("export "); err != nil {
		return "", nil, false, err
	}
	name, err := p.readUntil('=')
	if err != nil || len(name) == 0 {
		return "", nil, false, fmt.Errorf("malformed legacy environment export")
	}

	capture := p.environment != nil || string(name) == "MAESTRO_TARGET_NODE"
	value, oversized, err := p.readLegacyValue(capture)
	if err != nil {
		return "", nil, false, err
	}
	return string(name), value, oversized, nil
}

func (p *managementScriptParser) readLegacyValue(capture bool) ([]byte, bool, error) {
	var retained []byte
	limit := maxLegacyTargetValueBytes
	if p.environment != nil {
		limit = 4 * maxCommandEnvironmentBytes
	}
	oversized := false
	for {
		fragment, err := p.reader.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			if capture {
				retained, oversized = retainBounded(retained, fragment, oversized, limit)
			}
			continue
		}
		if err == nil {
			fragment = fragment[:len(fragment)-1]
		} else if !errors.Is(err, io.EOF) {
			return nil, false, err
		}
		if capture {
			retained, oversized = retainBounded(retained, fragment, oversized, limit)
		}
		return retained, oversized, nil
	}
}

func retainBounded(retained, fragment []byte, oversized bool, limit int) ([]byte, bool) {
	if oversized {
		return retained, true
	}
	keep := min(len(fragment), limit+1-len(retained))
	retained = append(retained, fragment[:keep]...)
	if len(retained) > limit {
		return nil, true
	}
	return retained, false
}

func (p *managementScriptParser) readUserCommand() (string, error) {
	var command strings.Builder
	for {
		line, err := p.readLine()
		if err != nil {
			return "", fmt.Errorf("inlined command terminator not found: %w", err)
		}
		if line == inlinedCommandTerminator {
			break
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if command.Len() > 0 {
			command.WriteByte('\n')
		}
		command.WriteString(line)
	}
	if command.Len() == 0 {
		return "", fmt.Errorf("command is empty")
	}
	return command.String(), nil
}

func (p *managementScriptParser) readStructuralLine() (string, error) {
	line, err := p.reader.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return "", fmt.Errorf("management script line exceeds %d bytes", managementParserBufferSize)
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if errors.Is(err, io.EOF) && len(line) == 0 {
		return "", io.EOF
	}
	if len(line) > 0 && line[len(line)-1] == '\n' {
		line = line[:len(line)-1]
	}
	return string(line), nil
}

func (p *managementScriptParser) readLine() (string, error) {
	var line strings.Builder
	for {
		fragment, err := p.reader.ReadSlice('\n')
		line.Write(fragment)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		if errors.Is(err, io.EOF) && line.Len() == 0 {
			return "", io.EOF
		}
		value := line.String()
		value = strings.TrimSuffix(value, "\n")
		return value, nil
	}
}

func (p *managementScriptParser) readUntil(delimiter byte) ([]byte, error) {
	value, err := p.reader.ReadSlice(delimiter)
	if err != nil {
		return nil, err
	}
	value = value[:len(value)-1]
	if bytes.ContainsAny(value, "\r\n") {
		return nil, fmt.Errorf("delimiter crossed a line boundary")
	}
	return value, nil
}

func (p *managementScriptParser) expectLine(expected string) error {
	line, err := p.readStructuralLine()
	if err != nil {
		return err
	}
	if line != expected {
		return fmt.Errorf("unexpected management script line")
	}
	return nil
}

func (p *managementScriptParser) skipEmptyLines() error {
	for {
		value, err := p.reader.Peek(1)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if value[0] != '\n' {
			return nil
		}
		if _, err := p.reader.Discard(1); err != nil {
			return err
		}
	}
}

func (p *managementScriptParser) skipHorizontalSpace() error {
	for {
		value, err := p.reader.Peek(1)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if value[0] != ' ' && value[0] != '\t' {
			return nil
		}
		if _, err := p.reader.Discard(1); err != nil {
			return err
		}
	}
}

func (p *managementScriptParser) consumeBlankLine() (bool, error) {
	value, err := p.reader.Peek(1)
	if errors.Is(err, io.EOF) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if value[0] != '\n' {
		return false, nil
	}
	_, err = p.reader.Discard(1)
	return true, err
}

func (p *managementScriptParser) hasPrefix(prefix string) (bool, error) {
	value, err := p.reader.Peek(len(prefix))
	if errors.Is(err, io.EOF) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return string(value) == prefix, nil
}

func (p *managementScriptParser) consumeExact(expected string) error {
	value, err := p.reader.Peek(len(expected))
	if err != nil {
		return err
	}
	if string(value) != expected {
		return fmt.Errorf("unexpected management script content")
	}
	_, err = p.reader.Discard(len(expected))
	return err
}

func extractActivityDirFromLine(line string) (string, bool) {
	if start := strings.Index(line, `cat "`); start >= 0 {
		// The launch line also cats other files, such as /proc/$pid/stat.
		path, _, _ := strings.Cut(line[start+len(`cat "`):], `"`)
		if dir, ok := strings.CutSuffix(path, "/cmd.out"); ok && dir != "" {
			return dir, true
		}
	}
	if start := strings.Index(line, `mkdir -p "`); start >= 0 {
		value := line[start+len(`mkdir -p "`):]
		if end := strings.IndexByte(value, '"'); end > 0 {
			return value[:end], true
		}
	}
	return "", false
}

func generateSSHHostKey() (ssh.Signer, error) {
	_, privateKey, err := ed25519.GenerateKey(cryptorand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generating host key: %w", err)
	}
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		return nil, fmt.Errorf("creating signer: %w", err)
	}
	return signer, nil
}
