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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	maxRelayResponseBytes = 4 << 20
)

// TokenSource supplies an access token for the Agent's local NICo request.
// It is deliberately owned by the Agent, so callers never send credentials
// for the local service across the relay boundary.
type TokenSource interface {
	Token(context.Context) (string, error)
}

// RESTRequest describes one transport-independent request to local NICo.
type RESTRequest struct {
	RequestID string              `json:"request_id"`
	Method    string              `json:"method"`
	Path      string              `json:"path"`
	Query     map[string][]string `json:"query,omitempty"`
	Headers   map[string]string   `json:"headers,omitempty"`
	BodyJSON  json.RawMessage     `json:"body_json,omitempty"`
}

func (r RESTRequest) validate() error {
	if r.RequestID == "" {
		return errors.New("request_id is required")
	}
	if r.Method == "" {
		return errors.New("method is required")
	}
	if _, err := parseRelativePath(r.Path); err != nil {
		return err
	}
	for name, value := range r.Headers {
		if strings.ToLower(name) != "x-request-id" || value != r.RequestID {
			return errors.New("only x-request-id matching request_id may be supplied")
		}
	}
	return nil
}

// RESTResponse contains the local NICo response returned across a relay transport.
type RESTResponse struct {
	RequestID  string          `json:"request_id"`
	StatusCode int             `json:"status_code"`
	BodyJSON   json.RawMessage `json:"body_json"`
}

// RESTConfig identifies the fixed local NICo service and the credentials the
// Agent uses to call it.
type RESTConfig struct {
	NICoBaseURL string
	Tokens      TokenSource
	HTTPClient  *http.Client
	Metrics     *Metrics
}

// RESTExecutor sends transport-independent relay requests to local NICo.
type RESTExecutor struct {
	nicoBaseURL *url.URL
	tokens      TokenSource
	httpClient  *http.Client
	metrics     *Metrics
}

// InvalidRESTRequestError identifies a request that must be rejected before
// contacting NICo, regardless of the transport carrying it.
type InvalidRESTRequestError struct {
	err error
}

func (e *InvalidRESTRequestError) Error() string { return e.err.Error() }
func (e *InvalidRESTRequestError) Unwrap() error { return e.err }

// NewRESTExecutor validates the fixed NICo target before accepting requests.
func NewRESTExecutor(cfg RESTConfig) (*RESTExecutor, error) {
	if cfg.Tokens == nil {
		return nil, errors.New("nico token source is required")
	}
	if cfg.Metrics == nil {
		return nil, errors.New("metrics are required")
	}
	baseURL, err := url.Parse(cfg.NICoBaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse nico base URL: %w", err)
	}
	if baseURL.Scheme != "http" && baseURL.Scheme != "https" {
		return nil, errors.New("nico base URL must use http or https")
	}
	if baseURL.Host == "" {
		return nil, errors.New("nico base URL host is required")
	}
	if baseURL.RawQuery != "" || baseURL.Fragment != "" {
		return nil, errors.New("nico base URL must not include a query or fragment")
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}

	return &RESTExecutor{
		nicoBaseURL: baseURL,
		tokens:      cfg.Tokens,
		httpClient:  httpClient,
		metrics:     cfg.Metrics,
	}, nil
}

// Execute validates a relay request and sends it to the Agent's fixed NICo target.
func (e *RESTExecutor) Execute(ctx context.Context, relay RESTRequest) (RESTResponse, error) {
	if err := relay.validate(); err != nil {
		return RESTResponse{}, &InvalidRESTRequestError{err: err}
	}
	upstreamURL, err := e.upstreamURL(relay.Path, relay.Query)
	if err != nil {
		return RESTResponse{}, &InvalidRESTRequestError{err: err}
	}
	token, err := e.tokens.Token(ctx)
	if err != nil {
		return RESTResponse{}, fmt.Errorf("authenticate local nico request: %w", err)
	}

	upstreamRequest, err := http.NewRequestWithContext(ctx, relay.Method, upstreamURL.String(), bytes.NewReader(relay.BodyJSON))
	if err != nil {
		return RESTResponse{}, &InvalidRESTRequestError{err: fmt.Errorf("build local nico request: %w", err)}
	}
	upstreamRequest.Header.Set("Accept", "application/json")
	upstreamRequest.Header.Set("Authorization", "Bearer "+token)
	upstreamRequest.Header.Set("X-Request-ID", relay.RequestID)
	if len(relay.BodyJSON) > 0 {
		upstreamRequest.Header.Set("Content-Type", "application/json")
	}

	upstreamResponse, err := e.httpClient.Do(upstreamRequest)
	if err != nil {
		e.metrics.observeUpstreamRequest(ctx, protocolREST, restOperation(relay.Method), "error")
		return RESTResponse{}, fmt.Errorf("call local nico service: %w", err)
	}
	defer upstreamResponse.Body.Close()
	e.metrics.observeUpstreamRequest(ctx, protocolREST, restOperation(relay.Method), strconv.Itoa(upstreamResponse.StatusCode))
	response := RESTResponse{
		RequestID:  relay.RequestID,
		StatusCode: upstreamResponse.StatusCode,
	}
	body, err := io.ReadAll(io.LimitReader(upstreamResponse.Body, maxRelayResponseBytes+1))
	if err != nil {
		return response, fmt.Errorf("read local nico response: %w", err)
	}
	if len(body) > maxRelayResponseBytes {
		return response, errors.New("local nico response body is too large")
	}

	responseBody, err := jsonBody(body)
	if err != nil {
		return response, fmt.Errorf("encode local nico response: %w", err)
	}
	response.BodyJSON = responseBody
	return response, nil
}

func (e *RESTExecutor) upstreamURL(path string, query map[string][]string) (*url.URL, error) {
	relayPath, err := parseRelativePath(path)
	if err != nil {
		return nil, err
	}
	upstreamURL := *e.nicoBaseURL
	upstreamURL.Path = strings.TrimRight(upstreamURL.Path, "/") + "/" + relayPath.Path
	upstreamURL.RawPath = strings.TrimRight(e.nicoBaseURL.EscapedPath(), "/") + "/" + relayPath.EscapedPath()
	upstreamURL.RawQuery = url.Values(query).Encode()
	return &upstreamURL, nil
}

func parseRelativePath(path string) (*url.URL, error) {
	if path == "" || strings.HasPrefix(path, "/") {
		return nil, errors.New("path must be a non-empty relative path")
	}
	parsed, err := url.Parse(path)
	if err != nil {
		return nil, fmt.Errorf("parse path: %w", err)
	}
	if parsed.Scheme != "" || parsed.Host != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("path must not include a scheme, host, query, or fragment")
	}
	for _, segment := range strings.Split(parsed.Path, "/") {
		if segment == ".." {
			return nil, errors.New("path must not contain parent-directory segments")
		}
	}
	return parsed, nil
}

func jsonBody(body []byte) (json.RawMessage, error) {
	if len(body) == 0 {
		return nil, nil
	}
	if !json.Valid(body) {
		return nil, errors.New("local nico response is not valid JSON")
	}
	return json.RawMessage(body), nil
}
