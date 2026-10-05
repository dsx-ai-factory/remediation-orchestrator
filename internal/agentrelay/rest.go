// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package agentrelay implements the data-hall Agent's NICo REST and gRPC relays.
package agentrelay

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"
)

const (
	relayAPIVersion      = "v1"
	nicoRESTRelayTarget  = "nico_rest"
	relayRESTPath        = "/v1/relay/rest"
	maxRelayRequestBytes = 1 << 20
)

type relayRESTRequest struct {
	APIVersion    string `json:"api_version"`
	TargetService string `json:"target_service"`
	RESTRequest
}

func (r relayRESTRequest) validateTransport() error {
	if r.APIVersion != relayAPIVersion {
		return fmt.Errorf("unsupported api_version %q", r.APIVersion)
	}
	if r.TargetService != nicoRESTRelayTarget {
		return fmt.Errorf("unsupported target_service %q", r.TargetService)
	}
	return nil
}

// RESTHandler accepts authenticated relay envelopes and sends them to NICo.
type RESTHandler struct {
	executor *RESTExecutor
	logger   *slog.Logger
	metrics  *Metrics
}

// NewRESTHandler creates the inbound HTTP adapter for a NICo REST executor.
func NewRESTHandler(executor *RESTExecutor, logger *slog.Logger, metrics *Metrics) (*RESTHandler, error) {
	if executor == nil {
		return nil, errors.New("REST executor is required")
	}
	if logger == nil {
		return nil, errors.New("logger is required")
	}
	if metrics == nil {
		return nil, errors.New("metrics are required")
	}
	return &RESTHandler{
		executor: executor,
		logger:   logger,
		metrics:  metrics,
	}, nil
}

// ServeHTTP implements POST /v1/relay/rest. TLS client authentication belongs
// to the server configuration; this handler makes the authorization boundary
// explicit by only accepting the fixed NICo target and safe relay metadata.
func (h *RESTHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	recorder := &statusResponseWriter{ResponseWriter: w, statusCode: http.StatusOK}
	w = recorder
	requestID := ""
	nicoMethod := ""
	nicoPath := ""
	upstreamStatusCode := 0
	defer func() {
		duration := time.Since(started)
		h.logger.InfoContext(r.Context(), "REST relay request completed",
			slog.String("request_id", boundedLogValue(requestID)),
			slog.String("nico_method", boundedLogValue(nicoMethod)),
			slog.String("nico_path", boundedLogValue(nicoPath)),
			slog.Int("relay_status_code", recorder.statusCode),
			slog.Int("upstream_status_code", upstreamStatusCode),
			slog.Duration("duration", duration),
		)
		h.metrics.observeDownstreamRequest(r.Context(), protocolREST, restOperation(nicoMethod), restStatus(recorder.statusCode, upstreamStatusCode), duration)
	}()

	if r.URL.Path != relayRESTPath {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method must be POST", http.StatusMethodNotAllowed)
		return
	}

	r.Body = http.MaxBytesReader(recorder.ResponseWriter, r.Body, maxRelayRequestBytes)
	var relay relayRESTRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&relay); err != nil {
		writeRelayDecodeError(w, err)
		return
	}
	var extra json.RawMessage
	switch err := decoder.Decode(&extra); {
	case errors.Is(err, io.EOF):
	case err == nil:
		http.Error(w, "relay request must contain one JSON object", http.StatusBadRequest)
		return
	default:
		writeRelayDecodeError(w, err)
		return
	}
	if err := relay.validateTransport(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	response, err := h.executor.Execute(r.Context(), relay.RESTRequest)
	upstreamStatusCode = response.StatusCode
	if err != nil {
		var invalid *InvalidRESTRequestError
		if errors.As(err, &invalid) {
			http.Error(w, err.Error(), http.StatusBadRequest)
		} else {
			requestID = relay.RequestID
			nicoMethod = relay.Method
			nicoPath = relay.Path
			http.Error(w, err.Error(), http.StatusBadGateway)
		}
		return
	}
	requestID = relay.RequestID
	nicoMethod = relay.Method
	nicoPath = relay.Path
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		return
	}
}

type statusResponseWriter struct {
	http.ResponseWriter
	statusCode  int
	wroteHeader bool
}

func (w *statusResponseWriter) WriteHeader(statusCode int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	w.statusCode = statusCode
	w.ResponseWriter.WriteHeader(statusCode)
}

func (w *statusResponseWriter) Write(body []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(body)
}

func writeRelayDecodeError(w http.ResponseWriter, err error) {
	var maxBytesError *http.MaxBytesError
	if errors.As(err, &maxBytesError) {
		http.Error(w, "relay request body is too large", http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(w, fmt.Sprintf("decode relay request: %v", err), http.StatusBadRequest)
}
