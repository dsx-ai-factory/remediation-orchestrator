// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package httpresponsetest checks the error responses that httpresponse writes, and
// the log lines that carry their private causes, in route tests.
package httpresponsetest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/httpresponse"
)

// Logs captures one logger's output. It is safe for concurrent use.
type Logs struct {
	mu  sync.Mutex
	out []byte
}

// Mark returns the current end of the captured output, for Since.
func (l *Logs) Mark() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.out)
}

// Since returns the output captured after mark, which must come from Mark on
// the same Logs.
func (l *Logs) Since(mark int) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return string(l.out[mark:])
}

type logsWriter struct{ logs *Logs }

func (w logsWriter) Write(p []byte) (int, error) {
	w.logs.mu.Lock()
	defer w.logs.mu.Unlock()
	w.logs.out = append(w.logs.out, p...)
	return len(p), nil
}

// NewLogger returns a slogt logger that also writes every record, Debug
// included, to the returned Logs. httpresponse.Handler binds its logger when a
// route is registered, so a module must be built with this logger before its
// routes are registered, or its failures are logged elsewhere.
func NewLogger(t testing.TB) (*slog.Logger, *Logs) {
	logs := &Logs{}
	logger := slogt.New(t, slogt.Factory(func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(io.MultiWriter(w, logsWriter{logs}), &slog.HandlerOptions{Level: slog.LevelDebug})
	}))
	return logger, logs
}

// Serve sends a clone of req through h and returns the response. The clone
// keeps req's context and headers, sets Accept to accept, and has no Accept
// header when accept is "". req itself is not changed, but its body is
// shared, so a request with a body must be built fresh for each call.
func Serve(t testing.TB, h http.Handler, req *http.Request, accept string) *httptest.ResponseRecorder {
	t.Helper()
	clone := req.Clone(req.Context())
	if accept == "" {
		clone.Header.Del("Accept")
	} else {
		clone.Header.Set("Accept", accept)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, clone)
	return rec
}

// AssertError fails t unless rec holds status and message in the form
// httpresponse writes. When asJSON the body must be one JSON object whose keys,
// compared with case, are exactly "error", "code" when code is not "", and
// "log_correlation_id" when the response has a httpresponse.CorrelationHeader, whose
// value it must equal.
// Otherwise the body is the message as plain text and code is not checked.
// An empty message expects the text httpresponse sends in its place:
// http.StatusText(status), else "HTTP <status>".
func AssertError(t testing.TB, rec *httptest.ResponseRecorder, status int, message, code string, asJSON bool) {
	t.Helper()
	if message == "" {
		message = http.StatusText(status)
		if message == "" {
			message = fmt.Sprintf("HTTP %d", status)
		}
	}
	if rec.Code != status {
		t.Errorf("status = %d, want %d (body %q)", rec.Code, status, rec.Body.String())
	}
	wantType := "text/plain"
	if asJSON {
		wantType = "application/json"
	}
	if mediaType, _, err := mime.ParseMediaType(rec.Header().Get("Content-Type")); err != nil || mediaType != wantType {
		t.Errorf("Content-Type = %q, want %s", rec.Header().Get("Content-Type"), wantType)
	}
	if !asJSON {
		if got := rec.Body.String(); got != message+"\n" {
			t.Errorf("body = %q, want %q", got, message+"\n")
		}
		return
	}
	decoder := json.NewDecoder(bytes.NewReader(rec.Body.Bytes()))
	var body map[string]string
	if err := decoder.Decode(&body); err != nil {
		t.Errorf("body %q is not a JSON object of strings: %v", rec.Body.String(), err)
		return
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		t.Errorf("body %q holds more than one JSON value", rec.Body.String())
		return
	}
	want := map[string]string{"error": message}
	if code != "" {
		want["code"] = code
	}
	if id := rec.Header().Get(httpresponse.CorrelationHeader); id != "" {
		want["log_correlation_id"] = id
	}
	if !maps.Equal(body, want) {
		t.Errorf("body = %v, want %v", body, want)
	}
}

// AssertPrivate fails t unless exactly one log record captured since mark
// contains marker, and none of bodies does. A record may hold the marker more
// than once, as a driver error that repeats a name does. It reads neither log
// keys nor wording. marker must be non-empty plain text, because the text
// handler quotes and escapes values and writes one record per line. Each body
// must be non-empty, and at least one is required, since a missing or empty body
// hides nothing and would pass for free.
func AssertPrivate(t testing.TB, logs *Logs, mark int, marker string, bodies ...string) {
	t.Helper()
	if marker == "" {
		t.Errorf("AssertPrivate needs a non-empty marker")
		return
	}
	if len(bodies) == 0 {
		t.Errorf("AssertPrivate needs at least one response body")
		return
	}
	since := logs.Since(mark)
	records := 0
	for _, record := range strings.Split(since, "\n") {
		if strings.Contains(record, marker) {
			records++
		}
	}
	if records != 1 {
		t.Errorf("%d log records since mark contain marker %q, want 1:\n%s", records, marker, since)
	}
	for i, body := range bodies {
		if body == "" {
			t.Errorf("response %d is empty", i)
			continue
		}
		if strings.Contains(body, marker) {
			t.Errorf("response %d exposes marker %q: %q", i, marker, body)
		}
	}
}
