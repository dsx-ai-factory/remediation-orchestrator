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
	"go.temporal.io/sdk/temporal"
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

func TestPostFileStreamsReferenceAndReopensOnRetry(t *testing.T) {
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
		response, err := a.Post(scriptrt.WithFileSourceRegistry(ctx, registry), args)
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
		response, err := m.PostFile(ctx, server.URL+"/records", scriptrt.NewFile("record.json", "test-files", "record-1"),
			map[string]string{"X-Test": "file-upload"}, "intake", "application/json", true)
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

func TestPostFilePreservesErrorsAndHTTPResponses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{name: "HTTP failure is a response", status: stdhttp.StatusBadRequest},
		{name: "retry disabled", err: errors.New("synthetic transport failure")},
		{name: "cancellation propagates", err: temporal.NewCanceledError()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attempts := 0
			post := func(context.Context, requestActivityArgs) (*Response, error) {
				attempts++
				if tc.err != nil {
					return nil, tc.err
				}
				return &Response{StatusCode: tc.status}, nil
			}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(post, activity.RegisterOptions{Name: "http/post"})
			m := &Module{postFn: temporalutil.NewExecuteActivityFunc("http", "post", post,
				temporalutil.Timeout{StartToClose: time.Minute, ScheduleToClose: time.Minute})}
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				response, err := m.PostFile(ctx, "https://intake.example.com/records", scriptrt.NewFile("record.json", "unused", "record-1"), nil, "", "application/json", false)
				if tc.err == nil && (response == nil || response.StatusCode != tc.status) {
					t.Errorf("response = %+v, want status %d", response, tc.status)
				}
				return err
			})
			err := env.GetWorkflowError()
			if (err != nil) != (tc.err != nil) || (temporal.IsCanceledError(tc.err) && !temporal.IsCanceledError(err)) {
				t.Errorf("workflow error = %v, want %v", err, tc.err)
			}
			if attempts != 1 {
				t.Errorf("attempts = %d, want 1", attempts)
			}
		})
	}
}

func TestPostFileRequiresFile(t *testing.T) {
	if _, err := (&Module{}).PostFile(nil, "https://intake.example.com/records", nil, nil, "", "application/json", false); err == nil {
		t.Fatal("PostFile accepted a nil File")
	}
}

func TestPostFileClosesSourceOnRequestSetupFailure(t *testing.T) {
	reader := &postFileReader{Reader: strings.NewReader("synthetic-body")}
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("test-files", postFileSource{open: func(context.Context) (io.ReadCloser, error) { return reader, nil }})
	a := &activities{timeout: time.Second}
	_, err := a.Post(scriptrt.WithFileSourceRegistry(t.Context(), registry), requestActivityArgs{
		URL: "https://intake.example.com/records", BodyFile: scriptrt.NewFile("record.json", "test-files", "record-1"), AuthProfile: "missing",
	})
	if err == nil || !reader.closed {
		t.Fatalf("error=%v closed=%t, want setup error and closed source", err, reader.closed)
	}
}

func TestPostFileActivityPropagatesSourceOpenFailure(t *testing.T) {
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("test-files", postFileSource{open: func(context.Context) (io.ReadCloser, error) {
		return nil, errors.New("synthetic source unavailable")
	}})
	a := &activities{timeout: time.Second}
	_, err := a.Post(scriptrt.WithFileSourceRegistry(t.Context(), registry), requestActivityArgs{
		URL: "https://intake.example.com/records", BodyFile: scriptrt.NewFile("record.json", "test-files", "record-1"),
	})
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

func TestPostFileActivityUsesExistingRedirectPolicy(t *testing.T) {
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
			response, err := a.Post(scriptrt.WithFileSourceRegistry(t.Context(), registry), requestActivityArgs{
				URL: server.URL + "/records", BodyFile: scriptrt.NewFile("record.json", "test-files", "record-1"),
			})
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
			_, err := a.Post(scriptrt.WithFileSourceRegistry(t.Context(), registry), requestActivityArgs{
				URL: server.URL + "/records", AuthProfile: "intake", BodyFile: scriptrt.NewFile("record.json", "test-files", "record-1"),
			})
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
