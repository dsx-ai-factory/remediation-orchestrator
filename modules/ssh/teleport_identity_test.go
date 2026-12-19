// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"reflect"
	"strings"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"golang.org/x/crypto/ssh"
)

func TestTeleportAccessFor(t *testing.T) {
	sa := &sshActivities{config: ModuleConfig{
		User: "svc-automation",
		Teleport: TeleportConfig{
			IdentityPath: "/etc/tbot/default/identity",
			Labels:       map[string]string{"cluster": "c1"},
			Identities: map[string]TeleportIdentity{
				"readonly": {IdentityPath: "/etc/tbot/readonly/identity", User: "svc-read"},
				"other":    {IdentityPath: "/etc/tbot/other/identity", Labels: map[string]string{"cluster": "c2"}},
				"nolabels": {IdentityPath: "/etc/tbot/nolabels/identity", Labels: map[string]string{}},
			},
		},
	}}
	tests := []struct {
		name    string
		ctx     context.Context
		want    teleportAccess
		wantErr string
	}{
		{
			name: "no name keeps the module's identity and leaves the login to the caller",
			ctx:  context.Background(),
			want: teleportAccess{identityPath: "/etc/tbot/default/identity", labels: map[string]string{"cluster": "c1"}},
		},
		{
			name: "a named identity brings its file and login and inherits the module's labels",
			ctx:  withTeleportIdentity(context.Background(), "readonly"),
			want: teleportAccess{name: "readonly", identityPath: "/etc/tbot/readonly/identity", user: "svc-read", labels: map[string]string{"cluster": "c1"}},
		},
		{
			name: "labels of the identity replace the module's",
			ctx:  withTeleportIdentity(context.Background(), "other"),
			want: teleportAccess{name: "other", identityPath: "/etc/tbot/other/identity", labels: map[string]string{"cluster": "c2"}},
		},
		{
			name: "an empty label set turns the filter off for the identity",
			ctx:  withTeleportIdentity(context.Background(), "nolabels"),
			want: teleportAccess{name: "nolabels", identityPath: "/etc/tbot/nolabels/identity", labels: map[string]string{}},
		},
		{
			name:    "an undeclared name is refused",
			ctx:     withTeleportIdentity(context.Background(), "missing"),
			wantErr: "teleport.identities.missing not declared",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := sa.teleportAccessFor(tt.ctx)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("teleportAccessFor() error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("teleportAccessFor() error = %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("teleportAccessFor() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestModuleConfigRejectsTeleportIdentityWithoutFile(t *testing.T) {
	config := ModuleConfig{User: "svc-automation", AllowInsecureHostKey: true, Teleport: TeleportConfig{
		Identities: map[string]TeleportIdentity{"readonly": {User: "svc-read"}},
	}}
	err := config.Validate()
	if err == nil || !strings.Contains(err.Error(), "teleport.identities.readonly.identity_path is required") {
		t.Fatalf("Validate() error = %v, want the missing identity_path named", err)
	}
	config.Teleport.Identities["readonly"] = TeleportIdentity{IdentityPath: "/etc/tbot/readonly/identity", User: "svc-read"}
	if err = config.Validate(); err != nil {
		t.Fatalf("Validate() error = %v, want a complete identity accepted", err)
	}
	normalized, err := config.normalize()
	if err != nil {
		t.Fatalf("normalize() error = %v", err)
	}
	if got := normalized.Teleport.Identities["readonly"].User; got != "svc-read" {
		t.Fatalf("normalized identity login = %q, want svc-read", got)
	}
}

func TestCheckAllowedHost(t *testing.T) {
	if err := checkAllowedHost("gpu-node-02", nil); err != nil {
		t.Fatalf("no bound: error = %v, want none", err)
	}
	if err := checkAllowedHost("gpu-node-02", []string{"login-01", "gpu-node-02"}); err != nil {
		t.Fatalf("host in the bound: error = %v, want none", err)
	}
	err := checkAllowedHost("gpu-node-03", []string{"login-01", "gpu-node-02"})
	if err == nil || !strings.Contains(err.Error(), `host "gpu-node-03" is outside the hosts this call is bound to (login-01, gpu-node-02)`) {
		t.Fatalf("host outside the bound: error = %v", err)
	}
}

func TestDescribeTeleportHandshakeError(t *testing.T) {
	if err := describeTeleportHandshakeError(nil, "svc-read", "readonly"); err != nil {
		t.Fatalf("nil error = %v, want nil", err)
	}
	other := errors.New("ssh: handshake failed: EOF")
	if err := describeTeleportHandshakeError(other, "svc-read", "readonly"); !errors.Is(err, other) || err.Error() != other.Error() {
		t.Fatalf("an error that is not a refusal = %v, want it unchanged", err)
	}
	refused := errors.New("ssh: handshake failed: ssh: unable to authenticate, attempted methods [none publickey], no supported methods remain")
	named := describeTeleportHandshakeError(refused, "svc-read", "readonly")
	if !errors.Is(named, refused) || !strings.Contains(named.Error(), `access denied by Teleport: the role of Teleport identity "readonly" does not allow this host as login "svc-read"`) {
		t.Fatalf("a refusal with a named identity = %v", named)
	}
	module := describeTeleportHandshakeError(refused, "svc-automation", "")
	if !strings.Contains(module.Error(), "the role of the module's Teleport identity does not allow this host") {
		t.Fatalf("a refusal with the module's identity = %v", module)
	}
}

func TestParseTeleportSessionID(t *testing.T) {
	tests := []struct {
		payload string
		want    string
		ok      bool
	}{
		{payload: "f9f39d07-ce8f-403f-b39b-204733828a4c", want: "f9f39d07-ce8f-403f-b39b-204733828a4c", ok: true},
		{payload: ""},
		{payload: "has space"},
		{payload: "line\nbreak"},
		{payload: strings.Repeat("a", maxTeleportSessionIDLength+1)},
	}
	for _, tt := range tests {
		got, ok := parseTeleportSessionID([]byte(tt.payload))
		if got != tt.want || ok != tt.ok {
			t.Errorf("parseTeleportSessionID(%q) = %q, %v, want %q, %v", tt.payload, got, ok, tt.want, tt.ok)
		}
	}
}

// startSessionIDTestServer serves one SSH connection on a loopback listener. On every session
// channel it sends the given announcements the way a Teleport node does, then answers one exec
// request with a line of output and exit status 3.
func startSessionIDTestServer(t *testing.T, announcements ...string) string {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error = %v", err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatalf("NewSignerFromKey() error = %v", err)
	}
	serverConfig := &ssh.ServerConfig{NoClientAuth: true}
	serverConfig.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		netConn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		serverConn, channels, requests, handshakeErr := ssh.NewServerConn(netConn, serverConfig)
		if handshakeErr != nil {
			return
		}
		defer serverConn.Close()
		go ssh.DiscardRequests(requests)
		for newChannel := range channels {
			if newChannel.ChannelType() != "session" {
				_ = newChannel.Reject(ssh.UnknownChannelType, "session channels only")
				continue
			}
			channel, channelRequests, channelErr := newChannel.Accept()
			if channelErr != nil {
				return
			}
			for _, announcement := range announcements {
				_, _ = channel.SendRequest(teleportCurrentSessionIDRequest, false, []byte(announcement))
			}
			go func() {
				for request := range channelRequests {
					if request.Type != "exec" {
						_ = request.Reply(false, nil)
						continue
					}
					_ = request.Reply(true, nil)
					_, _ = channel.Write([]byte("ran\n"))
					_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{3}))
					_ = channel.Close()
				}
			}()
		}
	}()
	return listener.Addr().String()
}

func dialSessionIDTestClient(t *testing.T, address string, wrap bool) *ssh.Client {
	t.Helper()
	netConn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatalf("Dial() error = %v", err)
	}
	conn, channels, requests, err := ssh.NewClientConn(netConn, address, &ssh.ClientConfig{
		User:            "svc-read",
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // a loopback test server with a throwaway key
	})
	if err != nil {
		t.Fatalf("NewClientConn() error = %v", err)
	}
	var client *ssh.Client
	if wrap {
		client = ssh.NewClient(newSessionIDConn(conn), channels, requests)
	} else {
		client = ssh.NewClient(conn, channels, requests)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func runSessionIDTestCommand(t *testing.T, client *ssh.Client) {
	t.Helper()
	session, err := client.NewSession()
	if err != nil {
		t.Fatalf("NewSession() error = %v", err)
	}
	defer session.Close()
	output, err := session.Output("uptime")
	exitErr, isExit := err.(*ssh.ExitError)
	if !isExit || exitErr.ExitStatus() != 3 {
		t.Fatalf("Output() error = %v, want the command's exit status 3 passed through", err)
	}
	if string(output) != "ran\n" {
		t.Fatalf("Output() = %q, want the command's output passed through", output)
	}
}

func TestSessionIDConnKeepsAnnouncedSessionID(t *testing.T) {
	const sessionID = "f9f39d07-ce8f-403f-b39b-204733828a4c"
	client := dialSessionIDTestClient(t, startSessionIDTestServer(t, sessionID), true)
	runSessionIDTestCommand(t, client)
	if got := teleportSessionIDOf(client); got != sessionID {
		t.Fatalf("teleportSessionIDOf() = %q, want %q", got, sessionID)
	}
}

func TestSessionIDConnIgnoresMalformedAnnouncement(t *testing.T) {
	client := dialSessionIDTestClient(t, startSessionIDTestServer(t, "not a session id\n"), true)
	runSessionIDTestCommand(t, client)
	if got := teleportSessionIDOf(client); got != "" {
		t.Fatalf("teleportSessionIDOf() = %q, want none for a malformed announcement", got)
	}
}

func TestTeleportSessionIDOfPlainConnection(t *testing.T) {
	client := dialSessionIDTestClient(t, startSessionIDTestServer(t, "f9f39d07-ce8f-403f-b39b-204733828a4c"), false)
	runSessionIDTestCommand(t, client)
	if got := teleportSessionIDOf(client); got != "" {
		t.Fatalf("teleportSessionIDOf() = %q, want none on a connection that is not wrapped", got)
	}
	if got := teleportSessionIDOf(nil); got != "" {
		t.Fatalf("teleportSessionIDOf(nil) = %q, want none", got)
	}
}

func TestExecuteStarlarkBindingTeleportIdentity(t *testing.T) {
	module := newStarlarkBindingTestModuleWithConfig(t, &ModuleConfig{
		User:                 "test",
		AllowInsecureHostKey: true,
		Teleport: TeleportConfig{Identities: map[string]TeleportIdentity{
			"readonly": {IdentityPath: "/etc/tbot/readonly/identity", User: "svc-read"},
		}},
	})
	runtime, session := loadStarlarkBindingTestScript(t, module, `
def main():
    plain = ssh.execute("legacy.example", "true")
    if plain.teleport_session_id != "":
        fail("a call without a Teleport identity carries a session id: " + plain.teleport_session_id)
    bound = ["login-01", "gpu-node-02"]
    result = ssh.execute("gpu-node-02", "uptime", teleport_identity = "readonly", allowed_hosts = bound)
    if result.teleport_session_id != "f9f39d07-ce8f-403f-b39b-204733828a4c":
        fail("session id not passed to the script: " + result.teleport_session_id)
    outside = ssh.execute("gpu-node-03", "uptime", teleport_identity = "readonly", allowed_hosts = bound, maestro = {"use_result": True})
    if not outside.is_err() or "outside the hosts this call is bound to" not in str(outside.error):
        fail("a host outside the bound was not refused")
    unknown = ssh.execute("gpu-node-02", "uptime", teleport_identity = "wide", maestro = {"use_result": True})
    if not unknown.is_err() or "teleport.identities.wide not declared" not in str(unknown.error):
        fail("an undeclared identity was not refused")
`)

	var captured []executeActivityArgs
	environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	environment.RegisterActivityWithOptions(
		func(_ context.Context, args executeActivityArgs) (*executeActivityResult, error) {
			captured = append(captured, args)
			result := &executeActivityResult{}
			if args.TeleportIdentity != "" {
				result.TeleportSessionID = "f9f39d07-ce8f-403f-b39b-204733828a4c"
			}
			return result, nil
		},
		activity.RegisterOptions{Name: "ssh/execute"},
	)
	executeStarlarkBindingTestScript(environment, runtime, session)
	if err := environment.GetWorkflowError(); err != nil {
		t.Fatalf("ssh.execute() error = %v", err)
	}
	if len(captured) != 2 {
		t.Fatalf("ssh.execute() activity calls = %d, want two: the refused calls must not reach the activity", len(captured))
	}
	if captured[0].TeleportIdentity != "" {
		t.Fatalf("plain call carries Teleport identity %q, want none", captured[0].TeleportIdentity)
	}
	if captured[1].Host != "gpu-node-02" || captured[1].TeleportIdentity != "readonly" {
		t.Fatalf("named call = %#v, want host gpu-node-02 with identity readonly", captured[1])
	}
}
