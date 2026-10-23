// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workflowtest

import (
	"bytes"
	"io"
	"net/http"
	"sync"
)

// RecordedRequest is one immutable HTTP request received by the simulator.
type RecordedRequest struct {
	Method string
	Path   string
	Body   []byte
}

type requestRecorder struct {
	next http.Handler

	mu       sync.Mutex
	requests []RecordedRequest
}

func newRequestRecorder(next http.Handler) *requestRecorder {
	return &requestRecorder{next: next}
}

func (recorder *requestRecorder) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	body, err := io.ReadAll(io.LimitReader(request.Body, 1<<20))
	if err != nil {
		http.Error(writer, err.Error(), http.StatusBadRequest)
		return
	}
	request.Body.Close()
	request.Body = io.NopCloser(bytes.NewReader(body))

	recorder.mu.Lock()
	recorder.requests = append(recorder.requests, RecordedRequest{
		Method: request.Method,
		Path:   request.URL.Path,
		Body:   append([]byte(nil), body...),
	})
	recorder.mu.Unlock()

	recorder.next.ServeHTTP(writer, request)
}

func (recorder *requestRecorder) Requests() []RecordedRequest {
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	requests := make([]RecordedRequest, len(recorder.requests))
	for index, request := range recorder.requests {
		requests[index] = request
		requests[index].Body = append([]byte(nil), request.Body...)
	}
	return requests
}
