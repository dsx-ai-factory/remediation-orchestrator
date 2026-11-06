// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package gcpsim

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// Fixture serializes provider requests with authenticated reset and observation.
// Reset is intended between test runs, after their workflows have finished.
type Fixture struct {
	mu            sync.Mutex
	simulator     *GCPSimulator
	seed          Seed
	token         string
	seedDigest    string
	fault         Fault
	requests      []Receipt
	totalRequests uint64
}

// Fault affects the next POST to Path. Operation errors are decided before
// applying any action; response-lost commits the action before returning 504.
type Fault struct {
	Mode string `json:"mode"`
	Path string `json:"path,omitempty"`
	Code string `json:"code,omitempty"`
}

type Receipt struct {
	Method          string          `json:"method"`
	Path            string          `json:"path"`
	Query           string          `json:"query,omitempty"`
	RequestID       string          `json:"request_id,omitempty"`
	Body            json.RawMessage `json:"body,omitempty"`
	BodyPreview     string          `json:"body_preview,omitempty"`
	BodySHA256      string          `json:"body_sha256,omitempty"`
	BodyBytes       int             `json:"body_bytes,omitempty"`
	BodyTruncated   bool            `json:"body_truncated,omitempty"`
	TargetTruncated bool            `json:"target_truncated,omitempty"`
	TargetSHA256    string          `json:"target_sha256,omitempty"`
	Status          int             `json:"status"`
	OperationName   string          `json:"operation_name,omitempty"`
}

// Observation distinguishes attempted HTTP requests, accepted operations and
// applied actions. SDK retries and Temporal activity retries both appear as
// HTTP attempts; receipts alone do not identify the retrying layer.
type Observation struct {
	SeedDigest         string                 `json:"seed_digest"`
	Generation         uint64                 `json:"generation"`
	State              Seed                   `json:"state"`
	Operations         []*computepb.Operation `json:"operations"`
	AcceptedOperations uint64                 `json:"accepted_operations"`
	AppliedActions     map[string]uint64      `json:"applied_actions"`
	Requests           []Receipt              `json:"requests"`
	TotalRequests      uint64                 `json:"total_requests"`
	DroppedRequests    uint64                 `json:"dropped_requests"`
}

func NewFixture(simulator *GCPSimulator, seed Seed, token string) (*Fixture, error) {
	if simulator == nil {
		return nil, fmt.Errorf("simulator is required")
	}
	if len(token) < 24 {
		return nil, fmt.Errorf("fixture control token must have at least 24 characters")
	}
	copy := cloneSeed(seed)
	if err := simulator.Reset(copy); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(copy)
	if err != nil {
		return nil, err
	}
	encoded, err = canonicalJSON(encoded)
	if err != nil {
		return nil, err
	}
	return &Fixture{simulator: simulator, seed: copy, token: token, seedDigest: fmt.Sprintf("%x", sha256.Sum256(encoded))}, nil
}

func (f *Fixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	control := strings.HasPrefix(r.URL.Path, "/__fixture/")
	if control {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+f.token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}
	var body []byte
	if !control || (r.URL.Path == "/__fixture/fault" && r.Method == http.MethodPost) {
		limit := int64(1 << 20)
		if control {
			limit = 4096
		}
		var err error
		body, err = io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
		if err != nil {
			http.Error(w, "cannot read request body", http.StatusRequestEntityTooLarge)
			return
		}
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	response := httptest.NewRecorder()
	f.serveBuffered(response, r, body, control)
	writeResponse(w, response)
}

func (f *Fixture) serveBuffered(w *httptest.ResponseRecorder, r *http.Request, body []byte, control bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if control {
		f.control(w, r)
		return
	}
	fault := Fault{}
	if r.Method == http.MethodPost && r.URL.Path == f.fault.Path {
		fault = f.fault
		f.fault = Fault{}
	}
	response := httptest.NewRecorder()
	if fault.Mode == "service-error" {
		http.Error(response, "injected service failure", http.StatusServiceUnavailable)
	} else {
		if fault.Mode == "operation-error" {
			r = r.WithContext(context.WithValue(r.Context(), operationErrorKey{}, fault.Code))
		}
		f.simulator.ServeHTTP(response, r)
	}
	var operation computepb.Operation
	if r.Method == http.MethodPost && response.Code == 200 {
		_ = protojson.Unmarshal(response.Body.Bytes(), &operation)
	}
	if fault.Mode == "response-lost" && response.Code == 200 {
		response = httptest.NewRecorder()
		http.Error(response, "injected response failure", http.StatusGatewayTimeout)
	}
	receipt := Receipt{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, RequestID: r.URL.Query().Get("requestId"), Status: response.Code, OperationName: operation.GetName(), BodyBytes: len(body)}
	// Bound retained bytes as well as entry count. Copy prefixes so a short
	// receipt cannot keep an entire oversized request allocation alive.
	const previewLimit = 4096
	for _, field := range []*string{&receipt.Method, &receipt.Path, &receipt.Query, &receipt.RequestID} {
		if len(*field) > previewLimit {
			receipt.TargetTruncated = true
			*field = strings.Clone((*field)[:previewLimit])
		} else {
			*field = strings.Clone(*field)
		}
	}
	if receipt.TargetTruncated {
		receipt.TargetSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(r.URL.RequestURI())))
	}
	if len(body) > 0 {
		receipt.BodySHA256 = fmt.Sprintf("%x", sha256.Sum256(body))
	}
	if len(body) <= previewLimit && json.Valid(body) {
		receipt.Body = append(json.RawMessage(nil), body...)
	} else if len(body) > 0 {
		receipt.BodyTruncated = len(body) > previewLimit
		receipt.BodyPreview = string(body[:min(len(body), previewLimit)])
	}
	f.totalRequests++
	f.requests = append(f.requests, receipt)
	if len(f.requests) > 256 {
		copy(f.requests, f.requests[len(f.requests)-256:])
		f.requests = f.requests[:256]
	}
	writeResponse(w, response)
}

func (f *Fixture) control(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/__fixture/state":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		f.writeObservation(w)
	case "/__fixture/reset":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := f.simulator.Reset(f.seed); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		f.fault = Fault{}
		f.requests = nil
		f.totalRequests = 0
		f.writeObservation(w)
	case "/__fixture/fault":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var fault Fault
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&fault); err != nil {
			http.Error(w, "invalid fault", 400)
			return
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			http.Error(w, "unexpected trailing input", 400)
			return
		}
		if fault.Mode == "" {
			f.fault = Fault{}
			f.writeObservation(w)
			return
		}
		if fault.Mode != "service-error" && fault.Mode != "response-lost" && fault.Mode != "operation-error" {
			http.Error(w, "unknown fault mode", 400)
			return
		}
		target, err := http.NewRequest(http.MethodPost, fault.Path, nil)
		if err != nil || !strings.HasPrefix(fault.Path, "/compute/v1/") || target.URL.RawQuery != "" {
			http.Error(w, "invalid fault path", 400)
			return
		}
		_, pattern := f.simulator.mux.Handler(target)
		if !strings.HasPrefix(pattern, "POST ") {
			http.Error(w, "fault must target a mutation endpoint", 400)
			return
		}
		if fault.Mode == "operation-error" && fault.Code == "" {
			fault.Code = "INTERNAL_ERROR"
		}
		f.fault = fault
		f.writeObservation(w)
	default:
		http.NotFound(w, r)
	}
}

func (f *Fixture) writeObservation(w http.ResponseWriter) {
	s := f.simulator
	s.mu.RLock()
	observation := Observation{SeedDigest: f.seedDigest, Generation: s.generation, State: s.snapshotLocked(), AcceptedOperations: s.operationCount, AppliedActions: maps.Clone(s.appliedActions), Requests: f.requests, TotalRequests: f.totalRequests, DroppedRequests: f.totalRequests - uint64(len(f.requests))}
	for _, key := range sortedKeys(s.operations) {
		observation.Operations = append(observation.Operations, proto.Clone(s.operations[key]).(*computepb.Operation))
	}
	s.mu.RUnlock()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(observation); err != nil {
		s.log.Error("encode fixture observation", "error", err)
	}
}
