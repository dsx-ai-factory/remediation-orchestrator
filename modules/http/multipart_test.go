// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"mime"
	"mime/multipart"
	stdhttp "net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	temporalworker "go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/secrets"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

// Multipart construction and wire format.

func TestMultipartStarlarkValidation(t *testing.T) {
	for _, tc := range []struct {
		name, expression string
		wantErr          bool
	}{
		{name: "literal part", expression: `http.part("json", text="{}", content_type="application/json")`},
		{name: "empty text", expression: `http.part("empty", text="")`},
		{name: "explicit absent file", expression: `http.part("empty", text="", file=None)`},
		{name: "file without opening", expression: `http.part("artifact", file=fixture.file)`},
		{name: "explicit absent text", expression: `http.part("artifact", text=None, file=fixture.file)`},
		{name: "neither", expression: `http.part("json")`, wantErr: true},
		{name: "both", expression: `http.part("json", text="", file=fixture.file)`, wantErr: true},
		{name: "non-string text", expression: `http.part("json", text=1)`, wantErr: true},
		{name: "non-File", expression: `http.part("json", file="path")`, wantErr: true},
		{name: "unknown field", expression: `http.part("json", text="", unknown=True)`, wantErr: true},
		{name: "empty name", expression: `http.part("", text="")`, wantErr: true},
		{name: "newline in name", expression: `http.part("bad\r\nname", text="")`, wantErr: true},
		{name: "invalid content type", expression: `http.part("json", text="", content_type="invalid type")`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mod := &Module{}
			if _, exists := mod.ToStarDict(nil, nil)["multipart"]; exists {
				t.Fatal("obsolete multipart wrapper remains registered")
			}
			rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(
				scriptrt.WithModule("http", mod),
				scriptrt.WithModule("fixture", scriptrt.ModuleFunc("File metadata", func(*scriptrt.Session, *slog.Logger) scriptrt.StarDict {
					// No source is registered: construction must not open the File.
					return scriptrt.StarDict{"file": scriptrt.MakeStarValue("Known-size File", scriptrt.NewFileWithSize("artifact.bin", "unregistered", "reference", 4))}
				})),
			))
			_, err := rt.LoadScript(&scriptrt.Script{Name: "part.star", Contents: "part = " + tc.expression}, scriptrt.WithMetadataValidationSession())
			if (err != nil) != tc.wantErr {
				t.Errorf("validation error = %v, want error = %t", err, tc.wantErr)
			}
		})
	}
}

func TestMultipartDispositionEscaping(t *testing.T) {
	text := "literal"
	reader, _, err := encodeMultipart(t.Context(), []multipartPart{{Name: `quoted"and\slash`, ContentType: "text/plain", Text: &text}}, false)
	if err != nil {
		t.Fatal(err)
	}
	body := reader.(*multipartBody)
	defer body.Close()
	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(data)) != body.length {
		t.Errorf("encoded length = %d, want %d", len(data), body.length)
	}
	if !strings.Contains(string(data), `Content-Disposition: form-data; name="quoted\"and\\slash"`) {
		t.Errorf("missing escaped disposition in %q", data)
	}
	file := scriptrt.NewFileWithSize("bad\r\nInjected: value", "test", "ref", 1)
	if err := validateMultipartParts([]multipartPart{{Name: "file", ContentType: "text/plain", File: file}}); err == nil {
		t.Fatal("File name with CR/LF accepted")
	}
}

func TestHTTPMultipartActivityValidatesSerializedParts(t *testing.T) {
	var opened, requests atomic.Int32
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("fixture", postFileSource{open: func(context.Context) (io.ReadCloser, error) {
		opened.Add(1)
		return io.NopCloser(strings.NewReader("data")), nil
	}})
	server := httptest.NewServer(stdhttp.HandlerFunc(func(stdhttp.ResponseWriter, *stdhttp.Request) { requests.Add(1) }))
	defer server.Close()

	env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.SetWorkerOptions(temporalworker.Options{BackgroundActivityContext: scriptrt.WithFileSourceRegistry(t.Context(), registry)})
	a := &activities{client: server.Client(), timeout: time.Second}
	env.RegisterActivityWithOptions(a.Post, activity.RegisterOptions{Name: "http/post"})
	for _, tc := range []struct{ name, parts string }{
		{name: "both text and file", parts: `[{"field":"artifact","content_type":"text/plain","body":"data","file":{"name":"artifact.bin","file_source":"fixture","file_source_internal_id":"reference","size":4}}]`},
		{name: "empty parts", parts: `[]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Decode recorded field spellings independently of current Go fields.
			args := json.RawMessage(fmt.Sprintf(`{"url":%q,"multipart":%s}`, server.URL, tc.parts))
			_, err := env.ExecuteActivity("http/post", args)
			var applicationError *temporal.ApplicationError
			if !errors.As(err, &applicationError) || applicationError.Type() != "http_multipart_arguments" || !applicationError.NonRetryable() {
				t.Fatalf("activity error = %v, want non-retryable multipart argument error", err)
			}
			if opened.Load() != 0 || requests.Load() != 0 {
				t.Fatalf("invalid input performed I/O: opens=%d requests=%d", opened.Load(), requests.Load())
			}
		})
	}
	if _, err := env.ExecuteActivity("http/post", requestActivityArgs{URL: server.URL}); err != nil || requests.Load() != 1 {
		t.Fatalf("empty text control: error=%v requests=%d", err, requests.Load())
	}
}

// Only source bytes and metadata are fakes. The Starlark bindings, per-verb
// activities, serialization, tenant registry and HTTP transport are real.
func executeMultipartScript(t *testing.T, script string, source scriptrt.FileSource, size int64, cfg *ModuleConfig, configure ...func(*testsuite.TestWorkflowEnvironment)) (*Response, error) {
	t.Helper()
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	worker := workertest.NewRecordingWorker()
	mod, err := NewModule(cfg, worker)
	if err != nil {
		t.Fatal(err)
	}
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("fixture", source)
	env.SetWorkerOptions(temporalworker.Options{BackgroundActivityContext: scriptrt.WithFileSourceRegistry(t.Context(), registry)})
	for name, fn := range worker.Activities {
		env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
	env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, values converter.EncodedValues) {
		var args requestActivityArgs
		if decodeErr := values.Get(&args); decodeErr != nil {
			t.Error(decodeErr)
			return
		}
		payload, marshalErr := json.Marshal(args)
		if marshalErr != nil {
			t.Error(marshalErr)
			return
		}
		if len(payload) > 4096 {
			t.Errorf("activity payload = %d bytes, want at most 4096", len(payload))
		}
		if args.Method != "" {
			t.Errorf("serialized method = %q, want activity-owned method", args.Method)
		}
		if args.Multipart != nil && args.Multipart[1].File.Size != size {
			t.Error("File metadata changed in activity serialization")
		}
		if args.Multipart != nil && info.HeartbeatTimeout != requestHeartbeatTimeout {
			t.Errorf("multipart heartbeat timeout = %v, want %v", info.HeartbeatTimeout, requestHeartbeatTimeout)
		}
	})
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(
		scriptrt.WithModule("http", mod),
		scriptrt.WithModule("objectstore", scriptrt.ModuleFunc("fixture File metadata", func(*scriptrt.Session, *slog.Logger) scriptrt.StarDict {
			return scriptrt.StarDict{"get_file": scriptrt.MakeStarFn("Get fixture metadata", []scriptrt.Param{{Name: "path", Doc: "Fixture path"}}, []scriptrt.Return{{Name: "file", Doc: "File reference"}}, func(workflow.Context, string) (*scriptrt.File, error) {
				return scriptrt.NewFileWithSize("artifact.bin", "fixture", "reference", size), nil
			})}
		})),
	))
	env.SetTestTimeout(25 * time.Second)
	for _, setup := range configure {
		setup(env)
	}
	env.ExecuteWorkflow(func(ctx workflow.Context) (*Response, error) {
		session, err := rt.LoadScript(&scriptrt.Script{Name: "multipart_test.star", Contents: script}, scriptrt.WithWorkflowContext(ctx))
		if err != nil {
			return nil, err
		}
		fn, err := session.GetGlobal("run")
		if err != nil {
			return nil, err
		}
		handle, err := session.Execute(fn, &scriptrt.Args{}, scriptrt.WithTemporalThreadModifier(ctx))
		if err != nil {
			return nil, err
		}
		encoded, err := json.Marshal(handle.Value())
		if err != nil {
			return nil, err
		}
		var result Response
		if err := json.Unmarshal(encoded, &result); err != nil {
			return nil, err
		}
		return &result, nil
	})
	if err := env.GetWorkflowError(); err != nil {
		return nil, err
	}
	var response Response
	if err := env.GetWorkflowResult(&response); err != nil {
		return nil, err
	}
	return &response, nil
}

const multipartScriptBody = `
    artifact = objectstore.get_file("fixture")
    body = [
        http.part("metadata", text='{"name":"artifact.bin"}', content_type="application/json"),
        http.part("artifact", file=artifact),
    ]
`

func TestHTTPMultipartStarlarkVerbs(t *testing.T) {
	for _, tc := range []struct {
		name       string
		script     string
		wantMethod string
	}{
		{name: "post", wantMethod: "POST", script: "def run():\n" + multipartScriptBody + `    return http.post(%q, body = body, retry = False)`},
		{name: "post_result", wantMethod: "POST", script: "def run():\n" + multipartScriptBody + `    response, error = http.post_result(%q, body = body, retry = False)
    if error:
        fail(error)
    return response`},
		{name: "put", wantMethod: "PUT", script: "def run():\n" + multipartScriptBody + `    return http.put(%q, body = body, retry = False)`},
		{name: "patch", wantMethod: "PATCH", script: "def run():\n" + multipartScriptBody + `    return http.patch(%q, body = body, retry = False)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var opened, closed, requests atomic.Int32
			source := postFileSource{open: func(context.Context) (io.ReadCloser, error) {
				opened.Add(1)
				return &multipartTrackedReader{Reader: strings.NewReader("data"), closed: &closed}, nil
			}}
			server := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
				requests.Add(1)
				if r.Method != tc.wantMethod {
					t.Errorf("method = %q, want %q", r.Method, tc.wantMethod)
				}
				if r.ContentLength <= 4 {
					t.Errorf("Content-Length = %d, want File plus multipart framing", r.ContentLength)
				}
				if len(r.TransferEncoding) != 0 {
					t.Errorf("Transfer-Encoding = %v, want none", r.TransferEncoding)
				}
				count := &multipartCountingReader{Reader: r.Body}
				_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
				if err != nil {
					t.Error(err)
					return
				}
				if params["boundary"] == "" {
					t.Error("missing generated boundary")
					return
				}
				reader := multipart.NewReader(count, params["boundary"])
				for i, want := range []struct {
					body        string
					disposition string
					contentType string
				}{
					{body: `{"name":"artifact.bin"}`, disposition: `form-data; name="metadata"`, contentType: "application/json"},
					{body: "data", disposition: `form-data; name="artifact"; filename="artifact.bin"`, contentType: "application/octet-stream"},
				} {
					part, err := reader.NextPart()
					if err != nil {
						t.Error(err)
						return
					}
					data, err := io.ReadAll(part)
					if err != nil {
						t.Error(err)
						return
					}
					if string(data) != want.body {
						t.Errorf("part %d body = %q, want %q", i, data, want.body)
					}
					if got := part.Header.Get("Content-Disposition"); got != want.disposition {
						t.Errorf("part %d disposition = %q, want %q", i, got, want.disposition)
					}
					if got := part.Header.Get("Content-Type"); got != want.contentType {
						t.Errorf("part %d content type = %q, want %q", i, got, want.contentType)
					}
				}
				if _, err := reader.NextPart(); err != io.EOF {
					t.Errorf("last part = %v, want EOF", err)
				}
				io.Copy(io.Discard, count)
				if count.n != r.ContentLength {
					t.Errorf("received = %d, declared = %d", count.n, r.ContentLength)
				}
				w.WriteHeader(202)
				fmt.Fprint(w, "accepted")
			}))
			defer server.Close()
			response, err := executeMultipartScript(t, fmt.Sprintf(tc.script, server.URL), source, 4, nil)
			if err != nil {
				t.Fatal(err)
			}
			if response.StatusCode != 202 {
				t.Errorf("status = %d, want 202", response.StatusCode)
			}
			if response.Body != "accepted" {
				t.Errorf("body = %q, want accepted", response.Body)
			}
			if got := opened.Load(); got != 1 {
				t.Errorf("opened Files = %d, want 1", got)
			}
			if got := closed.Load(); got != 1 {
				t.Errorf("closed Files = %d, want 1", got)
			}
			if got := requests.Load(); got != 1 {
				t.Errorf("HTTP requests = %d, want 1", got)
			}
		})
	}
}

type multipartCountingReader struct {
	io.Reader
	n int64
}

func (r *multipartCountingReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.n += int64(n)
	return n, err
}

type multipartTrackedReader struct {
	io.Reader
	closed *atomic.Int32
}

func (r *multipartTrackedReader) Close() error { r.closed.Add(1); return nil }

type blockingMultipartReader struct {
	started   chan struct{}
	closed    chan struct{}
	once      sync.Once
	closeOnce sync.Once
}

func (r *blockingMultipartReader) Read([]byte) (int, error) {
	r.once.Do(func() { close(r.started) })
	<-r.closed
	return 0, io.ErrClosedPipe
}

func (r *blockingMultipartReader) Close() error {
	r.closeOnce.Do(func() { close(r.closed) })
	return nil
}

// Request validation and lifecycle.

func TestHTTPMultipartRejectsConflictsBeforeIO(t *testing.T) {
	cases := []struct {
		name      string
		verb      string
		arguments string
	}{
		{name: "content type header", verb: "post", arguments: `body = body, headers = {"cOnTeNt-TyPe": "text/plain"}`},
		{name: "content length header", verb: "post", arguments: `body = body, headers = {"Content-Length": "4"}`},
		{name: "transfer encoding header", verb: "post", arguments: `body = body, headers = {"Transfer-Encoding": "chunked"}`},
		{name: "trailer header", verb: "post", arguments: `body = body, headers = {"Trailer": "X-Checksum"}`},
		{name: "content type argument", verb: "post", arguments: `body = body, content_type = "text/plain"`},
		{name: "body secrets", verb: "post", arguments: `body = body, body_secrets = {"password": "PASSWORD"}`},
		{name: "unsupported body", verb: "post", arguments: `body = 123`},
		{name: "unsupported body", verb: "post_result", arguments: `body = 123`},
		{name: "unsupported body", verb: "put", arguments: `body = 123`},
		{name: "unsupported body", verb: "patch", arguments: `body = 123`},
		{name: "empty list", verb: "post_result", arguments: `body = []`},
		{name: "empty tuple", verb: "post_result", arguments: `body = ()`},
		{name: "mixed sequence", verb: "post_result", arguments: `body = [body[0], "literal"]`},
		{name: "dictionary sequence", verb: "post", arguments: `body = [{"name":"part", "body":"literal"}]`},
		{name: "absent sequence element", verb: "post", arguments: `body = [None]`},
		{name: "content type header", verb: "post_result", arguments: `body = body, headers = {"cOnTeNt-TyPe": "text/plain"}`},
	}
	for _, tc := range cases {
		t.Run(tc.verb+"/"+tc.name, func(t *testing.T) {
			var opened, requests, activities atomic.Int32
			source := postFileSource{open: func(context.Context) (io.ReadCloser, error) {
				opened.Add(1)
				return io.NopCloser(strings.NewReader("data")), nil
			}}
			server := httptest.NewServer(stdhttp.HandlerFunc(func(stdhttp.ResponseWriter, *stdhttp.Request) { requests.Add(1) }))
			defer server.Close()

			call := fmt.Sprintf("http.%s(%q, retry = False, %s)", tc.verb, server.URL, tc.arguments)
			script := "def run():\n" + multipartScriptBody
			if tc.verb == "post_result" {
				// Returning a soft error must not satisfy the hard script-error assertion.
				script += "    response, error = " + call + "\n    return response"
			} else {
				script += "    return " + call
			}
			_, err := executeMultipartScript(t, script, source, 4, nil, func(env *testsuite.TestWorkflowEnvironment) {
				env.SetOnActivityStartedListener(func(*activity.Info, context.Context, converter.EncodedValues) { activities.Add(1) })
			})
			if err == nil {
				t.Fatal("invalid arguments did not fail the script")
			}
			if got := activities.Load(); got != 0 {
				t.Errorf("started activities = %d, want 0", got)
			}
			if got := opened.Load(); got != 0 {
				t.Errorf("opened Files = %d, want 0", got)
			}
			if got := requests.Load(); got != 0 {
				t.Errorf("HTTP requests = %d, want 0", got)
			}
		})
	}
}

func TestHTTPMultipartSourceFailuresThroughStarlark(t *testing.T) {
	const privateDetail = "synthetic-private-source-detail"
	cases := []struct {
		name       string
		size       int64
		data       string
		openError  error
		wantError  string
		wantOpens  int32
		wantCloses int32
	}{
		{name: "short source", size: 4, data: "abc", wantError: "http: request failed", wantOpens: 1, wantCloses: 1},
		{name: "long source", size: 4, data: "abcde", wantError: "http: request failed", wantOpens: 1, wantCloses: 1},
		{name: "unknown size", size: 0, data: "data", wantError: "http: multipart File requires a positive known size"},
		{name: "length overflow", size: math.MaxInt64, data: "data", wantError: "http: multipart Content-Length overflow"},
		{name: "open failure", size: 4, openError: fmt.Errorf("%s", privateDetail), wantError: "http: request failed", wantOpens: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var opened, closed atomic.Int32
			source := postFileSource{open: func(context.Context) (io.ReadCloser, error) {
				opened.Add(1)
				if tc.openError != nil {
					return nil, tc.openError
				}
				return &multipartTrackedReader{Reader: strings.NewReader(tc.data), closed: &closed}, nil
			}}
			server := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
				io.Copy(io.Discard, r.Body)
			}))
			defer server.Close()
			script := "def run():\n" + multipartScriptBody + fmt.Sprintf("    return http.put(%q, body = body, retry = False)", server.URL)
			_, err := executeMultipartScript(t, script, source, tc.size, nil)
			if err == nil {
				t.Fatal("source failure did not fail the script")
			}
			if !strings.Contains(err.Error(), tc.wantError) {
				t.Errorf("error = %v, want %q", err, tc.wantError)
			}
			if strings.Contains(err.Error(), privateDetail) {
				t.Errorf("source details escaped sanitization: %v", err)
			}
			if got := opened.Load(); got != tc.wantOpens {
				t.Errorf("opened Files = %d, want %d", got, tc.wantOpens)
			}
			if got := closed.Load(); got != tc.wantCloses {
				t.Errorf("closed Files = %d, want %d", got, tc.wantCloses)
			}
		})
	}
}

func TestHTTPMultipartCancellationAndTimeoutCloseBlockedSource(t *testing.T) {
	for _, tc := range []struct {
		name           string
		timeout        string
		cancelWorkflow bool
	}{
		{name: "request timeout", timeout: "5s"},
		{name: "workflow cancellation", timeout: "30s", cancelWorkflow: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := &blockingMultipartReader{started: make(chan struct{}), closed: make(chan struct{})}
			source := postFileSource{open: func(context.Context) (io.ReadCloser, error) { return reader, nil }}
			server := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) { io.Copy(io.Discard, r.Body) }))
			// Release the fake blocked source even when the cancellation witness fails.
			defer server.Close()
			defer reader.Close()
			script := "def run():\n" + multipartScriptBody + fmt.Sprintf(`    response, error = http.post_result(%q, body = body, retry = False)
    if error:
        if response != None:
            fail("failed request returned a response")
        return {"body": error}
    return response`, server.URL)
			response, err := executeMultipartScript(t, script, source, 4, &ModuleConfig{Timeout: tc.timeout}, func(env *testsuite.TestWorkflowEnvironment) {
				if tc.cancelWorkflow {
					env.RegisterDelayedCallback(env.CancelWorkflow, 200*time.Millisecond)
				}
			})
			if tc.cancelWorkflow {
				if !temporal.IsCanceledError(err) {
					t.Errorf("workflow error = %v, want cancellation propagation", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if response.Body != postResultError {
					t.Errorf("timeout soft error = %q, want %q", response.Body, postResultError)
				}
			}
			select {
			case <-reader.started:
			default:
				t.Fatal("did not exercise a blocked File read")
			}
			select {
			case <-reader.closed:
			case <-time.After(20 * time.Second):
				t.Fatal("workflow returned but the source was not closed before its 30s request deadline")
			}
		})
	}
}

func TestHTTPMultipartRedirectAndRetrySemantics(t *testing.T) {
	cases := []struct {
		name            string
		status          int
		disconnectFirst bool
		retry           string
		wantStatus      int
		wantPosts       int32
		wantGets        int32
		wantSoftError   string
	}{
		{name: "303 becomes GET", status: 303, retry: "False", wantStatus: 200, wantPosts: 1, wantGets: 1},
		{name: "307 cannot replay body", status: 307, retry: "False", wantStatus: 307, wantPosts: 1},
		{name: "disconnect returns soft error", status: 200, disconnectFirst: true, retry: "False", wantPosts: 1, wantSoftError: postResultError},
		{name: "default retry reopens source", status: 200, disconnectFirst: true, retry: "None", wantStatus: 200, wantPosts: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var opened, closed, posts, gets atomic.Int32
			source := postFileSource{open: func(context.Context) (io.ReadCloser, error) {
				opened.Add(1)
				return &multipartTrackedReader{Reader: strings.NewReader("data"), closed: &closed}, nil
			}}
			server := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
				if r.Method == "GET" {
					gets.Add(1)
					if r.ContentLength != 0 {
						t.Error("redirected GET has a body")
					}
					return
				}
				attempt := posts.Add(1)
				io.Copy(io.Discard, r.Body)
				if tc.disconnectFirst && attempt == 1 {
					conn, _, err := w.(stdhttp.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					conn.Close()
					return
				}
				w.Header().Set("Location", "/after")
				w.WriteHeader(tc.status)
			}))
			defer server.Close()
			script := "def run():\n" + multipartScriptBody + fmt.Sprintf(`    response, error = http.post_result(%q, body = body, retry = %s)
    if error:
        if response != None:
            fail("failed request returned a response")
        return {"body": error}
    return response`, server.URL, tc.retry)
			response, err := executeMultipartScript(t, script, source, 4, nil)
			if err != nil {
				t.Fatal(err)
			}
			if response.StatusCode != tc.wantStatus {
				t.Errorf("status = %d, want %d", response.StatusCode, tc.wantStatus)
			}
			if tc.wantSoftError != "" && response.Body != tc.wantSoftError {
				t.Errorf("soft error = %q, want %q", response.Body, tc.wantSoftError)
			}
			if got := posts.Load(); got != tc.wantPosts {
				t.Errorf("POST requests = %d, want %d", got, tc.wantPosts)
			}
			if got := gets.Load(); got != tc.wantGets {
				t.Errorf("GET requests = %d, want %d", got, tc.wantGets)
			}
			if got := opened.Load(); got != tc.wantPosts {
				t.Errorf("opened Files = %d, want %d", got, tc.wantPosts)
			}
			if got := closed.Load(); got != tc.wantPosts {
				t.Errorf("closed Files = %d, want %d", got, tc.wantPosts)
			}
		})
	}
}

// Authentication and string-body compatibility.

func TestHTTPStarlarkStringAndMultipartPreserveSecretsAndOAuth(t *testing.T) {
	cases := []struct {
		name           string
		script         string
		multipart      bool
		wantBodySecret bool
	}{
		{
			name: "post string", wantBodySecret: true,
			script: `def run():
    return http.post("/upload", body = '{"literal":"{secret:UNEXPANDED}"}',
        headers = {"X-Secret": "{secret:HEADER}", "Content-Type": "application/custom+json"},
        auth = "fixture", retry = False, url_base_secret = "BASE", body_secrets = {"password": "BODY"})`,
		},
		{
			name: "post_result string", wantBodySecret: true,
			script: `def run():
    response, error = http.post_result("/upload", body = '{"literal":"{secret:UNEXPANDED}"}',
        headers = {"X-Secret": "{secret:HEADER}", "Content-Type": "application/custom+json"},
        auth = "fixture", retry = False, url_base_secret = "BASE", body_secrets = {"password": "BODY"})
    if error:
        fail(error)
    return response`,
		},
		{
			name: "post multipart", multipart: true,
			script: "def run():\n" + multipartScriptBody + `    return http.post("/upload", body = body,
        headers = {"X-Secret": "{secret:HEADER}"}, auth = "fixture", retry = False, url_base_secret = "BASE")`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var tokenRequests, posts, opened, closed atomic.Int32
			source := postFileSource{open: func(ctx context.Context) (io.ReadCloser, error) {
				if !activity.IsActivity(ctx) {
					t.Error("File opened outside activity")
				}
				opened.Add(1)
				return &multipartTrackedReader{Reader: strings.NewReader("data"), closed: &closed}, nil
			}}
			server := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
				if r.URL.Path == "/token" {
					tokenRequests.Add(1)
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"access_token":"fixture-token","token_type":"Bearer"}`)
					return
				}
				posts.Add(1)
				data, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					return
				}
				if got := r.Header.Get("Authorization"); got != "Bearer fixture-token" {
					t.Errorf("Authorization = %q, want fixture bearer token", got)
				}
				if got := r.Header.Get("X-Secret"); got != "fixture-header-value" {
					t.Errorf("X-Secret = %q, want activity-expanded header", got)
				}
				if tc.multipart {
					if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data; boundary=") {
						t.Error("multipart boundary not generated")
					}
				} else {
					var object map[string]string
					if err := json.Unmarshal(data, &object); err != nil {
						t.Error(err)
						return
					}
					if object["literal"] != "{secret:UNEXPANDED}" {
						t.Errorf("literal text = %q, want unexpanded placeholder", object["literal"])
					}
					if got := r.Header.Get("Content-Type"); got != "application/custom+json" {
						t.Errorf("Content-Type = %q, want application/custom+json", got)
					}
					if tc.wantBodySecret && object["password"] != "fixture-body-value" {
						t.Error("top-level JSON body_secrets lost")
					}
				}
				w.WriteHeader(401)
			}))
			defer server.Close()
			manager := secrets.NewManager(map[string]string{"BASE": server.URL, "HEADER": "fixture-header-value", "BODY": "fixture-body-value"}, slogt.New(t))
			cfg := &ModuleConfig{Auth: map[string]OAuthClientCredentials{"fixture": {TokenURL: server.URL + "/token", ClientID: "fixture-id", ClientSecret: "fixture-secret", AllowedURLPrefixes: []string{server.URL}}}}
			response, err := executeMultipartScript(t, tc.script, source, 4, cfg, func(env *testsuite.TestWorkflowEnvironment) {
				env.SetContextPropagators([]workflow.ContextPropagator{manager.NewContextPropagator()})
				env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, values converter.EncodedValues) {
					var args requestActivityArgs
					if decodeErr := values.Get(&args); decodeErr != nil {
						t.Error(decodeErr)
						return
					}
					payload, marshalErr := json.Marshal(args)
					if marshalErr != nil {
						t.Error(marshalErr)
						return
					}
					for _, secret := range []string{"fixture-header-value", "fixture-body-value", "fixture-token"} {
						if strings.Contains(string(payload), secret) {
							t.Error("expanded credentials entered activity input")
						}
					}
					if !tc.multipart {
						if args.Multipart != nil {
							t.Error("string body serialized as multipart")
						}
					}
				})
			})
			if err != nil {
				t.Fatal(err)
			}
			if response.StatusCode != 401 {
				t.Errorf("status = %d, want 401", response.StatusCode)
			}
			if got := posts.Load(); got != 1 {
				t.Errorf("upload requests = %d, want 1", got)
			}
			if got := tokenRequests.Load(); got != 1 {
				t.Errorf("token requests = %d, want 1", got)
			}
			wantOpens := int32(0)
			if tc.multipart {
				wantOpens = 1
			}
			if got := opened.Load(); got != wantOpens {
				t.Errorf("opened Files = %d, want %d", got, wantOpens)
			}
			if got := closed.Load(); got != wantOpens {
				t.Errorf("closed Files = %d, want %d", got, wantOpens)
			}
		})
	}
}

// Generated large upload and receiver backpressure.

type generatedMultipartSource struct {
	size   int64
	read   atomic.Int64
	opened atomic.Int32
	closed atomic.Int32
}

func (s *generatedMultipartSource) OpenFile(context.Context, string, string) (io.ReadCloser, error) {
	s.opened.Add(1)
	return &generatedMultipartReader{source: s, remaining: s.size}, nil
}

type generatedMultipartReader struct {
	source    *generatedMultipartSource
	remaining int64
	once      sync.Once
}

func (r *generatedMultipartReader) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	clear(p)
	r.remaining -= int64(len(p))
	r.source.read.Add(int64(len(p)))
	return len(p), nil
}

func (r *generatedMultipartReader) Close() error {
	r.once.Do(func() { r.source.closed.Add(1) })
	return nil
}

func TestHTTPMultipartGeneratedOverGiB(t *testing.T) {
	const fileSize = int64(1<<30) + 17
	source := &generatedMultipartSource{size: fileSize}
	var bodySize atomic.Int64
	server := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		// A paused receiver must exert backpressure instead of causing source
		// bytes to accumulate in an image-sized buffer.
		time.Sleep(150 * time.Millisecond)
		if source.read.Load() > 32<<20 {
			t.Errorf("source read ahead %d bytes", source.read.Load())
		}
		n, err := io.Copy(io.Discard, r.Body)
		bodySize.Store(n)
		if err != nil {
			t.Error(err)
		}
		if n != r.ContentLength {
			t.Errorf("received = %d, declared = %d", n, r.ContentLength)
		}
		if n <= fileSize {
			t.Errorf("received = %d, want File plus multipart framing", n)
		}
		if len(r.TransferEncoding) != 0 {
			t.Errorf("Transfer-Encoding = %v, want none", r.TransferEncoding)
		}
		w.WriteHeader(202)
	}))
	defer server.Close()
	script := "def run():\n" + multipartScriptBody + fmt.Sprintf("    return http.post(%q, body = body, retry = False)", server.URL)
	response, err := executeMultipartScript(t, script, source, fileSize, nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 202 {
		t.Errorf("status = %d, want 202", response.StatusCode)
	}
	if got := source.read.Load(); got != fileSize {
		t.Errorf("source bytes = %d, want %d", got, fileSize)
	}
	if got := source.opened.Load(); got != 1 {
		t.Errorf("opened Files = %d, want 1", got)
	}
	if got := source.closed.Load(); got != 1 {
		t.Errorf("closed Files = %d, want 1", got)
	}
	t.Logf("generated File=%d multipart=%d", fileSize, bodySize.Load())
}
