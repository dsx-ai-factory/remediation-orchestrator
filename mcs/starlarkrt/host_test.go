// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package starlarkrt

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlarkstruct"
)

func callHost(ctx context.Context, name string, args ...starlark.Value) (starlark.Value, error) {
	host := HostModule(ctx)["host"].(*starlarkstruct.Module)
	callable, err := host.Attr(name)
	if err != nil {
		return nil, err
	}
	return starlark.Call(&starlark.Thread{Name: "host test"}, callable, args, nil)
}

func TestContextUsesCallbackDeadlineOrCallerFallback(t *testing.T) {
	fallback := context.Background()
	if got := callbackContext(nil, fallback); got != fallback {
		t.Fatal("missing thread did not preserve caller fallback")
	}
	thread := &starlark.Thread{Name: "context test"}
	if got := callbackContext(thread, fallback); got != fallback {
		t.Fatal("missing callback context did not preserve caller fallback")
	}
	callback, cancel := context.WithCancel(fallback)
	defer cancel()
	thread.SetLocal(hostContextKey, callback)
	if got := callbackContext(thread, fallback); got != callback {
		t.Fatal("callback context was ignored")
	}
	cancel()
	if err := callbackContext(thread, fallback).Err(); err != context.Canceled {
		t.Fatalf("callback cancellation = %v", err)
	}
}

func TestHostDecodeBase64AndClock(t *testing.T) {
	for _, test := range []struct {
		args []starlark.Value
		want starlark.Value
		fail bool
	}{
		{[]starlark.Value{starlark.String("aGVsbG8=")}, starlark.String("hello"), false},
		{[]starlark.Value{starlark.String("invalid")}, nil, true},
		{[]starlark.Value{starlark.String("invalid"), starlark.None}, starlark.None, false},
		{[]starlark.Value{starlark.String("/w=="), starlark.None}, starlark.None, false},
		{[]starlark.Value{starlark.String("/w==")}, nil, true},
		{[]starlark.Value{starlark.String("aG\r\nVsbG8=")}, starlark.String("hello"), false},
	} {
		value, err := callHost(context.Background(), "decode_base64", test.args...)
		if (err != nil) != test.fail || value != test.want {
			t.Fatalf("decode = %v, %v; want %v, fail %v", value, err, test.want, test.fail)
		}
	}
	value, err := callHost(context.Background(), "now")
	if err != nil {
		t.Fatal(err)
	}
	text, _ := starlark.AsString(value)
	timestamp, err := time.Parse(time.RFC3339, text)
	if err != nil || timestamp.UTC().Format(time.RFC3339) != text {
		t.Fatalf("clock = %q, %v; want UTC RFC3339 with second precision", text, err)
	}
}

func TestHostPostFormPreservesFieldsContentTypeAndHTTPFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.ContentLength <= int64(len("{\"ok\":true}")) || len(request.TransferEncoding) != 0 {
			t.Errorf("upload framing: content length = %d, transfer encoding = %v", request.ContentLength, request.TransferEncoding)
		}
		if err := request.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		defer request.MultipartForm.RemoveAll()
		if request.FormValue("policy") != "local" || request.FormValue("key") != "result.json" {
			t.Errorf("form fields = %v", request.Form)
		}
		file, header, err := request.FormFile("file")
		if err != nil {
			t.Error(err)
			return
		}
		defer file.Close()
		if disposition := header.Header.Get("Content-Disposition"); disposition != "form-data; name=\"file\"; filename=\"result.json\"" {
			t.Errorf("file content disposition = %q", disposition)
		}
		body, err := io.ReadAll(file)
		if err != nil || string(body) != "{\"ok\":true}" || header.Filename != "result.json" || header.Header.Get("Content-Type") != "application/json" {
			t.Errorf("uploaded body/header = %s / %+v, error %v", body, header, err)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, "try again")
	}))
	defer server.Close()
	fields := starlark.NewDict(2)
	if err := fields.SetKey(starlark.String("policy"), starlark.String("local")); err != nil {
		t.Fatal(err)
	}
	if err := fields.SetKey(starlark.String("key"), starlark.String("result.json")); err != nil {
		t.Fatal(err)
	}
	value, err := callHost(context.Background(), "post_form", starlark.String(server.URL), fields, starlark.String("file"), starlark.String("result.json"), starlark.String("{\"ok\":true}"))
	if err != nil {
		t.Fatal(err)
	}
	result := value.(*starlarkstruct.Struct)
	code, _ := result.Attr("status_code")
	body, _ := result.Attr("body")
	message, _ := result.Attr("error")
	if code != starlark.MakeInt(503) || body != starlark.String("try again") || message != starlark.String("") {
		t.Fatalf("HTTP failure = %s", value)
	}
}

func TestHostPostFormRejectsRedirectAndBoundsResponse(t *testing.T) {
	t.Run("redirect", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
			if request.URL.Path != "/" {
				t.Error("upload followed redirect")
			}
			http.Redirect(w, request, "/destination", http.StatusTemporaryRedirect)
		}))
		defer server.Close()
		value, err := callHost(context.Background(), "post_form", starlark.String(server.URL), starlark.NewDict(0), starlark.String("file"), starlark.String("result"), starlark.String("body"))
		if err != nil {
			t.Fatal(err)
		}
		code, _ := value.(*starlarkstruct.Struct).Attr("status_code")
		if code != starlark.MakeInt(http.StatusTemporaryRedirect) {
			t.Fatalf("redirect status = %s", code)
		}
	})
	t.Run("large response", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, strings.Repeat("x", maxResponseBytes+1))
		}))
		defer server.Close()
		value, err := callHost(context.Background(), "post_form", starlark.String(server.URL), starlark.NewDict(0), starlark.String("file"), starlark.String("result"), starlark.String("body"))
		if err != nil {
			t.Fatal(err)
		}
		message, _ := value.(*starlarkstruct.Struct).Attr("error")
		body, _ := value.(*starlarkstruct.Struct).Attr("body")
		if message != starlark.String("response exceeds 1 MiB") || body != starlark.String("") {
			t.Fatalf("oversized response = %s", value)
		}
	})
}

func TestHostPostFormCancellation(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
	}))
	defer server.Close()
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := callHost(ctx, "post_form", starlark.String(server.URL), starlark.NewDict(0), starlark.String("file"), starlark.String("result"), starlark.String("body"))
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("HTTP request did not start")
	}
	cancel()
	select {
	case err := <-result:
		if err == nil || !strings.Contains(err.Error(), context.Canceled.Error()) {
			t.Fatalf("cancellation error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("HTTP request ignored cancellation")
	}
}

func TestHostPostFormNetworkFailureRemainsAnOperationalResult(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	address := server.URL
	server.Close()
	value, err := callHost(context.Background(), "post_form", starlark.String(address), starlark.NewDict(0), starlark.String("file"), starlark.String("result"), starlark.String("body"))
	if err != nil {
		t.Fatal(err)
	}
	result := value.(*starlarkstruct.Struct)
	code, _ := result.Attr("status_code")
	message, _ := result.Attr("error")
	if code != starlark.MakeInt(0) || message == starlark.String("") {
		t.Fatalf("network failure = %s", value)
	}
}

func TestHostPostFormRejectsHeaderInjection(t *testing.T) {
	for _, index := range []int{2, 3, 5} {
		args := []starlark.Value{starlark.String("http://127.0.0.1:1"), starlark.NewDict(0), starlark.String("file"), starlark.String("result.json"), starlark.String("{}"), starlark.String("application/json")}
		args[index] = starlark.String("injected\r\nX-Test: value")
		if _, err := callHost(context.Background(), "post_form", args...); err == nil || !strings.Contains(err.Error(), "header values") {
			t.Fatalf("header index %d: error = %v", index, err)
		}
	}
	fields := starlark.NewDict(1)
	if err := fields.SetKey(starlark.String("injected\r\nX-Test"), starlark.String("value")); err != nil {
		t.Fatal(err)
	}
	if _, err := callHost(context.Background(), "post_form", starlark.String("http://127.0.0.1:1"), fields, starlark.String("file"), starlark.String("result.json"), starlark.String("{}")); err == nil || !strings.Contains(err.Error(), "field names") {
		t.Fatalf("field name injection: error = %v", err)
	}
}
