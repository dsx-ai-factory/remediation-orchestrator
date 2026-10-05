// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	relayAPIVersion     = "v1"
	nicoRESTRelayTarget = "nico_rest"
)

// agentRESTClient relays narrowly scoped NICo REST calls through the
// data-hall Agent. It owns the mTLS connection; OAuth credentials never cross
// the Agent boundary because the Agent authenticates its local NICo request.
type agentRESTClient struct {
	endpoint string

	mu         sync.Mutex
	httpClient *http.Client
	connect    func() (*http.Client, error)
}

type relayRequest struct {
	APIVersion    string              `json:"api_version"`
	RequestID     string              `json:"request_id"`
	TargetService string              `json:"target_service"`
	Method        string              `json:"method"`
	Path          string              `json:"path"`
	Query         map[string][]string `json:"query,omitempty"`
	Headers       map[string]string   `json:"headers,omitempty"`
	BodyJSON      json.RawMessage     `json:"body_json,omitempty"`
}

type relayResponse struct {
	RequestID  string          `json:"request_id"`
	StatusCode int             `json:"status_code"`
	BodyJSON   json.RawMessage `json:"body_json"`
}

func newAgentRESTClient(cfg resolvedAgentRESTConfig, timeout time.Duration) *agentRESTClient {
	return &agentRESTClient{
		endpoint: strings.TrimRight(cfg.URL, "/") + "/v1/relay/rest",
		connect:  makeAgentHTTPConnector(cfg, timeout),
	}
}

func makeAgentHTTPConnector(cfg resolvedAgentRESTConfig, timeout time.Duration) func() (*http.Client, error) {
	return func() (*http.Client, error) {
		rootPEM, err := os.ReadFile(cfg.RootCAPath)
		if err != nil {
			return nil, fmt.Errorf("read Agent root CA at %s: %w", cfg.RootCAPath, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(rootPEM) {
			return nil, fmt.Errorf("parse Agent root CA at %s", cfg.RootCAPath)
		}

		tlsConfig := &tls.Config{
			MinVersion: tls.VersionTLS13,
			RootCAs:    pool,
			ServerName: cfg.TLSServerName,
			GetClientCertificate: func(_ *tls.CertificateRequestInfo) (*tls.Certificate, error) {
				cert, loadErr := tls.LoadX509KeyPair(cfg.ClientCertPath, cfg.ClientKeyPath)
				if loadErr != nil {
					return nil, fmt.Errorf("load Agent client cert/key: %w", loadErr)
				}
				return &cert, nil
			},
		}
		return &http.Client{
			Timeout:   timeout,
			Transport: &http.Transport{TLSClientConfig: tlsConfig},
		}, nil
	}
}

func (c *agentRESTClient) init() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.httpClient != nil {
		return nil
	}
	httpClient, err := c.connect()
	if err != nil {
		return err
	}
	c.httpClient = httpClient
	return nil
}

func (c *agentRESTClient) doJSON(ctx context.Context, method, apiPath string, query url.Values, requestBody, responseBody any, expectedStatus int) error {
	response, err := c.relay(ctx, method, apiPath, query, requestBody)
	if err != nil {
		return err
	}
	if response.StatusCode == http.StatusNotFound {
		return &notFoundError{msg: fmt.Sprintf("%s %s: status 404: %s", method, apiPath, truncate(response.BodyJSON, maxErrorResponseBodyBytes))}
	}
	if response.StatusCode == http.StatusConflict {
		return &conflictError{msg: fmt.Sprintf("%s %s: status 409: %s", method, apiPath, truncate(response.BodyJSON, maxErrorResponseBodyBytes))}
	}
	if response.StatusCode == http.StatusUnauthorized {
		return &unauthorizedError{msg: fmt.Sprintf("%s %s: status 401: %s", method, apiPath, truncate(response.BodyJSON, maxErrorResponseBodyBytes))}
	}
	if response.StatusCode == http.StatusForbidden {
		return &forbiddenError{msg: fmt.Sprintf("%s %s: status 403: %s", method, apiPath, truncate(response.BodyJSON, maxErrorResponseBodyBytes))}
	}
	if response.StatusCode != expectedStatus {
		return fmt.Errorf("%s %s: status %d: %s", method, apiPath, response.StatusCode, truncate(response.BodyJSON, maxErrorResponseBodyBytes))
	}
	if responseBody == nil {
		return nil
	}
	if len(response.BodyJSON) == 0 {
		return fmt.Errorf("%s %s: empty response body", method, apiPath)
	}
	if err := json.Unmarshal(response.BodyJSON, responseBody); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

// relay makes one request through the data-hall Agent and returns NICo's
// response unchanged so callers can apply operation-specific status handling.
func (c *agentRESTClient) relay(ctx context.Context, method, apiPath string, query url.Values, requestBody any) (*relayResponse, error) {
	if err := c.init(); err != nil {
		return nil, &notSubmittedError{err: fmt.Errorf("initialize Agent relay: %w", err)}
	}
	requestID := uuid.NewString()
	relay := relayRequest{
		APIVersion:    relayAPIVersion,
		RequestID:     requestID,
		TargetService: nicoRESTRelayTarget,
		Method:        method,
		Path:          strings.TrimLeft(apiPath, "/"),
		Headers:       map[string]string{"x-request-id": requestID},
	}
	if len(query) > 0 {
		relay.Query = make(map[string][]string, len(query))
		for key, values := range query {
			relay.Query[key] = append([]string(nil), values...)
		}
	}
	if requestBody != nil {
		body, err := json.Marshal(requestBody)
		if err != nil {
			return nil, fmt.Errorf("encode request: %w", err)
		}
		relay.BodyJSON = body
	}

	payload, err := json.Marshal(relay)
	if err != nil {
		return nil, fmt.Errorf("encode relay request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("build Agent request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call Agent relay: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read Agent response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Agent relay: status %d: %s", resp.StatusCode, truncate(body, maxErrorResponseBodyBytes))
	}

	var response relayResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("decode Agent response: %w", err)
	}
	if response.RequestID != requestID {
		return nil, fmt.Errorf("Agent relay: response request_id %q does not match request_id %q", response.RequestID, requestID)
	}
	return &response, nil
}

func (c *agentRESTClient) submitTaskRequest(ctx context.Context, operation, apiPath string, requestBody any) ([]string, error) {
	response, err := c.relay(ctx, http.MethodPatch, apiPath, nil, requestBody)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		return nil, &httpResponseError{operation: operation, statusCode: response.StatusCode, body: truncate(response.BodyJSON, maxErrorResponseBodyBytes)}
	}

	var result taskIDsResponse
	if err := json.Unmarshal(response.BodyJSON, &result); err != nil {
		return nil, &acceptedResponseError{msg: fmt.Sprintf("%s: decode HTTP 200 response: %v", operation, err)}
	}
	for i, id := range result.TaskIDs {
		if id == "" {
			return nil, &acceptedResponseError{msg: fmt.Sprintf(
				"%s: NICo returned an empty task id at position %d", operation, i)}
		}
	}
	return result.TaskIDs, nil
}
