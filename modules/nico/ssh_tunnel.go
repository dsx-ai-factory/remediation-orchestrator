// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"golang.org/x/crypto/ssh"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/agentrelay/callhome"
)

// errSSHRoute marks tunnel failures no retry can fix: the hall is unknown or
// direct (no Agent session), no dispatcher is wired, or the Agent does not
// offer the tunnel capability. A missing live session on a call-home hall is
// NOT this error — that is a reconnect in progress and must stay retryable.
var errSSHRoute = errors.New("nico ssh route unavailable")

// errSSHConfig marks nico.ssh misconfiguration ([modules.nico.ssh] absent or
// invalid). Same non-retryable classification as errSSHRoute, separate text so
// the operator knows which side to fix.
var errSSHConfig = errors.New("nico ssh misconfigured")

// errSSHTransport marks an error whose root cause is a latched transport
// failure. Without the stamp, a dead tunnel is indistinguishable in the error
// chain from the SSH handshake error it is joined with.
var errSSHTransport = errors.New("tunnel transport failed")

// latchedTransportError stamps the conn's latched failure with
// errSSHTransport; nil when nothing latched.
func latchedTransportError(conn *tunnelConn) error {
	transportErr := conn.TransportError()
	if transportErr == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", errSSHTransport, transportErr)
}

// errSSHHandshakeTimeout marks a target that accepted the TCP stream but
// never completed the SSH handshake. No command was launched.
var errSSHHandshakeTimeout = errors.New("SSH handshake timed out")

// tunnelConn latches the first transport failure. x/crypto/ssh discards the
// net.Conn error, so without this a dead tunnel is indistinguishable from a
// failed command and would be classified non-retryable.
type tunnelConn struct {
	net.Conn
	mu  sync.Mutex
	err error
}

func (c *tunnelConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.latch(err)
	return n, err
}

func (c *tunnelConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.latch(err)
	return n, err
}

func (c *tunnelConn) latch(err error) {
	// None of these mean the tunnel died: io.EOF is the node saying it
	// finished sending, net.ErrClosed is our own Close, and
	// os.ErrDeadlineExceeded is our own timer. Recording them would make
	// ordinary cleanup, which races the SSH read loop, look like a failure.
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, os.ErrDeadlineExceeded) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err == nil {
		c.err = err
	}
}

// TransportError reports the first transport failure seen on the tunnel, so an
// activity can classify an otherwise-anonymous SSH failure as retryable.
// Consult it before closing anything: Close converts later errors to
// net.ErrClosed, which the latch ignores, but only errors latched before the
// failure being classified are meaningful.
func (c *tunnelConn) TransportError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// CloseWrite forwards the half-close when the tunnel supports it. x/crypto/ssh
// never calls it; this keeps the wrapper honest for any future caller.
func (c *tunnelConn) CloseWrite() error {
	halfCloser, ok := c.Conn.(interface{ CloseWrite() error })
	if !ok {
		return errors.New("tunnel connection does not support half-close")
	}
	return halfCloser.CloseWrite()
}

// Outcomes for the SSH dial-duration histogram. One value per way a dial can
// end, so operators can separate a slow Agent hop from a refusing route.
const (
	sshDialOutcomeConnected        = "connected"
	sshDialOutcomeRouteUnavailable = "route_unavailable"
	sshDialOutcomeTunnelFailed     = "tunnel_failed"
	sshDialOutcomeHandshakeFailed  = "handshake_failed"
	sshDialOutcomeHandshakeTimeout = "handshake_timeout"
	sshDialOutcomeCanceled         = "canceled"
)

func (a *activities) recordSSHDial(ctx context.Context, start time.Time, outcome string) {
	if a.metrics.sshDialDuration != nil {
		a.metrics.sshDialDuration.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(attribute.String("outcome", outcome)))
	}
}

// dialAgentTunnel opens a TCP tunnel to address through the named data hall's
// Agent. ctx must carry a deadline spanning the intended session: the tunnel is
// torn down when it fires, and OpenTunnel refuses a context without one.
// Dispatcher errors other than the capability refusal pass through untouched —
// a missing session on a call-home hall is an Agent reconnect in progress, and
// the caller must classify it retryably.
func (a *activities) dialAgentTunnel(ctx context.Context, dataHall, address string) (net.Conn, error) {
	entry, err := a.routeEntry(dataHall)
	if err != nil {
		// %s, not %w: routeEntry returns a Temporal ApplicationError, and the
		// activity classifies this chain itself — one marker, errSSHRoute, is
		// the whole contract.
		return nil, fmt.Errorf("%w: %s", errSSHRoute, err)
	}
	if !entry.agentCallHome {
		return nil, fmt.Errorf("%w: data hall %q does not use Agent call-home", errSSHRoute, entry.cluster)
	}
	if a.callHomeDispatcher == nil {
		return nil, fmt.Errorf("%w: no Agent call-home dispatcher is configured", errSSHRoute)
	}
	key, err := callHomeSessionKey(ctx, entry.siteID)
	if err != nil {
		// A missing tenant UUID is a context-propagation wiring fault no
		// retry fixes; classify it with the configuration errors.
		return nil, fmt.Errorf("%w: %s", errSSHConfig, err)
	}
	conn, err := a.callHomeDispatcher.OpenTunnel(ctx, key, address)
	if err != nil {
		if errors.Is(err, callhome.ErrCapabilityUnavailable) {
			return nil, fmt.Errorf("%w: the data hall %q Agent does not offer the SSH tunnel capability", errSSHRoute, entry.cluster)
		}
		return nil, fmt.Errorf("open Agent tunnel to %s: %w", address, err)
	}
	return conn, nil
}

// sshClientThroughTunnel signs a one-shot user certificate, opens the tunnel
// and completes the SSH handshake. The returned close function tears down both
// the client and the tunnel; the *tunnelConn is returned alongside so the
// caller can consult TransportError before cleanup.
func (a *activities) sshClientThroughTunnel(ctx context.Context, dataHall, address, username string) (*ssh.Client, *tunnelConn, func(), error) {
	if a.sshSigner == nil || a.sshConfig == nil {
		return nil, nil, nil, fmt.Errorf("%w: nico ssh is not configured; add a [modules.nico.ssh] section", errSSHConfig)
	}
	if username == "" {
		username = a.sshConfig.username()
	}
	// A throwaway in-memory key signed by Vault, never written to disk or
	// workflow history.
	signer, err := a.sshSigner.IssueCertificateSigner(ctx, username)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("sign SSH certificate for %q: %w", username, err)
	}
	dialStart := time.Now()
	rawConn, err := a.dialAgentTunnel(ctx, dataHall, address)
	if err != nil {
		outcome := sshDialOutcomeTunnelFailed
		if errors.Is(err, errSSHRoute) || errors.Is(err, errSSHConfig) {
			outcome = sshDialOutcomeRouteUnavailable
		}
		a.recordSSHDial(ctx, dialStart, outcome)
		return nil, nil, nil, err
	}
	conn := &tunnelConn{Conn: rawConn}

	clientConfig := &ssh.ClientConfig{
		User: username,
		Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		// The screening image installs TrustedUserCAKeys only, so no node
		// holds a host certificate and there is no trust anchor to check one
		// against. Reaching the node at all requires it to be claimed into the
		// break-fix VPC and to fall inside the Agent's CIDR and port
		// allowlist. Revisit when a host CA exists.
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		// Timeout is deliberately unset: ssh.NewClientConn ignores it (only
		// ssh.Dial reads it); the race below is the handshake bound.
	}

	// ssh.NewClientConn can hang if the target accepts TCP but never speaks
	// SSH, so the handshake runs in a goroutine raced against the connect
	// timeout and the caller's context. Both losing branches close the conn,
	// which is what unblocks the goroutine.
	type handshakeResult struct {
		client *ssh.Client
		err    error
	}
	// The buffer is the goroutine's exit guarantee: its one send always
	// completes even when no branch is left receiving. Never close this
	// channel — a handshake finishing after the timeout would then send on a
	// closed channel and panic the worker.
	handshakeCh := make(chan handshakeResult, 1)
	go func() {
		sshConn, channels, requests, handshakeErr := ssh.NewClientConn(conn, address, clientConfig)
		if handshakeErr != nil {
			handshakeCh <- handshakeResult{err: handshakeErr}
			return
		}
		handshakeCh <- handshakeResult{client: ssh.NewClient(sshConn, channels, requests)}
	}()

	// A handshake that completes after the caller gave up still produced a
	// client holding an Agent tunnel slot; close it.
	abandonHandshake := func() {
		go func() {
			if result := <-handshakeCh; result.client != nil {
				result.client.Close()
			}
		}()
	}

	connectTimeout := a.sshConfig.connectTimeout()
	timer := time.NewTimer(connectTimeout)
	defer timer.Stop()
	// Each failure branch folds in the latched transport error before closing
	// and still returns the wrapper: x/crypto/ssh reports a dead tunnel as an
	// anonymous handshake failure, and without the latch the activity could not
	// classify it retryably.
	select {
	case result := <-handshakeCh:
		if result.err != nil {
			transportErr := latchedTransportError(conn)
			conn.Close()
			a.recordSSHDial(ctx, dialStart, sshDialOutcomeHandshakeFailed)
			return nil, nil, nil, fmt.Errorf("SSH handshake with %s through the Agent tunnel failed: %w", address, errors.Join(result.err, transportErr))
		}
		closeAll := func() {
			result.client.Close()
			conn.Close()
		}
		a.recordSSHDial(ctx, dialStart, sshDialOutcomeConnected)
		return result.client, conn, closeAll, nil
	case <-timer.C:
		transportErr := latchedTransportError(conn)
		conn.Close()
		abandonHandshake()
		a.recordSSHDial(ctx, dialStart, sshDialOutcomeHandshakeTimeout)
		return nil, nil, nil, fmt.Errorf("SSH handshake with %s timed out after %s: %w", address, connectTimeout, errors.Join(errSSHHandshakeTimeout, transportErr))
	case <-ctx.Done():
		transportErr := latchedTransportError(conn)
		conn.Close()
		abandonHandshake()
		a.recordSSHDial(ctx, dialStart, sshDialOutcomeCanceled)
		return nil, nil, nil, fmt.Errorf("SSH handshake with %s canceled: %w", address, errors.Join(ctx.Err(), transportErr))
	}
}
