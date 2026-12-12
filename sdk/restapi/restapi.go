// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package restapi is the response pattern for Remediation Orchestrator JSON APIs.
// A handler returns an error instead of writing one, and is registered through
// Handler:
//
//	mux.Handle("GET /runs/{id}", restapi.Handler(logger, getRun))
//
// WriteError turns the error into one public response and logs its private
// detail. An *Error carries the public Status, Message and optional Code, and a
// private Cause that is logged and never sent.
// The body is Body as JSON when the request's Accept lists application/json, and
// plain text otherwise. Success bodies go through WriteJSON, which marshals
// before writing so an encoding failure still produces an error response.
//
// Tests use package restapitest to serve a route in both forms and to check that
// a private cause reaches the log and not the response.
package restapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"unicode"

	"go.opentelemetry.io/otel/trace"
)

// CorrelationHeader carries the ID of the log line an error response was
// logged under. The JSON body repeats it as log_correlation_id.
const CorrelationHeader = "X-Log-Correlation-ID"

// Error is an API failure. Status, Message and Code are public. Cause, LogMessage,
// LogLevel and LogAttrs never reach the client.
type Error struct {
	// Status must be a 4xx or 5xx code. WriteError sends any other value as a
	// generic 500.
	Status int
	// Message must not contain Cause. An empty Message sends the status text.
	Message string
	// Code is a machine-readable reason, sent only in the JSON body.
	Code  string
	Cause error
	// LogMessage is the log line's text. If empty, a supplied Cause provides it.
	// WriteError logs the status, Cause and LogAttrs at LogLevel (default ERROR).
	LogMessage string
	LogLevel   slog.Leveler
	LogAttrs   []any
}

// Error returns Message, so wrapping an Error never puts Cause into error text.
func (e *Error) Error() string { return e.Message }

// Unwrap returns Cause. It is nil-safe because errors.As walks a chain that may
// hold a typed-nil *Error.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func (e *Error) publicMessage() string {
	status := e.status()
	if status != e.Status || e.Message == "" {
		return statusText(status)
	}
	return e.Message
}

func (e *Error) status() int {
	if e.Status < 400 || e.Status > 599 {
		return http.StatusInternalServerError
	}
	return e.Status
}

// Body is the JSON error body.
type Body struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
	// LogCorrelationID is a lookup key for the server log line of this error. It
	// is present only when that line was logged, and the line may still be lost
	// to sampling or retention.
	LogCorrelationID string `json:"log_correlation_id,omitempty"`
} // @name ErrorBody

// BodyWriteError reports a body write that failed after the status was sent.
// WriteError logs it and sends nothing more.
type BodyWriteError struct{ Err error }

func (e *BodyWriteError) Error() string { return "write response: " + e.Err.Error() }

// Unwrap returns Err.
func (e *BodyWriteError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// statusText falls back to "HTTP <status>" because http.StatusText is empty for
// valid codes for which it provides no text, such as 499.
func statusText(status int) string {
	if text := http.StatusText(status); text != "" {
		return text
	}
	return "HTTP " + strconv.Itoa(status)
}

// Accepts reports whether any of r's Accept header lines lists mediaType
// itself, compared without case, with a quality above zero. Accept is
// list-valued, so an item on a second header line counts. Wildcards such as */*
// do not match, so a client that lists no type keeps the default response.
// A comma inside a quoted parameter value does not split items. Malformed items
// are skipped. A nil r or an empty mediaType never matches.
func Accepts(r *http.Request, mediaType string) bool {
	if r == nil || mediaType == "" {
		return false
	}
	for _, line := range r.Header.Values("Accept") {
		for _, item := range splitAcceptItems(line) {
			listed, params, err := mime.ParseMediaType(strings.TrimSpace(item))
			if err != nil || !strings.EqualFold(listed, mediaType) {
				continue
			}
			quality := 1.0
			if raw, ok := params["q"]; ok {
				quality, err = strconv.ParseFloat(raw, 64)
				if err != nil {
					continue
				}
			}
			if quality > 0 {
				return true
			}
		}
	}
	return false
}

// splitAcceptItems splits an Accept line on the commas outside quoted strings.
// A quote opens a quoted string only where a parameter value starts: after "="
// and any whitespace.
// A backslash in a quoted string escapes the next character. An unclosed quote
// invalidates its item, and the commas after it split the rest of the line into
// items.
func splitAcceptItems(line string) []string {
	var items []string
	var start, openQuote int
	var quoted, escaped bool
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case escaped:
			escaped = false
		case quoted && c == '\\':
			escaped = true
		case quoted && c == '"':
			quoted = false
		case !quoted && c == '"' && startsValue(line[start:i]):
			quoted, openQuote = true, i
		case !quoted && c == ',':
			items = append(items, line[start:i])
			start = i + 1
		}
	}
	if quoted {
		afterQuote := strings.Split(line[openQuote+1:], ",")
		return append(items, afterQuote[1:]...)
	}
	return append(items, line[start:])
}

// startsValue reports whether a quote after prefix begins a parameter value.
func startsValue(prefix string) bool {
	return strings.HasSuffix(strings.TrimRightFunc(prefix, unicode.IsSpace), "=")
}

// Handler adapts fn to an http.HandlerFunc. A non-nil error from fn goes to
// WriteError with logger, so fn must not write a response before returning an
// error. The exception is a *BodyWriteError, such as WriteJSON returns, which
// WriteError only logs. logger and fn must not be nil.
func Handler(logger *slog.Logger, fn func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := fn(w, r); err != nil {
			WriteError(w, r, logger, err)
		}
	}
}

// WriteError sends err as the response and logs its private detail. It must be
// called before anything else is written to w, unless err holds a
// *BodyWriteError.
//
//   - A non-nil *BodyWriteError is logged at ERROR without another write.
//   - The first *Error in err's chain sends its Status, Message and Code. It logs
//     one line when Cause or LogMessage is supplied. An invalid status is logged
//     at ERROR and sent as a generic 500.
//   - Otherwise an error with a DisplayMessage method sends 400 with that message
//     and logs nothing.
//   - Any other error, nil included, sends a generic 500 and logs err at ERROR.
//
// An empty message sends the status text, or "HTTP <status>" when Go provides no
// text for the status. The body is JSON when r's Accept header
// lists application/json, and plain text otherwise. A logged line carries a new
// log_correlation_id, and trace_id when r has a valid span. The response sends
// that ID in CorrelationHeader and in the JSON body. logger must not be nil.
func WriteError(w http.ResponseWriter, r *http.Request, logger *slog.Logger, err error) {
	ctx := context.Background()
	if r != nil {
		ctx = r.Context()
	}
	// A typed-nil *BodyWriteError falls through to classify as an unhandled error.
	var sent *BodyWriteError
	if errors.As(err, &sent) && sent != nil {
		correlated(ctx, logger, "").ErrorContext(ctx, "failed to write API response", "error", sent.Err)
		return
	}
	status, message, code, id := classify(ctx, logger, err)
	if message == "" {
		message = statusText(status)
	}
	addVaryAccept(w.Header())
	if id != "" {
		w.Header().Set(CorrelationHeader, id)
	} else {
		w.Header().Del(CorrelationHeader)
	}
	if !Accepts(r, "application/json") {
		http.Error(w, message, status)
		return
	}
	// Match http.Error's header handling so both forms behave alike.
	header := w.Header()
	header.Del("Content-Length")
	header.Set("Content-Type", "application/json")
	header.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if writeErr := json.NewEncoder(w).Encode(Body{Error: message, Code: code, LogCorrelationID: id}); writeErr != nil {
		correlated(ctx, logger, id).ErrorContext(ctx, "failed to write API error response", "error", writeErr)
	}
}

// logLine logs one line with a new correlation ID and returns the ID. It returns
// "" without logging when logger drops level.
func logLine(ctx context.Context, logger *slog.Logger, level slog.Level, message string, attrs ...any) string {
	if !logger.Enabled(ctx, level) {
		return ""
	}
	id := rand.Text()
	correlated(ctx, logger, id).Log(ctx, level, message, attrs...)
	return id
}

// correlated adds id, when not empty, and the trace_id of a valid span in ctx
// to logger. Binding them with With keeps a dangling key in a caller's
// attributes from taking one of them as its value.
func correlated(ctx context.Context, logger *slog.Logger, id string) *slog.Logger {
	var attrs []any
	if id != "" {
		attrs = append(attrs, "log_correlation_id", id)
	}
	if span := trace.SpanContextFromContext(ctx); span.IsValid() {
		attrs = append(attrs, "trace_id", span.TraceID().String())
	}
	return logger.With(attrs...)
}

func classify(ctx context.Context, logger *slog.Logger, err error) (status int, message, code, id string) {
	var failure *Error
	if errors.As(err, &failure) {
		return classifyError(ctx, logger, failure)
	}
	var display interface{ DisplayMessage() string }
	if errors.As(err, &display) {
		return http.StatusBadRequest, display.DisplayMessage(), "", ""
	}
	id = logLine(ctx, logger, slog.LevelError, "unhandled API error", "error", err)
	return http.StatusInternalServerError, "", "", id
}

func classifyError(ctx context.Context, logger *slog.Logger, e *Error) (status int, message, code, id string) {
	// A nil *Error matches errors.As but has no fields to read.
	if e == nil {
		id = logLine(ctx, logger, slog.LevelError, "API error is a nil *restapi.Error")
		return http.StatusInternalServerError, "", "", id
	}
	attrs := []any{"status", e.Status}
	if e.Cause != nil {
		attrs = append(attrs, "error", e.Cause)
	}
	attrs = append(attrs, e.LogAttrs...)
	// A 1xx is provisional, a 204 or 304 cannot carry the body, and a 2xx or 3xx
	// is not an error, so an out-of-range Status is a programming error.
	if e.status() != e.Status {
		id = logLine(ctx, logger, slog.LevelError, "API error has an invalid status", append(attrs, "message", e.Message)...)
		return http.StatusInternalServerError, "", "", id
	}
	if e.LogMessage != "" || e.Cause != nil {
		message := e.LogMessage
		if message == "" {
			message = fmt.Sprint(e.Cause)
		}
		level := slog.LevelError
		if e.LogLevel != nil {
			level = e.LogLevel.Level()
		}
		id = logLine(ctx, logger, level, message, attrs...)
	}
	return e.Status, e.publicMessage(), e.Code, id
}

// addVaryAccept keeps caches from serving a stored JSON error to a client that
// asked for text, or the reverse.
func addVaryAccept(header http.Header) {
	for _, value := range header.Values("Vary") {
		for field := range strings.SplitSeq(value, ",") {
			if strings.EqualFold(strings.TrimSpace(field), "Accept") {
				return
			}
		}
	}
	header.Add("Vary", "Accept")
}

// WriteJSON writes v as the JSON response body with status. It marshals v before
// writing anything, so a marshal failure leaves w untouched and returns an *Error
// with the message "failed to marshal response": status when status is a 4xx or
// 5xx, 500 otherwise. status must allow a body. A 1xx, 204, 205 or 304 writes
// nothing and returns a 500 *Error. Use w.WriteHeader for those. A write failure
// after the status is sent is returned as a *BodyWriteError.
func WriteJSON(w http.ResponseWriter, status int, v any) error {
	if status < 200 || status > 599 || status == http.StatusNoContent ||
		status == http.StatusResetContent || status == http.StatusNotModified {
		return &Error{
			Status:     http.StatusInternalServerError,
			Cause:      fmt.Errorf("status %d cannot carry a JSON body", status),
			LogMessage: "invalid JSON response status",
		}
	}
	body, err := json.Marshal(v)
	if err != nil {
		failure := &Error{Status: status, Message: "failed to marshal response", Cause: err, LogMessage: "failed to marshal response"}
		if status < 400 {
			failure.Status = http.StatusInternalServerError
		}
		return failure
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err = w.Write(append(body, '\n')); err != nil {
		return &BodyWriteError{Err: err}
	}
	return nil
}
