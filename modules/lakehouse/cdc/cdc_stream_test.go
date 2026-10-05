// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package cdc

// Stream-loop tests: the real streamLoop (decoder, segment buffer, keepalive
// and linger handling) driven by a scripted replication frame source instead
// of a walsender, with the standby reply recorded. The frames are pgoutput v1
// wire bytes, hand-encoded below, so pglogrepl.Parse and the decoder run
// exactly as in production.

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pglogrepl"
	"github.com/jackc/pgx/v5/pgproto3"
)

// --- wire encoders -------------------------------------------------------------

func be64(b *bytes.Buffer, v uint64) {
	var x [8]byte
	binary.BigEndian.PutUint64(x[:], v)
	b.Write(x[:])
}

func be32(b *bytes.Buffer, v uint32) {
	var x [4]byte
	binary.BigEndian.PutUint32(x[:], v)
	b.Write(x[:])
}

func be16(b *bytes.Buffer, v uint16) {
	var x [2]byte
	binary.BigEndian.PutUint16(x[:], v)
	b.Write(x[:])
}
func cstr(b *bytes.Buffer, s string) { b.WriteString(s); b.WriteByte(0) }

const (
	wireRelID   = 4242
	wireTextOID = 25
)

// pgoRelation: 'R' relid, namespace, name, replica identity, ncols, columns
// (flags, name, type oid, typmod). The first column is the key.
func pgoRelation(cols ...string) []byte {
	var b bytes.Buffer
	b.WriteByte('R')
	be32(&b, wireRelID)
	cstr(&b, "public")
	cstr(&b, "t")
	b.WriteByte('d')
	be16(&b, uint16(len(cols)))
	for i, c := range cols {
		flags := byte(0)
		if i == 0 {
			flags = 1
		}
		b.WriteByte(flags)
		cstr(&b, c)
		be32(&b, wireTextOID)
		be32(&b, 0xFFFFFFFF) // typmod -1
	}
	return b.Bytes()
}

// pgoBegin: 'B' final LSN, commit time, xid.
func pgoBegin(finalLSN uint64, xid uint32) []byte {
	var b bytes.Buffer
	b.WriteByte('B')
	be64(&b, finalLSN)
	be64(&b, 0)
	be32(&b, xid)
	return b.Bytes()
}

// pgoInsert: 'I' relid, 'N', tuple (ncols, then 't' len data per column).
func pgoInsert(vals ...string) []byte {
	var b bytes.Buffer
	b.WriteByte('I')
	be32(&b, wireRelID)
	b.WriteByte('N')
	be16(&b, uint16(len(vals)))
	for _, v := range vals {
		b.WriteByte('t')
		be32(&b, uint32(len(v)))
		b.WriteString(v)
	}
	return b.Bytes()
}

// pgoCommit: 'C' flags, commit LSN, transaction end LSN, commit time.
func pgoCommit(commitLSN, endLSN uint64) []byte {
	var b bytes.Buffer
	b.WriteByte('C')
	b.WriteByte(0)
	be64(&b, commitLSN)
	be64(&b, endLSN)
	be64(&b, 0)
	return b.Bytes()
}

// xlogFrame wraps a pgoutput message in an XLogData CopyData payload.
func xlogFrame(walStart, walEnd uint64, msg []byte) []byte {
	var b bytes.Buffer
	b.WriteByte(pglogrepl.XLogDataByteID)
	be64(&b, walStart)
	be64(&b, walEnd)
	be64(&b, 0)
	b.Write(msg)
	return b.Bytes()
}

// keepaliveFrame is a PrimaryKeepalive CopyData payload.
func keepaliveFrame(walEnd uint64, reply bool) []byte {
	var b bytes.Buffer
	b.WriteByte(pglogrepl.PrimaryKeepaliveMessageByteID)
	be64(&b, walEnd)
	be64(&b, 0)
	if reply {
		b.WriteByte(1)
	} else {
		b.WriteByte(0)
	}
	return b.Bytes()
}

// --- scripted source and recorder --------------------------------------------------

type frameStep struct {
	after time.Duration // wait before delivering (honours the receive deadline)
	frame []byte
}

// scriptedRecv hands out frames in order; once exhausted it blocks until the
// receive context ends, like an idle walsender.
type scriptedRecv struct {
	mu    sync.Mutex
	steps []frameStep
	i     int
}

func (r *scriptedRecv) recv(ctx context.Context) (pgproto3.BackendMessage, error) {
	r.mu.Lock()
	if r.i >= len(r.steps) {
		r.mu.Unlock()
		<-ctx.Done()
		return nil, ctx.Err()
	}
	st := r.steps[r.i]
	r.mu.Unlock()
	if st.after > 0 {
		select {
		case <-time.After(st.after):
		case <-ctx.Done():
			return nil, ctx.Err() // deadline hit while waiting; the step stays queued
		}
	}
	r.mu.Lock()
	r.i++
	r.mu.Unlock()
	return &pgproto3.CopyData{Data: st.frame}, nil
}

type ackRecorder struct {
	mu   sync.Mutex
	lsns []pglogrepl.LSN
}

func (a *ackRecorder) standby(_ context.Context, lsn pglogrepl.LSN) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.lsns = append(a.lsns, lsn)
	return nil
}

func (a *ackRecorder) snapshot() []pglogrepl.LSN {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]pglogrepl.LSN(nil), a.lsns...)
}

// txnFrames is Begin/Insert/Commit for one single-row transaction; the first
// frame carries the spacing delay. LSNs: commit at base, end at base+8.
func txnFrames(base uint64, xid uint32, spacing time.Duration, id string) []frameStep {
	return []frameStep{
		{after: spacing, frame: xlogFrame(base, base, pgoBegin(base+8, xid))},
		{frame: xlogFrame(base+2, base+2, pgoInsert(id, "v"))},
		{frame: xlogFrame(base, base+8, pgoCommit(base, base+8))},
	}
}

// runStreamLoop drives streamLoop until cond holds (or the deadline passes),
// then cancels and returns the loop's error.
func runStreamLoop(t *testing.T, st *stager, cond func() bool) error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- st.streamLoop(ctx) }()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("condition not reached; loop err=%v", <-errCh)
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	return <-errCh
}

func segmentTxnCount(t *testing.T, cl changeLog, seq uint64) int {
	t.Helper()
	data, err := cl.Read(context.Background(), txnSegmentKey(seq))
	if err != nil {
		t.Fatalf("read segment %d: %v", seq, err)
	}
	return len(decodeAll(t, data))
}

// --- tests -------------------------------------------------------------------------

// Transactions well within the linger, each followed by the walsender's
// ping-after-send keepalive, coalesce into ONE segment: the keepalives are
// answered with the last durable position and do not close the segment; the
// linger does, and only then does the confirmed position advance.
func TestStreamLoopCoalescesAcrossKeepalives(t *testing.T) {
	cl := newMemLog()
	st := newStager("", "slot", "pub", cl, 0, true, slog.Default())
	acks := &ackRecorder{}
	st.standby = acks.standby
	st.segLinger = 300 * time.Millisecond

	const n = 5
	var steps []frameStep
	steps = append(steps, frameStep{frame: xlogFrame(0, 0, pgoRelation("id", "v"))})
	// One lone transaction first, so a durable position exists before the burst.
	steps = append(steps, txnFrames(1000, 1, 0, "0")...)
	steps = append(steps, frameStep{frame: keepaliveFrame(1008, false)})
	// A gap longer than the linger closes it (segment 1, confirmed to 1008).
	// Then n transactions 10 ms apart, each followed by a reply-not-requested
	// keepalive exactly as the walsender does while our flush lags.
	var lastEnd uint64
	for i := 0; i < n; i++ {
		base := uint64(2000 + 100*i)
		spacing := 10 * time.Millisecond
		if i == 0 {
			spacing = 900 * time.Millisecond
		}
		steps = append(steps, txnFrames(base, uint32(10+i), spacing, string(rune('a'+i)))...)
		lastEnd = base + 8
		steps = append(steps, frameStep{frame: keepaliveFrame(lastEnd, false)})
	}
	// The walsender asks for a reply while the segment is still open.
	steps = append(steps, frameStep{frame: keepaliveFrame(lastEnd+50, true)})
	// Then idle: the linger closes segment 2.
	src := &scriptedRecv{steps: steps}
	st.recv = src.recv

	err := runStreamLoop(t, st, func() bool { return len(acks.snapshot()) >= 3 })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("loop err = %v, want context.Canceled", err)
	}
	keys, _ := cl.List(context.Background(), txnKeyPrefix)
	if len(keys) != 4 || st.seq != 2 {
		t.Fatalf("keys = %v seq=%d; want exactly two segments", keys, st.seq)
	}
	if c := segmentTxnCount(t, cl, 1); c != 1 {
		t.Fatalf("segment 1 holds %d txns, want 1", c)
	}
	if c := segmentTxnCount(t, cl, 2); c != n {
		t.Fatalf("segment 2 holds %d txns, want %d (keepalives must not close it)", c, n)
	}
	got := acks.snapshot()
	want := []pglogrepl.LSN{1008, 1008, pglogrepl.LSN(lastEnd)}
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("acks = %v, want %v (segment 1 close; ping reply with the last DURABLE position; segment 2 close)", got, want)
	}
	if st.confirmedLSN != pglogrepl.LSN(lastEnd) {
		t.Fatalf("confirmedLSN = %d, want %d", st.confirmedLSN, lastEnd)
	}
}

// Transactions spaced further apart than the linger still form one segment
// each (the pre-coalescing behaviour), and once the segment is empty a
// keepalive can fast-forward the confirmed position (idle-slot-bloat fix).
func TestStreamLoopSpacedTxnsFormOwnSegments(t *testing.T) {
	cl := newMemLog()
	st := newStager("", "slot", "pub", cl, 0, true, slog.Default())
	acks := &ackRecorder{}
	st.standby = acks.standby
	st.segLinger = 50 * time.Millisecond

	const n = 3
	steps := []frameStep{{frame: xlogFrame(0, 0, pgoRelation("id", "v"))}}
	for i := 0; i < n; i++ {
		base := uint64(5000 + 100*i)
		steps = append(steps, txnFrames(base, uint32(20+i), 250*time.Millisecond, string(rune('a'+i)))...)
		steps = append(steps, frameStep{frame: keepaliveFrame(base+8, false)})
	}
	// Idle keepalive after everything is durable: safe to fast-forward.
	steps = append(steps, frameStep{after: 250 * time.Millisecond, frame: keepaliveFrame(9000, true)})
	src := &scriptedRecv{steps: steps}
	st.recv = src.recv

	err := runStreamLoop(t, st, func() bool { return len(acks.snapshot()) >= n+1 })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("loop err = %v, want context.Canceled", err)
	}
	if st.seq != n {
		t.Fatalf("seq = %d, want %d segments (one per spaced txn)", st.seq, n)
	}
	for seq := uint64(1); seq <= n; seq++ {
		if c := segmentTxnCount(t, cl, seq); c != 1 {
			t.Fatalf("segment %d holds %d txns, want 1", seq, c)
		}
	}
	got := acks.snapshot()
	want := []pglogrepl.LSN{5008, 5108, 5208, 9000}
	if len(got) != len(want) {
		t.Fatalf("acks = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("acks = %v, want %v", got, want)
		}
	}
}
