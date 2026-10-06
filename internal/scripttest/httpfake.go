// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scripttest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	starlarkjson "github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/lib/json"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlarkstruct"
)

// httpFake serves a test's route table to the real modules that call an
// HTTP API, and records the requests they make.
type httpFake struct {
	server *httptest.Server

	mu       sync.Mutex
	routes   []*httpRoute
	requests []httpRequest
}

// httpRoute serves its responses in order and repeats the last. A route with
// a matcher only takes requests whose header, form field or query parameter
// name has value, or whose JSON body contains every field of body.
type httpRoute struct {
	key, method, path, name, value string
	body                           map[string]any
	responses                      []httpResponse
	next                           int
}

type httpResponse struct {
	status  int
	headers map[string]string
	body    []byte
	delay   time.Duration
}

type httpRequest struct {
	route, method, path string
	headers             http.Header
	body                []byte
}

func (e *execution) httpFake(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if e.loading != 0 {
		return nil, errors.New("create HTTP fakes inside test functions, not during module loading")
	}
	var routes *starlark.Dict
	var tls bool
	if err := starlark.UnpackArgs("test.http_fake", args, kwargs, "routes", &routes, "tls?", &tls); err != nil {
		return nil, err
	}
	fake := &httpFake{}
	for _, item := range routes.Items() {
		route, err := parseRoute(thread, item[0], item[1])
		if err != nil {
			return nil, fmt.Errorf("test.http_fake: %w", err)
		}
		fake.routes = append(fake.routes, route)
	}
	fake.server = httptest.NewUnstartedServer(fake)
	if tls {
		fake.server.StartTLS()
	} else {
		fake.server.Start()
	}
	e.closers = append(e.closers, fake.server.Close)
	return fake, nil
}

// parseRoute reads "METHOD /path", optionally followed by name=value or a
// JSON object, and its list of responses.
func parseRoute(thread *starlark.Thread, keyValue, responsesValue starlark.Value) (*httpRoute, error) {
	key, ok := starlark.AsString(keyValue)
	// A matcher value may contain spaces, such as a bearer token.
	fields := strings.SplitN(key, " ", 3)
	if !ok || len(fields) < 2 || fields[0] == "" || fields[0] != strings.ToUpper(fields[0]) || !strings.HasPrefix(fields[1], "/") || strings.Contains(fields[1], "?") {
		return nil, fmt.Errorf(`route %s must be "METHOD /path", "METHOD /path name=value" or "METHOD /path {json}"`, keyValue)
	}
	route := &httpRoute{key: key, method: fields[0], path: fields[1]}
	if len(fields) == 3 {
		if strings.HasPrefix(fields[2], "{") {
			if err := json.Unmarshal([]byte(fields[2]), &route.body); err != nil {
				return nil, fmt.Errorf("route %q matcher must be a JSON object: %w", key, err)
			}
		} else if route.name, route.value, ok = strings.Cut(fields[2], "="); !ok || route.name == "" || route.value == "" {
			return nil, fmt.Errorf("route %q matcher must be name=value or a JSON object", key)
		}
	}
	responses, ok := responsesValue.(*starlark.List)
	if !ok || responses.Len() == 0 {
		return nil, fmt.Errorf("route %q needs a list of responses", key)
	}
	for value := range responses.Elements() {
		response, err := parseResponse(thread, value)
		if err != nil {
			return nil, fmt.Errorf("route %q: %w", key, err)
		}
		route.responses = append(route.responses, response)
	}
	return route, nil
}

func parseResponse(thread *starlark.Thread, value starlark.Value) (httpResponse, error) {
	fields, ok := value.(*starlark.Dict)
	if !ok {
		return httpResponse{}, fmt.Errorf("responses must be dicts, got %s", value.Type())
	}
	response := httpResponse{status: http.StatusOK, headers: map[string]string{}}
	for key, field := range fields.Entries() {
		var err error
		switch key {
		case starlark.String("status"):
			if response.status, err = starlark.AsInt32(field); err == nil && (response.status < 100 || response.status > 999) {
				err = fmt.Errorf("status %d is not an HTTP status code", response.status)
			}
		case starlark.String("json"):
			var encoded starlark.Value
			if encoded, err = starlark.Call(thread, starlarkjson.Module.Members["encode"], starlark.Tuple{field}, nil); err == nil {
				response.body = []byte(encoded.(starlark.String))
			}
		case starlark.String("body"):
			body, ok := starlark.AsString(field)
			if !ok {
				err = fmt.Errorf("body has type %s", field.Type())
			}
			response.body = []byte(body)
		case starlark.String("delay"):
			text, ok := starlark.AsString(field)
			if !ok {
				err = fmt.Errorf("delay has type %s", field.Type())
				break
			}
			if response.delay, err = time.ParseDuration(text); err == nil && response.delay < 0 {
				err = fmt.Errorf("delay %s is negative", text)
			}
		case starlark.String("headers"):
			headers, ok := field.(*starlark.Dict)
			if !ok {
				err = fmt.Errorf("headers has type %s", field.Type())
				break
			}
			for _, header := range headers.Items() {
				name, nameOK := starlark.AsString(header[0])
				text, textOK := starlark.AsString(header[1])
				if !nameOK || !textOK {
					err = errors.New("headers must map names to strings")
					break
				}
				response.headers[http.CanonicalHeaderKey(name)] = text
			}
		default:
			err = fmt.Errorf("unknown response field %s", key)
		}
		if err != nil {
			return httpResponse{}, err
		}
	}
	if _, hasJSON, _ := fields.Get(starlark.String("json")); hasJSON {
		if _, hasBody, _ := fields.Get(starlark.String("body")); hasBody {
			return httpResponse{}, errors.New("a response has json or body, not both")
		}
		if _, ok := response.headers["Content-Type"]; !ok {
			response.headers["Content-Type"] = "application/json"
		}
	}
	return response, nil
}

func (f *httpFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	// A body that is not a form has no form fields to match.
	_ = r.ParseForm()
	// A body that is not JSON has no fields to match.
	var decoded any
	_ = json.Unmarshal(body, &decoded)
	f.mu.Lock()
	route := f.match(r, decoded)
	request := httpRequest{method: r.Method, path: r.URL.Path, headers: r.Header.Clone(), body: body}
	var response httpResponse
	if route != nil {
		request.route = route.key
		response = route.responses[route.next]
		if route.next < len(route.responses)-1 {
			route.next++
		}
	}
	f.requests = append(f.requests, request)
	f.mu.Unlock()
	if route == nil {
		http.Error(w, fmt.Sprintf("no route for %s %s", r.Method, r.URL.Path), http.StatusNotFound)
		return
	}
	if response.delay > 0 {
		select {
		case <-time.After(response.delay):
		case <-r.Context().Done():
			return
		}
	}
	for name, value := range response.headers {
		w.Header().Set(name, value)
	}
	w.WriteHeader(response.status)
	_, _ = w.Write(response.body)
}

// match prefers a route whose matcher the request satisfies over one without
// a matcher.
func (f *httpFake) match(r *http.Request, body any) *httpRoute {
	var plain *httpRoute
	for _, route := range f.routes {
		if route.method != r.Method || route.path != r.URL.Path {
			continue
		}
		switch {
		case route.body != nil:
			if containsJSON(body, route.body) {
				return route
			}
		case route.name != "":
			if r.Header.Get(route.name) == route.value || r.Form.Get(route.name) == route.value {
				return route
			}
		case plain == nil:
			plain = route
		}
	}
	return plain
}

// containsJSON reports whether have holds every field of want: objects match
// as subsets, everything else must be equal.
func containsJSON(have, want any) bool {
	wantObject, ok := want.(map[string]any)
	if !ok {
		return reflect.DeepEqual(have, want)
	}
	haveObject, ok := have.(map[string]any)
	if !ok {
		return false
	}
	for key, value := range wantObject {
		if field, ok := haveObject[key]; !ok || !containsJSON(field, value) {
			return false
		}
	}
	return true
}

func (f *httpFake) String() string        { return "<http fake " + f.server.URL + ">" }
func (f *httpFake) Type() string          { return "http_fake" }
func (f *httpFake) Freeze()               {}
func (f *httpFake) Truth() starlark.Bool  { return starlark.True }
func (f *httpFake) Hash() (uint32, error) { return 0, errors.New("unhashable type: http_fake") }
func (f *httpFake) AttrNames() []string   { return []string{"requests", "url"} }

func (f *httpFake) Attr(name string) (starlark.Value, error) {
	switch name {
	case "url":
		return starlark.String(f.server.URL), nil
	case "requests":
		return starlark.NewBuiltin("http_fake.requests", f.recorded), nil
	}
	return nil, nil
}

// recorded returns the requests the fake received, optionally those a route
// served. Each has route (None when no route matched), method, path, headers
// (first value of each), body and json (None when the body is not JSON).
func (f *httpFake) recorded(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var route string
	if err := starlark.UnpackArgs("http_fake.requests", args, kwargs, "route?", &route); err != nil {
		return nil, err
	}
	if route != "" && !slices.ContainsFunc(f.routes, func(r *httpRoute) bool { return r.key == route }) {
		return nil, fmt.Errorf("http_fake.requests: no route %q", route)
	}
	f.mu.Lock()
	requests := append([]httpRequest(nil), f.requests...)
	f.mu.Unlock()
	var values []starlark.Value
	for _, request := range requests {
		if route != "" && request.route != route {
			continue
		}
		headers := starlark.NewDict(len(request.headers))
		for _, name := range slices.Sorted(maps.Keys(request.headers)) {
			if err := headers.SetKey(starlark.String(name), starlark.String(request.headers.Get(name))); err != nil {
				return nil, err
			}
		}
		var matched, decoded starlark.Value = starlark.None, starlark.None
		if request.route != "" {
			matched = starlark.String(request.route)
		}
		if len(request.body) > 0 {
			if value, err := starlark.Call(thread, starlarkjson.Module.Members["decode"], starlark.Tuple{starlark.String(request.body)}, nil); err == nil {
				decoded = value
			}
		}
		values = append(values, starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
			"route": matched, "method": starlark.String(request.method), "path": starlark.String(request.path),
			"headers": headers, "body": starlark.String(request.body), "json": decoded,
		}))
	}
	return starlark.NewList(values), nil
}
