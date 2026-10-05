// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package agentrelay

import (
	"bytes"
	"context"
	"testing"

	"github.com/neilotoole/slogt"

	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/callhome/v1"
)

type fakeCallHomeTunnelStream struct {
	ctx      context.Context
	incoming chan *callhomev1.TunnelMessage
	outgoing chan *callhomev1.TunnelMessage
}

func newFakeCallHomeTunnelStream(ctx context.Context) *fakeCallHomeTunnelStream {
	return &fakeCallHomeTunnelStream{
		ctx:      ctx,
		incoming: make(chan *callhomev1.TunnelMessage, 4),
		outgoing: make(chan *callhomev1.TunnelMessage, 4),
	}
}

func (s *fakeCallHomeTunnelStream) Context() context.Context { return s.ctx }

func (s *fakeCallHomeTunnelStream) Send(message *callhomev1.TunnelMessage) error {
	select {
	case s.outgoing <- message:
		return nil
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

func (s *fakeCallHomeTunnelStream) Recv() (*callhomev1.TunnelMessage, error) {
	select {
	case message := <-s.incoming:
		return message, nil
	case <-s.ctx.Done():
		return nil, s.ctx.Err()
	}
}

func TestCallHomeTunnelEchoesDataAndPropagatesHalfClose(t *testing.T) {
	upstream := startEchoServer(t)
	tunnel, err := NewTunnelServer(allowLoopback(t, upstream.Port), defaultTestMaxConcurrentTunnels, slogt.New(t))
	if err != nil {
		t.Fatalf("NewTunnelServer() error = %v", err)
	}
	stream := newFakeCallHomeTunnelStream(t.Context())
	payload := []byte("call-home tunnel payload")
	stream.incoming <- &callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_Data{Data: &callhomev1.TunnelData{Data: payload}},
	}
	stream.incoming <- &callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_CloseWrite{CloseWrite: &callhomev1.TunnelCloseWrite{}},
	}

	done := make(chan error, 1)
	go func() { done <- tunnel.DialCallHome(t.Context(), upstream.String(), stream) }()

	if connected := (<-stream.outgoing).GetConnected(); connected == nil {
		t.Fatal("first tunnel response was not TunnelConnected")
	}
	if got := (<-stream.outgoing).GetData().GetData(); !bytes.Equal(got, payload) {
		t.Fatalf("echoed payload = %q, want %q", got, payload)
	}
	if closeWrite := (<-stream.outgoing).GetCloseWrite(); closeWrite == nil {
		t.Fatal("final tunnel response was not TunnelCloseWrite")
	}
	if err := <-done; err != nil {
		t.Fatalf("DialCallHome() error = %v", err)
	}
}

func TestCallHomeTunnelReportsDeniedTarget(t *testing.T) {
	tunnel, err := NewTunnelServer(allowLoopback(t, 22), defaultTestMaxConcurrentTunnels, slogt.New(t))
	if err != nil {
		t.Fatalf("NewTunnelServer() error = %v", err)
	}
	stream := newFakeCallHomeTunnelStream(t.Context())
	if err := tunnel.DialCallHome(t.Context(), "192.0.2.1:22", stream); err == nil {
		t.Fatal("DialCallHome() succeeded for a denied target")
	}
	response := <-stream.outgoing
	if got := response.GetError().GetCode(); got != callhomev1.ErrorCode_ERROR_CODE_PERMISSION_DENIED {
		t.Fatalf("tunnel error code = %s, want PERMISSION_DENIED", got)
	}
}
