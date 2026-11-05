// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package bcmsim

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

// Fixture provides opt-in control endpoints for an exclusively owned simulator.
// The control token must be generated per deployment and is never recorded.
type Fixture struct {
	mu         sync.Mutex
	simulator  *BCMSimulator
	seed       Seed
	token      string
	generation uint64
	requests   []rpcRequest
	fault      string
}

// Observation is a control-plane read independent of the BCM JSON-RPC client.
type Observation struct {
	SeedDigest string       `json:"seed_digest"`
	Generation uint64       `json:"generation"`
	State      Seed         `json:"state"`
	CloseCalls []CloseCall  `json:"close_calls"`
	Requests   []rpcRequest `json:"requests"`
}

// NewFixture scopes control operations to one seeded simulator instance.
func NewFixture(simulator *BCMSimulator, seed Seed, token string) (*Fixture, error) {
	if len(token) < 24 {
		return nil, fmt.Errorf("fixture control token requires at least 24 characters")
	}
	if err := simulator.Reset(seed); err != nil {
		return nil, err
	}
	return &Fixture{simulator: simulator, seed: simulator.Snapshot(seed.Version), token: token, generation: 1}, nil
}

func (f *Fixture) observation() Observation {
	data, _ := json.Marshal(f.seed)
	sum := sha256.Sum256(data)
	return Observation{SeedDigest: hex.EncodeToString(sum[:]), Generation: f.generation, State: f.simulator.Snapshot(f.seed.Version), CloseCalls: f.simulator.GetCloseCalls(), Requests: f.requests}
}

// ServeHTTP keeps reset serialized with all RPC work, including fault injection.
func (f *Fixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.HasPrefix(r.URL.Path, "/__fixture/") {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+f.token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /__fixture/state":
		case "POST /__fixture/reset":
			if err := f.simulator.Reset(f.seed); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			f.generation++
			f.requests = nil
			f.fault = ""
		case "POST /__fixture/fault":
			var input struct {
				Mode string `json:"mode"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&input); err != nil {
				http.Error(w, "invalid fault", http.StatusBadRequest)
				return
			}
			switch input.Mode {
			case "service-error", "close-response-lost", "":
				f.fault = input.Mode
			default:
				http.Error(w, "invalid fault", http.StatusBadRequest)
				return
			}
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(f.observation())
		return
	}
	if r.Method == "POST" && r.URL.Path == "/json" {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		var rpc rpcRequest
		if err = json.Unmarshal(body, &rpc); err != nil {
			http.Error(w, "invalid RPC", http.StatusBadRequest)
			return
		}
		f.requests = append(f.requests, rpc)
		if len(f.requests) > 256 {
			f.requests = f.requests[len(f.requests)-256:]
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		if f.fault == "service-error" {
			f.fault = ""
			http.Error(w, "injected service error", http.StatusServiceUnavailable)
			return
		}
		if f.fault == "close-response-lost" && strings.EqualFold(rpc.Call, "close") {
			f.fault = ""
			recorder := httptest.NewRecorder()
			f.simulator.ServeHTTP(recorder, r)
			if recorder.Code != http.StatusOK {
				for key, values := range recorder.Header() {
					w.Header()[key] = values
				}
				w.WriteHeader(recorder.Code)
				_, _ = w.Write(recorder.Body.Bytes())
				return
			}
			// The mutation is committed but its success response is unavailable.
			http.Error(w, "injected lost mutation response", http.StatusGatewayTimeout)
			return
		}
	}
	f.simulator.ServeHTTP(w, r)
}
