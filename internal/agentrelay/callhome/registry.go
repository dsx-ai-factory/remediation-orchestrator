// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package callhome

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"

	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/callhome/v1"
)

const cancellationSendTimeout = time.Second

// SessionKey includes the tenant boundary so identical site names cannot share
// a live connection across tenants.
type SessionKey struct {
	TenantUUID uuid.UUID
	SiteID     string
}

// LocalSession keeps a live stream in its owning process because gRPC streams
// cannot be persisted or transferred between Remediation Orchestrator replicas.
type LocalSession struct {
	key        SessionKey
	id         uuid.UUID
	generation int64
	stream     callhomev1.AgentCallHome_ConnectServer
	capability map[callhomev1.Capability]struct{}
	outbound   chan localSessionSend
	done       chan struct{}
	closeOnce  sync.Once
	cancelWait time.Duration
	pendingMu  sync.Mutex
	requests   map[string]chan *callhomev1.RelayResponse
	tunnels    map[string]*pendingTunnel
}

type localSessionSend struct {
	message *callhomev1.MaestroMessage
	result  chan error
}

type pendingTunnel struct {
	stream    chan callhomev1.AgentCallHome_TunnelServer
	done      chan struct{}
	closeOnce sync.Once
}

func newPendingTunnel() *pendingTunnel {
	return &pendingTunnel{
		stream: make(chan callhomev1.AgentCallHome_TunnelServer, 1),
		done:   make(chan struct{}),
	}
}

func (t *pendingTunnel) close() {
	t.closeOnce.Do(func() { close(t.done) })
}

func newLocalSession(
	key SessionKey,
	id uuid.UUID,
	generation int64,
	stream callhomev1.AgentCallHome_ConnectServer,
	capabilities []callhomev1.Capability,
) *LocalSession {
	capabilitySet := make(map[callhomev1.Capability]struct{}, len(capabilities))
	for _, capability := range capabilities {
		capabilitySet[capability] = struct{}{}
	}
	session := &LocalSession{
		key:        key,
		id:         id,
		generation: generation,
		stream:     stream,
		capability: capabilitySet,
		outbound:   make(chan localSessionSend),
		done:       make(chan struct{}),
		cancelWait: cancellationSendTimeout,
		requests:   make(map[string]chan *callhomev1.RelayResponse),
		tunnels:    make(map[string]*pendingTunnel),
	}
	go session.sendLoop()
	return session
}

func (s *LocalSession) supports(capability callhomev1.Capability) bool {
	_, ok := s.capability[capability]
	return ok
}

// Key exposes the routing identity without exposing mutable stream state.
func (s *LocalSession) Key() SessionKey {
	return s.key
}

// ID lets cleanup distinguish this stream from a newer replacement using the
// same routing key.
func (s *LocalSession) ID() uuid.UUID {
	return s.id
}

// Send uses one writer so a blocked gRPC write cannot hold a mutex needed by
// cancellation or prevent the owning server handler from ending the session.
func (s *LocalSession) Send(ctx context.Context, message *callhomev1.MaestroMessage) error {
	outgoing := localSessionSend{message: message, result: make(chan error, 1)}
	select {
	case s.outbound <- outgoing:
	case <-ctx.Done():
		return ctx.Err()
	case <-s.Done():
		return errors.New("Agent session was superseded")
	case <-s.stream.Context().Done():
		return errors.New("Agent session disconnected")
	}

	select {
	case err := <-outgoing.result:
		return err
	default:
	}
	select {
	case err := <-outgoing.result:
		return err
	case <-ctx.Done():
		select {
		case err := <-outgoing.result:
			return err
		default:
		}
		s.supersede()
		return ctx.Err()
	case <-s.Done():
		select {
		case err := <-outgoing.result:
			return err
		default:
		}
		return errors.New("Agent session was superseded")
	case <-s.stream.Context().Done():
		select {
		case err := <-outgoing.result:
			return err
		default:
		}
		return errors.New("Agent session disconnected")
	}
}

func (s *LocalSession) sendLoop() {
	for {
		select {
		case outgoing := <-s.outbound:
			select {
			case <-s.Done():
				outgoing.result <- errors.New("Agent session was superseded")
				continue
			case <-s.stream.Context().Done():
				outgoing.result <- errors.New("Agent session disconnected")
				continue
			default:
			}
			outgoing.result <- s.stream.Send(outgoing.message)
		case <-s.Done():
			return
		case <-s.stream.Context().Done():
			return
		}
	}
}

func (s *LocalSession) sendCancellation(message *callhomev1.MaestroMessage) error {
	ctx, cancel := context.WithTimeout(s.stream.Context(), s.cancelWait)
	defer cancel()
	return s.Send(ctx, message)
}

func (s *LocalSession) supersede() {
	s.closeOnce.Do(func() {
		close(s.done)
	})
}

// Done lets a superseded handler terminate without closing the replacement
// stream that now owns the same routing key.
func (s *LocalSession) Done() <-chan struct{} {
	return s.done
}

func (s *LocalSession) dispatch(ctx context.Context, request *callhomev1.RelayRequest) (*callhomev1.RelayResponse, error) {
	response := make(chan *callhomev1.RelayResponse, 1)
	s.pendingMu.Lock()
	if _, exists := s.requests[request.GetRequestId()]; exists {
		s.pendingMu.Unlock()
		return nil, fmt.Errorf("request %q is already in flight", request.GetRequestId())
	}
	s.requests[request.GetRequestId()] = response
	s.pendingMu.Unlock()
	defer func() {
		s.pendingMu.Lock()
		delete(s.requests, request.GetRequestId())
		s.pendingMu.Unlock()
	}()

	if err := s.Send(ctx, &callhomev1.MaestroMessage{
		Payload: &callhomev1.MaestroMessage_Request{Request: request},
	}); err != nil {
		return nil, fmt.Errorf("send Agent relay request: %w", err)
	}
	select {
	case result := <-response:
		return result, nil
	case <-ctx.Done():
		ctxErr := ctx.Err()
		if err := s.sendCancellation(&callhomev1.MaestroMessage{
			Payload: &callhomev1.MaestroMessage_Cancel{Cancel: &callhomev1.CancelRelayRequest{
				RequestId: request.GetRequestId(),
				Reason:    ctxErr.Error(),
			}},
		}); err != nil {
			return nil, errors.Join(ctxErr, fmt.Errorf("send Agent relay cancellation: %w", err))
		}
		return nil, ctxErr
	case <-s.Done():
		return nil, errors.New("Agent session was superseded")
	case <-s.stream.Context().Done():
		return nil, errors.New("Agent session disconnected")
	}
}

func (s *LocalSession) complete(response *callhomev1.RelayResponse) bool {
	if response == nil || response.GetRequestId() == "" {
		return false
	}
	s.pendingMu.Lock()
	pending := s.requests[response.GetRequestId()]
	if pending != nil {
		delete(s.requests, response.GetRequestId())
	}
	s.pendingMu.Unlock()
	if pending == nil {
		return false
	}
	pending <- response
	return true
}

func (s *LocalSession) openTunnel(ctx context.Context, tunnelID, target string, request *callhomev1.OpenTunnelRequest) (callhomev1.AgentCallHome_TunnelServer, *pendingTunnel, error) {
	pending := newPendingTunnel()
	s.pendingMu.Lock()
	if _, exists := s.tunnels[tunnelID]; exists {
		s.pendingMu.Unlock()
		return nil, nil, fmt.Errorf("tunnel %q is already in flight", tunnelID)
	}
	s.tunnels[tunnelID] = pending
	s.pendingMu.Unlock()
	defer func() {
		s.pendingMu.Lock()
		delete(s.tunnels, tunnelID)
		s.pendingMu.Unlock()
	}()

	if err := s.Send(ctx, &callhomev1.MaestroMessage{
		Payload: &callhomev1.MaestroMessage_OpenTunnel{OpenTunnel: request},
	}); err != nil {
		pending.close()
		return nil, nil, fmt.Errorf("send Agent tunnel request for %s: %w", target, err)
	}
	select {
	case stream := <-pending.stream:
		return stream, pending, nil
	case <-ctx.Done():
		ctxErr := ctx.Err()
		sendErr := s.sendCancellation(&callhomev1.MaestroMessage{
			Payload: &callhomev1.MaestroMessage_CancelTunnel{CancelTunnel: &callhomev1.CancelTunnelRequest{
				TunnelId: tunnelID,
				Reason:   ctxErr.Error(),
			}},
		})
		pending.close()
		if sendErr != nil {
			return nil, nil, errors.Join(ctxErr, fmt.Errorf("send Agent tunnel cancellation: %w", sendErr))
		}
		return nil, nil, ctxErr
	case <-s.Done():
		pending.close()
		return nil, nil, errors.New("Agent session was superseded")
	case <-s.stream.Context().Done():
		pending.close()
		return nil, nil, errors.New("Agent session disconnected")
	}
}

func (s *LocalSession) attachTunnel(tunnelID string, stream callhomev1.AgentCallHome_TunnelServer) (*pendingTunnel, bool) {
	s.pendingMu.Lock()
	pending := s.tunnels[tunnelID]
	s.pendingMu.Unlock()
	if pending == nil {
		return nil, false
	}
	select {
	case pending.stream <- stream:
		return pending, true
	default:
		return nil, false
	}
}

// Registry is deliberately process-local because only the accepting Remediation Orchestrator
// replica can use a live gRPC stream; durable ownership is stored separately.
type Registry struct {
	mu       sync.RWMutex
	sessions map[SessionKey]*LocalSession
}

// NewRegistry keeps live connections separate from the persistent ownership
// records used for cross-replica routing.
func NewRegistry() *Registry {
	return &Registry{sessions: make(map[SessionKey]*LocalSession)}
}

// Register uses the database generation to prevent an older claim that returns
// late from replacing the current local stream.
func (r *Registry) Register(session *LocalSession) bool {
	r.mu.Lock()
	previous := r.sessions[session.key]
	if previous != nil && previous.generation >= session.generation {
		r.mu.Unlock()
		session.supersede()
		return false
	}
	r.sessions[session.key] = session
	r.mu.Unlock()

	if previous != nil && previous.id != session.id {
		previous.supersede()
	}
	return true
}

// Delete checks the session ID so cleanup from a stale stream cannot remove
// its newer replacement.
func (r *Registry) Delete(key SessionKey, sessionID uuid.UUID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	current := r.sessions[key]
	if current != nil && current.id == sessionID {
		delete(r.sessions, key)
	}
}

// Lookup is intentionally local; callers use persistent ownership first when
// the Agent may be connected to another replica.
func (r *Registry) Lookup(key SessionKey) (*LocalSession, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	session, ok := r.sessions[key]
	return session, ok
}
