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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net"
	stdhttp "net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/secrets"
)

// multipartPart is one form-data part. File is opened inside the activity via its
// own FileSource, so only the file reference (not its bytes) rides in activity args.
type multipartPart struct {
	Field    string         `json:"field"`
	FileName string         `json:"file_name"`
	File     *scriptrt.File `json:"file"`
}

type requestActivityArgs struct {
	Method        string            `json:"method"`
	URL           string            `json:"url"`
	URLBaseSecret string            `json:"url_base_secret,omitempty"`
	Query         map[string]any    `json:"query,omitempty"`
	QuerySecrets  map[string]string `json:"query_secrets,omitempty"`
	Headers       map[string]string `json:"headers"`
	Body          string            `json:"body,omitempty"`
	BodySecrets   map[string]string `json:"body_secrets,omitempty"`
	BodyFile      *scriptrt.File    `json:"body_file,omitempty"`
	ContentType   string            `json:"content_type,omitempty"`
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

	if len(args.BodySecrets) > 0 {
		resolvedBody, err := resolveBodySecrets(reqCtx, args.Body, args.BodySecrets)
		if err != nil {
			return nil, err
		}
		args.Body = resolvedBody
	}
	body, contentType, err := a.requestBody(reqCtx, args)
	if err != nil {
		return nil, err
	}
	if args.BodyFile != nil {
		if closer, ok := body.(io.Closer); ok {
			defer closer.Close()
		}
	}

	requestURL, err := resolveRequestURL(reqCtx, args)
	if err != nil {
		return nil, err
	}
	req, err := stdhttp.NewRequestWithContext(reqCtx, args.Method, requestURL, body)
	if err != nil {
		return nil, fmt.Errorf("http: invalid request URL")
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
		if args.BodyFile != nil {
			return nil, safeRequestError(err)
		}
		return nil, err
	}

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, safeRequestError(err)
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

type requestError struct {
	permanent bool
	blocked   bool
}

func (e *requestError) Error() string {
	if e.blocked {
		return "http: auth profile URL not permitted"
	}
	return "http: request failed"
}

func safeRequestError(err error) error {
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	var dnsErr *net.DNSError
	return &requestError{
		permanent: errors.As(err, &dnsErr) && dnsErr.IsNotFound,
		blocked:   errors.Is(err, errAuthURLNotPermitted),
	}
}

func queryValueString(value any) (string, error) {
	switch value := value.(type) {
	case string, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return fmt.Sprint(value), nil
	default:
		return "", fmt.Errorf("http: query values must be strings, numbers, or booleans")
	}
}

func resolveRequestURL(ctx context.Context, args requestActivityArgs) (string, error) {
	rawURL := args.URL
	if args.URLBaseSecret != "" {
		if !strings.HasPrefix(rawURL, "/") || strings.HasPrefix(rawURL, "//") {
			return "", fmt.Errorf("http: secret-backed URL requires an absolute path")
		}
		base, err := secrets.Get(ctx, args.URLBaseSecret)
		if err != nil {
			return "", fmt.Errorf("http: URL base secret %q: %w", args.URLBaseSecret, err)
		}
		parsedBase, err := url.Parse(base)
		if err != nil || (parsedBase.Scheme != "http" && parsedBase.Scheme != "https") || parsedBase.Host == "" || parsedBase.User != nil || parsedBase.RawQuery != "" || parsedBase.Fragment != "" {
			return "", fmt.Errorf("http: invalid secret-backed URL base")
		}
		rawURL = strings.TrimRight(base, "/") + rawURL
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("http: invalid request URL")
	}
	query := parsed.Query()
	for key, value := range args.Query {
		if _, exists := args.QuerySecrets[key]; exists {
			return "", fmt.Errorf("http: query key %q has both a value and a secret", key)
		}
		text, err := queryValueString(value)
		if err != nil {
			return "", err
		}
		query.Set(key, text)
	}
	for key, name := range args.QuerySecrets {
		if query.Has(key) {
			return "", fmt.Errorf("http: query key %q already exists in URL", key)
		}
		value, err := secrets.Get(ctx, name)
		if err != nil {
			return "", fmt.Errorf("http: query secret %q: %w", name, err)
		}
		query.Set(key, value)
	}
	if len(args.Query) > 0 || len(args.QuerySecrets) > 0 {
		parsed.RawQuery = query.Encode()
	}
	return parsed.String(), nil
}

func resolveBodySecrets(ctx context.Context, body string, fields map[string]string) (string, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &object); err != nil || object == nil {
		return "", fmt.Errorf("http: body_secrets requires a JSON object body")
	}
	for field, name := range fields {
		if _, exists := object[field]; exists {
			return "", fmt.Errorf("http: body secret field %q already exists", field)
		}
		value, err := secrets.Get(ctx, name)
		if err != nil {
			return "", fmt.Errorf("http: body secret %q: %w", name, err)
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return "", fmt.Errorf("http: encode body secret field %q: %w", field, err)
		}
		object[field] = encoded
	}
	encoded, err := json.Marshal(object)
	if err != nil {
		return "", fmt.Errorf("http: encode request body: %w", err)
	}
	return string(encoded), nil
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

func (a *activities) requestBody(ctx context.Context, args requestActivityArgs) (io.Reader, string, error) {
	if len(args.Multipart) > 0 {
		return buildMultipart(ctx, args.Multipart)
	}
	if args.BodyFile != nil {
		reader, err := args.BodyFile.Open(ctx)
		if err != nil {
			return nil, "", fmt.Errorf("http: open body file %q: %w", args.BodyFile.Name, err)
		}
		return reader, args.ContentType, nil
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
