// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package restapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"
	"go.opentelemetry.io/otel/trace"
)

func TestErrorMethods(t *testing.T) {
	cause := errors.New("private-cause")
	e := &Error{Status: http.StatusBadGateway, Message: "public-message", Cause: cause}
	if e.Error() != "public-message" {
		t.Errorf("Error() = %q, want the public message", e.Error())
	}
	if !errors.Is(fmt.Errorf("outer: %w", e), cause) {
		t.Error("a wrapped Error does not unwrap to its Cause")
	}
}

func TestAccepts(t *testing.T) {
	const jsonType = "application/json"
	for _, tt := range []struct {
		name      string
		lines     []string // each entry is one Accept header line
		mediaType string
		want      bool
	}{
		{name: "no Accept header", mediaType: jsonType, want: false},
		{name: "empty value", lines: []string{""}, mediaType: jsonType, want: false},
		{name: "exact type", lines: []string{"application/json"}, mediaType: jsonType, want: true},
		{name: "value in other case", lines: []string{"APPLICATION/JSON"}, mediaType: jsonType, want: true},
		{name: "mediaType in other case", lines: []string{"application/json"}, mediaType: "Application/JSON", want: true},
		{name: "any type", lines: []string{"*/*"}, mediaType: jsonType, want: false},
		{name: "type wildcard", lines: []string{"application/*"}, mediaType: jsonType, want: false},
		{name: "zero quality", lines: []string{"application/json;q=0"}, mediaType: jsonType, want: false},
		{name: "listed after a preferred type", lines: []string{"text/html, application/json;q=0.9"}, mediaType: jsonType, want: true},
		{name: "unparseable quality", lines: []string{"application/json;q=high"}, mediaType: jsonType, want: false},
		{name: "malformed item is skipped", lines: []string{"text/, application/json"}, mediaType: jsonType, want: true},
		{name: "empty mediaType", lines: []string{"application/json"}, mediaType: "", want: false},
		{name: "JSON on a second line", lines: []string{"text/html", "application/json"}, mediaType: jsonType, want: true},
		{name: "no line lists JSON", lines: []string{"text/html", "*/*"}, mediaType: jsonType, want: false},
		{name: "quoted comma in a listed type", lines: []string{`application/json;note="a,b"`}, mediaType: jsonType, want: true},
		{name: "JSON only inside a quoted parameter", lines: []string{`text/plain;note="x,application/json,y"`}, mediaType: jsonType, want: false},
		{name: "escaped quote inside a quoted parameter", lines: []string{`application/json;note="a\",b"`}, mediaType: jsonType, want: true},
		{name: "JSON inside a closed quote before an unclosed one", lines: []string{`text/plain;good="a,application/json,b";bad="unfinished`}, mediaType: jsonType, want: false},
		{name: "JSON after an unclosed quote", lines: []string{`text/html;note="a, application/json`}, mediaType: jsonType, want: true},
		{name: "JSON inside a quoted value after whitespace", lines: []string{`text/plain;note= "x,application/json,y"`}, mediaType: jsonType, want: false},
		{name: "JSON inside a quoted value after a stray quote", lines: []string{`a/b;p=x", c/d;n="z,application/json,w"`}, mediaType: jsonType, want: false},
		{name: "JSON after a stray quote inside a value", lines: []string{`text/html;a=b"c, application/json, d/e;f="g"`}, mediaType: jsonType, want: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/api", nil)
			for _, line := range tt.lines {
				r.Header.Add("Accept", line)
			}
			if got := Accepts(r, tt.mediaType); got != tt.want {
				t.Errorf("Accepts(Accept lines %q, %q) = %t, want %t", tt.lines, tt.mediaType, got, tt.want)
			}
		})
	}
	if Accepts(nil, "application/json") {
		t.Error("Accepts(nil request) = true, want false")
	}
}

type displayError struct{ message string }

func (e displayError) Error() string          { return "invalid input: " + e.message }
func (e displayError) DisplayMessage() string { return e.message }

type logRecord map[string]any

func newLogger(t *testing.T) (*slog.Logger, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	logger := slogt.New(t, slogt.Factory(func(w io.Writer) slog.Handler {
		return slog.NewJSONHandler(io.MultiWriter(w, &logs), nil)
	}))
	return logger, &logs
}

func records(t *testing.T, logs *bytes.Buffer) []logRecord {
	t.Helper()
	var out []logRecord
	for decoder := json.NewDecoder(logs); decoder.More(); {
		var record logRecord
		if err := decoder.Decode(&record); err != nil {
			t.Fatalf("decode log record: %v", err)
		}
		out = append(out, record)
	}
	return out
}

// serve closes the server before returning, which waits for the handler, so the
// caller reads its log lines without a race.
func serve(t *testing.T, h http.Handler, accept string) (*http.Response, string) {
	t.Helper()
	server := httptest.NewServer(h)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	server.Close()
	return resp, string(body)
}

type writeCase struct {
	name       string
	err        error
	accept     string
	wantStatus int
	// wantBody replaces {id} with the logged log_correlation_id.
	wantBody    string
	wantType    string
	wantLog     logRecord // nil means no log line
	wantNoAttrs []string
}

func TestWriteError(t *testing.T) {
	privateCause := errors.New("private-cause")
	const plain, jsonType = "text/plain; charset=utf-8", "application/json"
	tests := []writeCase{
		{
			name:       "error without a cause or log message sends only the public response",
			err:        &Error{Status: http.StatusNotFound, Message: "resource not found"},
			wantStatus: http.StatusNotFound, wantBody: "resource not found\n", wantType: plain,
		},
		{
			name: "LogMessage logs at ERROR with status, cause and attrs",
			err: &Error{
				Status: http.StatusBadGateway, Message: "Could not read the resource.", Cause: privateCause,
				LogMessage: "upstream request failed", LogAttrs: []any{"resource_id", 42},
			},
			wantStatus: http.StatusBadGateway, wantBody: "Could not read the resource.\n", wantType: plain,
			wantLog: logRecord{
				"level": "ERROR", "msg": "upstream request failed", "status": float64(502),
				"error": "private-cause", "resource_id": float64(42),
			},
		},
		{
			name: "LogLevel overrides ERROR",
			err: &Error{
				Status: http.StatusBadGateway, Message: "Could not read the resource.", Cause: privateCause,
				LogMessage: "upstream request failed", LogLevel: slog.LevelWarn,
			},
			wantStatus: http.StatusBadGateway, wantBody: "Could not read the resource.\n", wantType: plain,
			wantLog: logRecord{"level": "WARN", "msg": "upstream request failed", "status": float64(502), "error": "private-cause"},
		},
		{
			name:       "level the logger drops logs nothing and sends no ID",
			err:        &Error{Status: http.StatusConflict, Message: "stale write", LogMessage: "version conflict", LogLevel: slog.LevelDebug},
			accept:     "application/json",
			wantStatus: http.StatusConflict, wantBody: `{"error":"stale write"}` + "\n", wantType: jsonType,
		},
		{
			name:       "nil Cause logs no error attribute",
			err:        &Error{Status: http.StatusConflict, Message: "stale write", LogMessage: "version conflict", LogLevel: slog.LevelInfo},
			wantStatus: http.StatusConflict, wantBody: "stale write\n", wantType: plain,
			wantLog:     logRecord{"level": "INFO", "msg": "version conflict", "status": float64(409)},
			wantNoAttrs: []string{"error"},
		},
		{
			name:       "wrapped Error is matched through the chain",
			err:        fmt.Errorf("outer-secret: %w", &Error{Status: http.StatusBadRequest, Message: "invalid limit"}),
			wantStatus: http.StatusBadRequest, wantBody: "invalid limit\n", wantType: plain,
		},
		{
			name:       "Error wrapping a display error keeps its own status",
			err:        &Error{Status: http.StatusServiceUnavailable, Message: "results store not configured", Cause: displayError{message: "display-secret"}},
			wantStatus: http.StatusServiceUnavailable, wantBody: "results store not configured\n", wantType: plain,
			wantLog: logRecord{"level": "ERROR", "msg": "invalid input: display-secret", "status": float64(503), "error": "invalid input: display-secret"},
		},
		{
			name:       "empty Message sends the status text",
			err:        &Error{Status: http.StatusNotFound},
			wantStatus: http.StatusNotFound, wantBody: "Not Found\n", wantType: plain,
		},
		{
			name:       "empty Message on a status without a status text",
			err:        &Error{Status: 499},
			wantStatus: 499, wantBody: "HTTP 499\n", wantType: plain,
		},
		{
			name:       "Code is not sent in plain text",
			err:        &Error{Status: http.StatusConflict, Message: "stale write", Code: "version_conflict"},
			wantStatus: http.StatusConflict, wantBody: "stale write\n", wantType: plain,
		},
		{
			name:       "JSON body carries error and code",
			err:        &Error{Status: http.StatusConflict, Message: "stale write", Code: "version_conflict"},
			accept:     "application/json",
			wantStatus: http.StatusConflict, wantBody: `{"error":"stale write","code":"version_conflict"}` + "\n", wantType: jsonType,
		},
		{
			name:       "JSON body omits an empty code",
			err:        &Error{Status: http.StatusNotFound, Message: "resource not found"},
			accept:     "application/json",
			wantStatus: http.StatusNotFound, wantBody: `{"error":"resource not found"}` + "\n", wantType: jsonType,
		},
		{
			name:       "display error is sent as 400 without logging",
			err:        fmt.Errorf("detail-secret: %w", displayError{message: "pick one, not both"}),
			wantStatus: http.StatusBadRequest, wantBody: "pick one, not both\n", wantType: plain,
		},
		{
			name:       "display error with an empty message sends the status text",
			err:        displayError{},
			wantStatus: http.StatusBadRequest, wantBody: "Bad Request\n", wantType: plain,
		},
		{
			name:       "other error is sent as a generic 500 and logged",
			err:        privateCause,
			wantStatus: http.StatusInternalServerError, wantBody: "Internal Server Error\n", wantType: plain,
			wantLog: logRecord{"level": "ERROR", "msg": "unhandled API error", "error": "private-cause"},
		},
		{
			name:       "other error as JSON",
			err:        privateCause,
			accept:     "application/json",
			wantStatus: http.StatusInternalServerError, wantBody: `{"error":"Internal Server Error","log_correlation_id":"{id}"}` + "\n", wantType: jsonType,
			wantLog: logRecord{"level": "ERROR", "msg": "unhandled API error", "error": "private-cause"},
		},
	}
	invalidStatus := func(status int) *Error {
		return &Error{Status: status, Message: "public-message", Code: "some_code", Cause: privateCause, LogMessage: "site log message"}
	}
	invalidStatusLog := func(status int) logRecord {
		return logRecord{
			"level": "ERROR", "msg": "API error has an invalid status", "status": float64(status),
			"message": "public-message", "error": "private-cause",
		}
	}
	for _, status := range []int{0, 103, 204, 302, 399, 600} {
		tests = append(tests, writeCase{
			name:       fmt.Sprintf("status %d is sent as a generic 500", status),
			err:        invalidStatus(status),
			wantStatus: http.StatusInternalServerError, wantBody: "Internal Server Error\n", wantType: plain,
			wantLog: invalidStatusLog(status),
		})
	}
	tests = append(tests, writeCase{
		name:       "invalid status as JSON omits the code",
		err:        invalidStatus(http.StatusNoContent),
		accept:     "application/json",
		wantStatus: http.StatusInternalServerError, wantBody: `{"error":"Internal Server Error","log_correlation_id":"{id}"}` + "\n", wantType: jsonType,
		wantLog: invalidStatusLog(http.StatusNoContent),
	})

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logger, logs := newLogger(t)
			resp, body := serve(t, Handler(logger, func(http.ResponseWriter, *http.Request) error { return tt.err }), tt.accept)
			id := resp.Header.Get(CorrelationHeader)
			if wantBody := strings.ReplaceAll(tt.wantBody, "{id}", id); resp.StatusCode != tt.wantStatus || body != wantBody {
				t.Fatalf("response = %d %q, want %d %q", resp.StatusCode, body, tt.wantStatus, wantBody)
			}
			if got := resp.Header.Get("Content-Type"); got != tt.wantType {
				t.Errorf("Content-Type = %q, want %q", got, tt.wantType)
			}
			got := records(t, logs)
			if tt.wantLog == nil {
				if len(got) != 0 {
					t.Fatalf("log records = %v, want none", got)
				}
				if id != "" {
					t.Errorf("%s = %q, want none", CorrelationHeader, id)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("log records = %v, want one", got)
			}
			if id == "" || got[0]["log_correlation_id"] != id {
				t.Errorf("log_correlation_id = %v, %s = %q, want the same non-empty ID", got[0]["log_correlation_id"], CorrelationHeader, id)
			}
			for key, want := range tt.wantLog {
				if got[0][key] != want {
					t.Errorf("log %s = %v, want %v", key, got[0][key], want)
				}
			}
			for _, key := range tt.wantNoAttrs {
				if value, ok := got[0][key]; ok {
					t.Errorf("log has %s = %v, want it absent", key, value)
				}
			}
		})
	}
}

func TestWriteErrorCorrelation(t *testing.T) {
	logged := &Error{Status: http.StatusBadGateway, Message: "upstream failed", LogMessage: "upstream request failed"}
	t.Run("each error gets a new ID", func(t *testing.T) {
		logger, _ := newLogger(t)
		h := Handler(logger, func(http.ResponseWriter, *http.Request) error { return logged })
		first, _ := serve(t, h, "")
		second, _ := serve(t, h, "")
		if a, b := first.Header.Get(CorrelationHeader), second.Header.Get(CorrelationHeader); a == "" || a == b {
			t.Errorf("IDs = %q, %q, want two different non-empty IDs", a, b)
		}
	})
	t.Run("valid span adds trace_id to the log line", func(t *testing.T) {
		logger, logs := newLogger(t)
		span := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{1}})
		inner := Handler(logger, func(http.ResponseWriter, *http.Request) error { return logged })
		serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			inner.ServeHTTP(w, r.WithContext(trace.ContextWithSpanContext(r.Context(), span)))
		}), "")
		if got := records(t, logs); len(got) != 1 || got[0]["trace_id"] != span.TraceID().String() {
			t.Errorf("log records = %v, want one with trace_id %s", got, span.TraceID())
		}
	})
	t.Run("no span logs no trace_id", func(t *testing.T) {
		logger, logs := newLogger(t)
		serve(t, Handler(logger, func(http.ResponseWriter, *http.Request) error { return logged }), "")
		if got := records(t, logs); len(got) != 1 || got[0]["trace_id"] != nil {
			t.Errorf("log records = %v, want one without trace_id", got)
		}
	})
}

func TestWriteErrorVary(t *testing.T) {
	for _, tt := range []struct {
		name     string
		existing []string
		want     []string
	}{
		{name: "added when absent", want: []string{"Accept"}},
		{name: "added beside a field that only starts with Accept", existing: []string{"Accept-Encoding"}, want: []string{"Accept-Encoding", "Accept"}},
		{name: "kept when already listed in another case", existing: []string{"Origin, accept"}, want: []string{"Origin, accept"}},
	} {
		for _, accept := range []string{"", "application/json"} {
			t.Run(fmt.Sprintf("%s (Accept %q)", tt.name, accept), func(t *testing.T) {
				resp, _ := serve(t, Handler(slogt.New(t), func(w http.ResponseWriter, _ *http.Request) error {
					for _, value := range tt.existing {
						w.Header().Add("Vary", value)
					}
					return &Error{Status: http.StatusNotFound, Message: "resource not found"}
				}), accept)
				if got := resp.Header.Values("Vary"); !slices.Equal(got, tt.want) {
					t.Errorf("Vary = %q, want %q", got, tt.want)
				}
			})
		}
	}
}

func TestHandler(t *testing.T) {
	t.Run("nil error leaves the response to fn", func(t *testing.T) {
		logger, logs := newLogger(t)
		resp, body := serve(t, Handler(logger, func(w http.ResponseWriter, _ *http.Request) error {
			w.WriteHeader(http.StatusNoContent)
			return nil
		}), "application/json")
		if resp.StatusCode != http.StatusNoContent || body != "" {
			t.Fatalf("response = %d %q, want 204 with no body", resp.StatusCode, body)
		}
		if got := resp.Header.Values("Vary"); len(got) != 0 {
			t.Errorf("Vary = %q, want none", got)
		}
		if got := records(t, logs); len(got) != 0 {
			t.Errorf("log records = %v, want none", got)
		}
	})
}

type failingWriter struct{ header http.Header }

func (f *failingWriter) Header() http.Header       { return f.header }
func (f *failingWriter) WriteHeader(int)           {}
func (f *failingWriter) Write([]byte) (int, error) { return 0, errors.New("connection reset") }

func TestWriteErrorEdgeInputs(t *testing.T) {
	request := func() *http.Request { return httptest.NewRequest(http.MethodGet, "/api", nil) }
	for _, tt := range []struct {
		name       string
		write      func(w http.ResponseWriter, logger *slog.Logger)
		wantStatus int
		wantBody   string
		wantMsg    string // "" means no log line
	}{
		{
			name:       "nil error is an unhandled error",
			write:      func(w http.ResponseWriter, logger *slog.Logger) { WriteError(w, request(), logger, nil) },
			wantStatus: http.StatusInternalServerError, wantBody: "Internal Server Error\n", wantMsg: "unhandled API error",
		},
		{
			name:       "nil *Error is a programming error",
			write:      func(w http.ResponseWriter, logger *slog.Logger) { WriteError(w, request(), logger, (*Error)(nil)) },
			wantStatus: http.StatusInternalServerError, wantBody: "Internal Server Error\n", wantMsg: "API error is a nil *restapi.Error",
		},
		{
			name: "typed-nil cause can be logged",
			write: func(w http.ResponseWriter, logger *slog.Logger) {
				WriteError(w, request(), logger, &Error{Status: http.StatusInternalServerError, Cause: (*displayError)(nil)})
			},
			wantStatus: http.StatusInternalServerError, wantBody: "Internal Server Error\n", wantMsg: "<nil>",
		},
		{
			name: "nil request gets plain text",
			write: func(w http.ResponseWriter, logger *slog.Logger) {
				WriteError(w, nil, logger, &Error{Status: http.StatusNotFound, Message: "resource not found"})
			},
			wantStatus: http.StatusNotFound, wantBody: "resource not found\n",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			logger, logs := newLogger(t)
			rec := httptest.NewRecorder()
			tt.write(rec, logger)
			if rec.Code != tt.wantStatus || rec.Body.String() != tt.wantBody {
				t.Fatalf("response = %d %q, want %d %q", rec.Code, rec.Body.String(), tt.wantStatus, tt.wantBody)
			}
			got := records(t, logs)
			switch {
			case tt.wantMsg == "" && len(got) != 0:
				t.Errorf("log records = %v, want none", got)
			case tt.wantMsg != "" && (len(got) != 1 || got[0]["msg"] != tt.wantMsg || got[0]["level"] != "ERROR"):
				t.Errorf("log records = %v, want one ERROR %q", got, tt.wantMsg)
			}
		})
	}
	t.Run("JSON write failure after a logged error reuses its ID", func(t *testing.T) {
		logger, logs := newLogger(t)
		r := request()
		r.Header.Set("Accept", "application/json")
		w := &failingWriter{header: http.Header{}}
		WriteError(w, r, logger, &Error{Status: http.StatusBadGateway, LogMessage: "upstream request failed"})
		got := records(t, logs)
		if id := w.header.Get(CorrelationHeader); len(got) != 2 || id == "" ||
			got[0]["log_correlation_id"] != id || got[1]["log_correlation_id"] != id {
			t.Errorf("log records = %v, want two with %s %q", got, CorrelationHeader, id)
		}
	})
	t.Run("JSON write failure is logged once", func(t *testing.T) {
		logger, logs := newLogger(t)
		r := request()
		r.Header.Set("Accept", "application/json")
		WriteError(&failingWriter{header: http.Header{}}, r, logger, &Error{Status: http.StatusNotFound, Message: "resource not found"})
		if got := records(t, logs); len(got) != 1 || got[0]["msg"] != "failed to write API error response" ||
			got[0]["error"] != "connection reset" || got[0]["log_correlation_id"] != nil {
			t.Errorf("log records = %v, want one write failure without an ID", got)
		}
	})
}

type marshalCase struct {
	name       string
	status     int
	value      any
	accept     string
	wantStatus int
	wantBody   string // {id} is replaced with the CorrelationHeader value
	wantLog    string // substring of the one ERROR record, "" means no record
}

func TestWriteJSON(t *testing.T) {
	var encoded bytes.Buffer
	escaped := map[string]string{"html": "<b>&</b>"}
	if err := json.NewEncoder(&encoded).Encode(escaped); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []marshalCase{
		{name: "encodable value matches json.Encoder", status: http.StatusOK, value: escaped, wantStatus: http.StatusOK, wantBody: encoded.String()},
		{name: "nil value", status: http.StatusOK, value: nil, wantStatus: http.StatusOK, wantBody: "null\n"},
		{name: "typed non-2xx body", status: http.StatusConflict, value: map[string]string{"state": "used"}, wantStatus: http.StatusConflict, wantBody: `{"state":"used"}` + "\n"},
		{name: "unencodable value on 200 becomes 500", status: http.StatusOK, value: make(chan int), wantStatus: http.StatusInternalServerError, wantBody: "failed to marshal response\n", wantLog: "unsupported type"},
		{name: "unencodable value as JSON", status: http.StatusOK, value: make(chan int), accept: "application/json", wantStatus: http.StatusInternalServerError, wantBody: `{"error":"failed to marshal response","log_correlation_id":"{id}"}` + "\n", wantLog: "unsupported type"},
		{name: "unencodable value keeps a 4xx", status: http.StatusConflict, value: make(chan int), wantStatus: http.StatusConflict, wantBody: "failed to marshal response\n", wantLog: "unsupported type"},
		{name: "1xx cannot carry a body", status: http.StatusContinue, value: "x", wantStatus: http.StatusInternalServerError, wantBody: "Internal Server Error\n", wantLog: "status 100"},
		{name: "204 cannot carry a body", status: http.StatusNoContent, value: "x", wantStatus: http.StatusInternalServerError, wantBody: "Internal Server Error\n", wantLog: "status 204"},
		{name: "205 cannot carry a body", status: http.StatusResetContent, value: "x", wantStatus: http.StatusInternalServerError, wantBody: "Internal Server Error\n", wantLog: "status 205"},
		{name: "304 cannot carry a body", status: http.StatusNotModified, value: "x", wantStatus: http.StatusInternalServerError, wantBody: "Internal Server Error\n", wantLog: "status 304"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logger, logs := newLogger(t)
			h := Handler(logger, func(w http.ResponseWriter, _ *http.Request) error {
				return WriteJSON(w, tc.status, tc.value)
			})
			resp, body := serve(t, h, tc.accept)
			wantBody := strings.ReplaceAll(tc.wantBody, "{id}", resp.Header.Get(CorrelationHeader))
			if resp.StatusCode != tc.wantStatus || body != wantBody {
				t.Fatalf("response = %d %q, want %d %q", resp.StatusCode, body, tc.wantStatus, wantBody)
			}
			got := records(t, logs)
			if tc.wantLog == "" {
				if contentType := resp.Header.Get("Content-Type"); contentType != "application/json" {
					t.Errorf("Content-Type = %q, want application/json", contentType)
				}
				if len(got) != 0 {
					t.Errorf("log records = %v, want none", got)
				}
				return
			}
			if len(got) != 1 || got[0]["level"] != "ERROR" || !strings.Contains(fmt.Sprint(got[0]), tc.wantLog) {
				t.Errorf("log records = %v, want one ERROR record containing %q", got, tc.wantLog)
			}
		})
	}
}

func TestWriteJSONWriteFailure(t *testing.T) {
	w := &failingWriter{header: http.Header{}}
	err := WriteJSON(w, http.StatusOK, map[string]int{"n": 1})
	var writeErr *BodyWriteError
	if !errors.As(err, &writeErr) {
		t.Fatalf("WriteJSON() = %v, want a *BodyWriteError", err)
	}
	if !strings.Contains(writeErr.Error(), "connection reset") {
		t.Errorf("Error() = %q, want the write error", writeErr.Error())
	}

	logger, logs := newLogger(t)
	WriteError(w, httptest.NewRequest(http.MethodGet, "/", nil), logger, fmt.Errorf("handler: %w", err))
	got := records(t, logs)
	if len(got) != 1 || got[0]["level"] != "ERROR" || !strings.Contains(fmt.Sprint(got[0]), "connection reset") {
		t.Errorf("log records = %v, want one ERROR record with the write error", got)
	}
	if w.header.Get("Vary") != "" {
		t.Error("WriteError touched the response after a *BodyWriteError, want nothing sent")
	}
}
