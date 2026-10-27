// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	stdhttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

type postFileSource struct {
	open func(context.Context) (io.ReadCloser, error)
}

func (s postFileSource) OpenFile(ctx context.Context, _, _ string) (io.ReadCloser, error) {
	return s.open(ctx)
}

type postFileReader struct {
	io.Reader
	closed bool
}

func (r *postFileReader) Close() error {
	r.closed = true
	return nil
}

func TestPostFileReturnsHTTPStatusWithoutRetrying(t *testing.T) {
	const body = `{"record":"activity-owned-retry"}`
	attempts := 0
	server := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		attempts++
		got, err := io.ReadAll(r.Body)
		if err != nil || string(got) != body || r.Method != stdhttp.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("POST body=%q, error=%v, method=%s, content type=%q", got, err, r.Method, r.Header.Get("Content-Type"))
		}
		w.Header().Set("Retry-After", "2")
		w.WriteHeader(stdhttp.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	reader := &postFileReader{Reader: strings.NewReader(body)}
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("test-files", postFileSource{open: func(context.Context) (io.ReadCloser, error) { return reader, nil }})
	m := &Module{sa: &activities{client: server.Client(), timeout: time.Second}}
	ctx := scriptrt.WithFileSourceRegistry(t.Context(), registry)
	response, err := m.PostFile(ctx, server.URL, scriptrt.NewFile("record.json", "test-files", "record"), nil, "", "application/json")
	if err != nil || response == nil || response.StatusCode != stdhttp.StatusServiceUnavailable || response.RetryAfter != 2*time.Second || attempts != 1 || !reader.closed {
		t.Fatalf("response=%+v, error=%v, attempts=%d, file closed=%t, want one streamed attempt and unchanged 503", response, err, attempts, reader.closed)
	}
}

func TestPostFileRejectsMissingFile(t *testing.T) {
	if _, err := (&Module{}).PostFile(t.Context(), "https://intake.example.com", nil, nil, "", "application/json"); err == nil {
		t.Fatal("missing file was accepted")
	}
}

func TestFilePOSTActivityStreamsReferenceAndReopensOnRetry(t *testing.T) {
	const body = `{"synthetic_record":"streamed-only-inside-activity"}`
	var tokenRequests, posts int
	server := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		if r.URL.Path == "/token" {
			tokenRequests++
			if err := r.ParseForm(); err != nil {
				t.Errorf("parse token request: %v", err)
			}
			if r.Form.Get("grant_type") != "client_credentials" || r.Form.Get("scope") != "api://intake/.default" {
				t.Error("token request did not use the configured grant and scope")
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"upload-token","token_type":"Bearer"}`))
			return
		}
		posts++
		got, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read file body: %v", err)
		}
		if string(got) != body || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("POST = (%q, %q), want raw JSON body", got, r.Header.Get("Content-Type"))
		}
		if r.Header.Get("Authorization") != "Bearer upload-token" || r.Header.Get("X-Test") != "file-upload" {
			t.Error("POST did not preserve the configured auth profile and request headers")
		}
		w.WriteHeader(stdhttp.StatusCreated)
	}))
	t.Cleanup(server.Close)

	var readers []*postFileReader
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("test-files", postFileSource{open: func(context.Context) (io.ReadCloser, error) {
		reader := &postFileReader{Reader: strings.NewReader(body)}
		readers = append(readers, reader)
		return reader, nil
	}})
	a := &activities{
		client: server.Client(), timeout: time.Second,
		auth: map[string]OAuthClientCredentials{"intake": {
			TokenURL: server.URL + "/token", ClientID: "test-id", ClientSecret: "test-secret",
			Scope: "api://intake/.default", AllowedURLPrefixes: []string{server.URL},
		}},
	}
	a.client.CheckRedirect = a.checkRedirect
	sender := &Module{sa: a}
	attempts := 0
	post := func(ctx context.Context, args requestActivityArgs) (*Response, error) {
		attempts++
		payload, err := converter.GetDefaultDataConverter().ToPayload(args)
		if err != nil {
			return nil, err
		}
		if strings.Contains(string(payload.Data), "streamed-only-inside-activity") || args.Body != "" || args.BodyFile == nil {
			t.Error("activity input must contain a file reference, not file bytes")
		}
		response, err := sender.PostFile(scriptrt.WithFileSourceRegistry(ctx, registry), args.URL, args.BodyFile, args.Headers, args.AuthProfile, args.ContentType)
		if err == nil && attempts == 1 {
			return nil, errors.New("synthetic delivery uncertainty")
		}
		return response, err
	}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(post, activity.RegisterOptions{Name: "http/post"})
	m := &Module{postFn: temporalutil.NewExecuteActivityFunc("http", "post", post,
		temporalutil.Timeout{StartToClose: time.Minute, ScheduleToClose: time.Minute})}
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		response, err := m.request(ctx, m.postFn, requestActivityArgs{
			URL:         server.URL + "/records",
			BodyFile:    scriptrt.NewFile("record.json", "test-files", "record-1"),
			Headers:     map[string]string{"X-Test": "file-upload"},
			AuthProfile: "intake",
			ContentType: "application/json",
		})
		if err == nil && response.StatusCode != stdhttp.StatusCreated {
			t.Errorf("status = %d, want 201", response.StatusCode)
		}
		return err
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || posts != 2 || len(readers) != 2 || tokenRequests != 1 {
		t.Fatalf("attempts=%d posts=%d opened files=%d token requests=%d, want 2, 2, 2, 1", attempts, posts, len(readers), tokenRequests)
	}
	for _, reader := range readers {
		if !reader.closed {
			t.Error("file reader was not closed after its attempt")
		}
	}
}

type postFileTransport func(*stdhttp.Request) (*stdhttp.Response, error)

func (f postFileTransport) RoundTrip(req *stdhttp.Request) (*stdhttp.Response, error) {
	return f(req)
}

func TestPostFilePreservesTransportErrorsAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cancel bool
	}{
		{name: "transport failure"},
		{name: "cancellation propagates", cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			attempts := 0
			transport := postFileTransport(func(req *stdhttp.Request) (*stdhttp.Response, error) {
				attempts++
				if tc.cancel {
					cancel()
					return nil, req.Context().Err()
				}
				return nil, errors.New("synthetic transport failure")
			})
			reader := &postFileReader{Reader: strings.NewReader("synthetic file")}
			registry := scriptrt.NewFileSourceRegistry()
			registry.Register("test-files", postFileSource{open: func(context.Context) (io.ReadCloser, error) { return reader, nil }})
			m := &Module{sa: &activities{client: &stdhttp.Client{Transport: transport}, timeout: time.Second}}
			response, err := m.PostFile(scriptrt.WithFileSourceRegistry(ctx, registry), "https://intake.example.com/records",
				scriptrt.NewFile("record.json", "test-files", "record-1"), nil, "", "application/json")
			if err == nil || response != nil || errors.Is(err, context.Canceled) != tc.cancel {
				t.Errorf("response=%+v error=%v, want request failure and canceled=%t", response, err, tc.cancel)
			}
			if attempts != 1 || !reader.closed {
				t.Errorf("attempts=%d file closed=%t, want one attempt and closed source", attempts, reader.closed)
			}
		})
	}
}

func TestPostFileClosesSourceOnRequestSetupFailure(t *testing.T) {
	reader := &postFileReader{Reader: strings.NewReader("synthetic-body")}
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("test-files", postFileSource{open: func(context.Context) (io.ReadCloser, error) { return reader, nil }})
	m := &Module{sa: &activities{timeout: time.Second}}
	_, err := m.PostFile(scriptrt.WithFileSourceRegistry(t.Context(), registry), "https://intake.example.com/records",
		scriptrt.NewFile("record.json", "test-files", "record-1"), nil, "missing", "")
	if err == nil || !reader.closed {
		t.Fatalf("error=%v closed=%t, want setup error and closed source", err, reader.closed)
	}
}

func TestPostFilePropagatesSourceOpenFailure(t *testing.T) {
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("test-files", postFileSource{open: func(context.Context) (io.ReadCloser, error) {
		return nil, errors.New("synthetic source unavailable")
	}})
	m := &Module{sa: &activities{timeout: time.Second}}
	_, err := m.PostFile(scriptrt.WithFileSourceRegistry(t.Context(), registry), "https://intake.example.com/records",
		scriptrt.NewFile("record.json", "test-files", "record-1"), nil, "", "")
	if err == nil || !strings.Contains(err.Error(), "synthetic source unavailable") {
		t.Fatalf("error=%v, want source open failure", err)
	}
}

func TestHasAuthProfile(t *testing.T) {
	configured := &Module{sa: &activities{auth: map[string]OAuthClientCredentials{"intake": {ClientID: "synthetic-client"}}}}
	for _, tc := range []struct {
		name    string
		module  *Module
		profile string
		want    bool
	}{
		{name: "configured", module: configured, profile: "intake", want: true},
		{name: "unknown", module: configured, profile: "missing"},
		{name: "empty", module: configured},
		{name: "nil module"},
		{name: "no activities", module: &Module{}},
		{name: "no profiles", module: &Module{sa: &activities{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.module.HasAuthProfile(tc.profile); got != tc.want {
				t.Errorf("HasAuthProfile(%q) = %t, want %t", tc.profile, got, tc.want)
			}
		})
	}
}

func TestPostFileUsesExistingRedirectPolicy(t *testing.T) {
	for _, status := range []int{stdhttp.StatusFound, stdhttp.StatusSeeOther} {
		t.Run(stdhttp.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
				if r.URL.Path == "/redirect-target" {
					if r.Method != stdhttp.MethodGet {
						t.Errorf("redirected method = %q, want GET", r.Method)
					}
					_, _ = w.Write([]byte("synthetic redirect response"))
					return
				}
				stdhttp.Redirect(w, r, "/redirect-target", status)
			}))
			t.Cleanup(server.Close)
			registry := scriptrt.NewFileSourceRegistry()
			registry.Register("test-files", postFileSource{open: func(context.Context) (io.ReadCloser, error) {
				return io.NopCloser(strings.NewReader("synthetic file")), nil
			}})
			a := &activities{client: server.Client(), timeout: time.Second}
			a.client.CheckRedirect = a.checkRedirect
			m := &Module{sa: a}
			response, err := m.PostFile(scriptrt.WithFileSourceRegistry(t.Context(), registry), server.URL+"/records",
				scriptrt.NewFile("record.json", "test-files", "record-1"), nil, "", "")
			if err != nil || response.StatusCode != stdhttp.StatusOK || response.Body != "synthetic redirect response" {
				t.Fatalf("file POST response=%+v error=%v, want standard redirect response", response, err)
			}
		})
	}
}

func TestPostFileAuthErrorExcludesEndpointContent(t *testing.T) {
	const dummySecret = "synthetic-reflected-upload-secret"
	for _, contentType := range []string{"application/json", "text/plain"} {
		t.Run(contentType, func(t *testing.T) {
			server := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
				if err := r.ParseForm(); err != nil {
					t.Errorf("parse token request: %v", err)
				}
				w.Header().Set("Content-Type", contentType)
				w.WriteHeader(stdhttp.StatusUnauthorized)
				if contentType == "application/json" {
					_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_client", "error_description": r.Form.Get("client_secret")})
				} else {
					_, _ = w.Write([]byte(r.Form.Get("client_secret")))
				}
			}))
			t.Cleanup(server.Close)
			reader := &postFileReader{Reader: strings.NewReader("synthetic document")}
			registry := scriptrt.NewFileSourceRegistry()
			registry.Register("test-files", postFileSource{open: func(context.Context) (io.ReadCloser, error) { return reader, nil }})
			a := &activities{client: server.Client(), timeout: time.Second, auth: map[string]OAuthClientCredentials{
				"intake": {TokenURL: server.URL, ClientID: "synthetic-client", ClientSecret: dummySecret},
			}}
			m := &Module{sa: a}
			_, err := m.PostFile(scriptrt.WithFileSourceRegistry(t.Context(), registry), server.URL+"/records",
				scriptrt.NewFile("record.json", "test-files", "record-1"), nil, "intake", "")
			if err == nil || !strings.Contains(err.Error(), "request failed") {
				t.Fatalf("error = %v, want safe request failure", err)
			}
			if strings.Contains(err.Error(), dummySecret) || strings.Contains(err.Error(), "error_description") {
				t.Fatal("file POST error included endpoint-controlled content")
			}
			if !reader.closed {
				t.Error("file source was not closed after authentication failed")
			}
		})
	}
}
