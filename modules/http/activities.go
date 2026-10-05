// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package http

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	stdhttp "net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

// multipartPart is one form-data part. File is opened inside the activity via its
// own FileSource, so only the file reference (not its bytes) rides in activity args.
type multipartPart struct {
	Field    string         `json:"field"`
	FileName string         `json:"file_name"`
	File     *scriptrt.File `json:"file"`
}

type requestActivityArgs struct {
	Method      string            `json:"method"`
	URL         string            `json:"url"`
	Headers     map[string]string `json:"headers"`
	Body        string            `json:"body,omitempty"`
	ContentType string            `json:"content_type,omitempty"`
	// AuthProfile names a configured OAuth2 client-credentials profile. When set,
	// a bearer token is minted inside the activity and added as Authorization.
	AuthProfile string          `json:"auth_profile,omitempty"`
	Multipart   []multipartPart `json:"multipart,omitempty"`

	// retryPolicy is workflow-only scheduling metadata, so it intentionally
	// remains unexported and absent from the serialized activity payload.
	retryPolicy *RetryPolicy
}

type activities struct {
	client       *stdhttp.Client
	timeout      time.Duration
	auth         map[string]OAuthClientCredentials
	disableHTTP2 bool

	// tokenSources caches one client-credentials TokenSource per auth profile,
	// built lazily and guarded by tokenMu, so tokens are minted once and reused.
	tokenMu      sync.Mutex
	tokenSources map[string]oauth2.TokenSource
}

// Get, Post, Put, Patch, and Upload are the per-verb activities. Each is registered
// under its own type name (http/get, http/post, ...) so the HTTP method is fixed
// at the activity definition rather than carried in workflow-recorded input. This
// keeps activity types stable across renames and legible in workflow history.
func (a *activities) Get(ctx context.Context, args requestActivityArgs) (*Response, error) {
	args.Method = stdhttp.MethodGet
	return a.do(ctx, args)
}

func (a *activities) Post(ctx context.Context, args requestActivityArgs) (*Response, error) {
	args.Method = stdhttp.MethodPost
	return a.do(ctx, args)
}

func (a *activities) Put(ctx context.Context, args requestActivityArgs) (*Response, error) {
	args.Method = stdhttp.MethodPut
	return a.do(ctx, args)
}

func (a *activities) Patch(ctx context.Context, args requestActivityArgs) (*Response, error) {
	args.Method = stdhttp.MethodPatch
	return a.do(ctx, args)
}

func (a *activities) Upload(ctx context.Context, args requestActivityArgs) (*Response, error) {
	args.Method = stdhttp.MethodPost
	return a.do(ctx, args)
}

func (a *activities) do(ctx context.Context, args requestActivityArgs) (*Response, error) {
	const maxResponseBodyBytes int64 = 32 << 20

	if args.Method == "" {
		return nil, fmt.Errorf("http: method is empty")
	}
	if args.URL == "" {
		return nil, fmt.Errorf("http: url is empty")
	}

	reqCtx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()

	body, contentType, err := a.requestBody(reqCtx, args)
	if err != nil {
		return nil, err
	}

	req, err := stdhttp.NewRequestWithContext(reqCtx, args.Method, args.URL, body)
	if err != nil {
		return nil, fmt.Errorf("http: build request: %w", err)
	}

	resolvedHeaders, err := resolveHeaders(reqCtx, args.Headers)
	if err != nil {
		return nil, err
	}
	req.Header = resolvedHeaders
	if contentType != "" && resolvedHeaders.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", contentType)
	}
	if a.disableHTTP2 {
		req.Header.Set("Connection", "close")
	}
	req, err = a.applyAuth(req, args.AuthProfile)
	if err != nil {
		return nil, err
	}

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("http: request failed: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := readResponseBody(resp.Body, maxResponseBodyBytes)
	if err != nil {
		return nil, fmt.Errorf("http: read body: %w", err)
	}

	return &Response{
		Body:       string(bodyBytes),
		StatusCode: resp.StatusCode,
		RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()),
	}, nil
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}

	isDeltaSeconds := true
	for _, r := range value {
		if r < '0' || r > '9' {
			isDeltaSeconds = false
			break
		}
	}
	if isDeltaSeconds {
		seconds, err := strconv.ParseInt(value, 10, 64)
		if err != nil || seconds <= 0 || seconds > int64(math.MaxInt64/time.Second) {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}

	retryAt, err := stdhttp.ParseTime(value)
	if err != nil {
		return 0
	}
	delay := retryAt.Sub(now)
	if delay <= 0 {
		return 0
	}
	return delay
}

// requestBody builds the request body and its content type. Multipart parts take
// precedence over a raw string body and set a multipart content type.
func (a *activities) requestBody(ctx context.Context, args requestActivityArgs) (io.Reader, string, error) {
	if len(args.Multipart) > 0 {
		return buildMultipart(ctx, args.Multipart)
	}
	if args.Body != "" {
		return strings.NewReader(args.Body), args.ContentType, nil
	}
	return nil, args.ContentType, nil
}

func buildMultipart(ctx context.Context, parts []multipartPart) (io.Reader, string, error) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	for _, part := range parts {
		if part.File == nil {
			return nil, "", fmt.Errorf("http: multipart part %q has no file", part.Field)
		}
		name := part.FileName
		if name == "" {
			name = part.File.Name
		}
		formFile, err := writer.CreateFormFile(part.Field, name)
		if err != nil {
			return nil, "", fmt.Errorf("http: create form file %q: %w", part.Field, err)
		}
		reader, err := part.File.Open(ctx)
		if err != nil {
			return nil, "", fmt.Errorf("http: open file %q: %w", name, err)
		}
		_, copyErr := io.Copy(formFile, reader)
		reader.Close()
		if copyErr != nil {
			return nil, "", fmt.Errorf("http: copy file %q: %w", name, copyErr)
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", fmt.Errorf("http: finalize multipart body: %w", err)
	}
	return &buf, writer.FormDataContentType(), nil
}

func resolveHeaders(ctx context.Context, headers map[string]string) (stdhttp.Header, error) {
	resolved := make(stdhttp.Header, len(headers))
	headerKeys := make([]string, 0, len(headers))
	for k := range headers {
		headerKeys = append(headerKeys, k)
	}
	slices.Sort(headerKeys)
	for _, k := range headerKeys {
		v := headers[k]
		expanded, err := expandSecretPlaceholders(ctx, v)
		if err != nil {
			return nil, fmt.Errorf("http: header %q: %w", k, err)
		}
		resolved.Set(k, expanded)
	}
	return resolved, nil
}

func readResponseBody(r io.Reader, maxBytes int64) ([]byte, error) {
	if maxBytes < 0 {
		return nil, fmt.Errorf("max body size must be non-negative")
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(bodyBytes)) > maxBytes {
		return nil, fmt.Errorf("response body exceeds %d byte limit", maxBytes)
	}
	return bodyBytes, nil
}
