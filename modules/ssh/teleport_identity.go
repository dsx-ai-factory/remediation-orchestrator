// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ssh

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
)

// teleportCurrentSessionIDRequest is the channel request a Teleport node sends on a new session
// channel to tell the client the id of the session, the same id the audit events of the session
// carry.
const teleportCurrentSessionIDRequest = "current-session-id@goteleport.com"

// maxTeleportSessionIDLength bounds what is accepted as a session id from the server.
const maxTeleportSessionIDLength = 64

type teleportIdentityContextKey struct{}

// withTeleportIdentity marks the connections made under ctx to use the named Teleport identity
// of the module configuration. An empty name keeps the module's default identity.
func withTeleportIdentity(ctx context.Context, name string) context.Context {
	if name == "" {
		return ctx
	}
	return context.WithValue(ctx, teleportIdentityContextKey{}, name)
}

func teleportIdentityName(ctx context.Context) string {
	name, _ := ctx.Value(teleportIdentityContextKey{}).(string)
	return name
}

// teleportAccess is what one Teleport connection authenticates with: the identity file, the
// login on the host and the label filter for resolving a hostname to a Teleport node.
type teleportAccess struct {
	name         string
	identityPath string
	user         string
	labels       map[string]string
}

// teleportAccessFor resolves the identity named in ctx. Without a name it returns the module's
// default identity, with no login of its own, so the caller keeps its existing choice of login.
func (sa *sshActivities) teleportAccessFor(ctx context.Context) (teleportAccess, error) {
	name := teleportIdentityName(ctx)
	if name == "" {
		return teleportAccess{identityPath: sa.config.Teleport.IdentityPath, labels: sa.config.Teleport.Labels}, nil
	}
	identity, ok := sa.config.Teleport.Identities[name]
	if !ok {
		return teleportAccess{}, errors.New("ssh config: teleport.identities." + name + " not declared")
	}
	labels := identity.Labels
	if labels == nil {
		labels = sa.config.Teleport.Labels
	}
	return teleportAccess{name: name, identityPath: identity.IdentityPath, user: identity.User, labels: labels}, nil
}

// validateTeleportIdentities checks the named identities of a module configuration.
func validateTeleportIdentities(identities map[string]TeleportIdentity) error {
	names := make([]string, 0, len(identities))
	for name := range identities {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			return errors.New("ssh config: teleport.identities has an entry without a name")
		}
		if identities[name].IdentityPath == "" {
			return errors.New("ssh config: teleport.identities." + name + ".identity_path is required")
		}
	}
	return nil
}

// checkAllowedHost enforces the host list a caller bound its commands to. An empty list means
// the caller named no bound.
func checkAllowedHost(host string, allowedHosts []string) error {
	if len(allowedHosts) == 0 || slices.Contains(allowedHosts, host) {
		return nil
	}
	return fmt.Errorf("host %q is outside the hosts this call is bound to (%s)", host, strings.Join(allowedHosts, ", "))
}

// describeTeleportHandshakeError names a refusal by the Teleport node for what it is. The node
// rejects the certificate when the identity's role does not allow the host or the login, and the
// SSH client reports that only as a failed authentication.
func describeTeleportHandshakeError(err error, login, identity string) error {
	if err == nil || !strings.Contains(err.Error(), "unable to authenticate") {
		return err
	}
	who := "the module's Teleport identity"
	if identity != "" {
		who = fmt.Sprintf("Teleport identity %q", identity)
	}
	return fmt.Errorf("access denied by Teleport: the role of %s does not allow this host as login %q: %w", who, login, err)
}

// sessionIDConn wraps the SSH connection to a Teleport node and records the session id the node
// announces on each session channel. Every other request passes through unchanged, so
// ssh.Session behaves as on a plain connection.
type sessionIDConn struct {
	ssh.Conn

	mu   sync.Mutex
	last string
}

func newSessionIDConn(conn ssh.Conn) *sessionIDConn {
	return &sessionIDConn{Conn: conn}
}

// OpenChannel opens the channel on the wrapped connection. For a session channel it filters the
// node's session id announcement out of the request stream and keeps the id.
func (c *sessionIDConn) OpenChannel(name string, data []byte) (ssh.Channel, <-chan *ssh.Request, error) {
	channel, requests, err := c.Conn.OpenChannel(name, data)
	if err != nil || name != "session" {
		return channel, requests, err
	}
	filtered := make(chan *ssh.Request, cap(requests))
	go func() {
		defer close(filtered)
		for request := range requests {
			if request.Type != teleportCurrentSessionIDRequest {
				filtered <- request
				continue
			}
			if id, ok := parseTeleportSessionID(request.Payload); ok {
				c.mu.Lock()
				c.last = id
				c.mu.Unlock()
			}
			if request.WantReply {
				// The same answer ssh.Session gives to a request it does not know.
				_ = request.Reply(false, nil)
			}
		}
	}()
	return channel, filtered, nil
}

// lastSessionID returns the id of the most recent session opened on the connection, or "".
func (c *sessionIDConn) lastSessionID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last
}

// parseTeleportSessionID accepts a session id made of letters, digits and dashes only.
func parseTeleportSessionID(payload []byte) (string, bool) {
	if len(payload) == 0 || len(payload) > maxTeleportSessionIDLength {
		return "", false
	}
	for _, b := range payload {
		isLetter := (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
		isDigit := b >= '0' && b <= '9'
		if !isLetter && !isDigit && b != '-' {
			return "", false
		}
	}
	return string(payload), true
}

// teleportSessionIDOf returns the Teleport session id of the most recent session on client, or
// "" when the connection did not go through Teleport or the node announced none.
func teleportSessionIDOf(client *ssh.Client) string {
	if client == nil {
		return ""
	}
	if conn, ok := client.Conn.(*sessionIDConn); ok {
		return conn.lastSessionID()
	}
	return ""
}
