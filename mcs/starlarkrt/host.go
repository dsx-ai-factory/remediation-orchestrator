// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package starlarkrt

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlarkstruct"
)

const maxResponseBytes = 1 << 20

const hostContextKey = "mcs_runtime.context"

// callbackContext stops native I/O when the active renderer callback expires.
func callbackContext(thread *starlark.Thread, fallback context.Context) context.Context {
	if thread != nil {
		if current, ok := thread.Local(hostContextKey).(context.Context); ok {
			return current
		}
	}
	return fallback
}

// HostModule gives trusted local renderers the same bounded I/O primitives in
// tests and standalone runs, without teaching the simulator application protocols.
// Renderer modules import these capabilities with load("mcs_runtime", "host").
func HostModule(ctx context.Context) starlark.StringDict {
	return starlark.StringDict{
		"host": &starlarkstruct.Module{Name: "host", Members: starlark.StringDict{
			"now": starlark.NewBuiltin("host.now", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
				if err := starlark.UnpackArgs("host.now", args, kwargs); err != nil {
					return nil, err
				}
				return starlark.String(time.Now().UTC().Format(time.RFC3339)), nil
			}),
			"decode_base64": starlark.NewBuiltin("host.decode_base64", decodeBase64),
			"post_form": starlark.NewBuiltin("host.post_form", func(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
				return postForm(callbackContext(thread, ctx), args, kwargs)
			}),
		}},
	}
}

func decodeBase64(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var text string
	var defaultValue starlark.Value
	if err := starlark.UnpackArgs("host.decode_base64", args, kwargs, "text", &text, "default?", &defaultValue); err != nil {
		return nil, err
	}
	decoded, err := base64.StdEncoding.DecodeString(text)
	if err == nil && !utf8.Valid(decoded) {
		err = fmt.Errorf("decoded value is not valid UTF-8")
	}
	if err != nil {
		if defaultValue != nil {
			return defaultValue, nil
		}
		return nil, fmt.Errorf("host.decode_base64: %w", err)
	}
	return starlark.String(decoded), nil
}

func postForm(ctx context.Context, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var address, fileField, fileName, body string
	contentType := "application/json"
	var fields *starlark.Dict
	if err := starlark.UnpackArgs("host.post_form", args, kwargs, "url", &address, "fields", &fields, "file_field", &fileField, "file_name", &fileName, "body", &body, "content_type?", &contentType); err != nil {
		return nil, err
	}
	for _, value := range []string{fileField, fileName, contentType} {
		if strings.ContainsAny(value, "\r\n\x00") {
			return nil, fmt.Errorf("host.post_form: multipart header values cannot contain line breaks or NUL")
		}
	}
	var encoded bytes.Buffer
	form := multipart.NewWriter(&encoded)
	keys := make([]string, 0, fields.Len())
	values := make(map[string]string, fields.Len())
	for key, value := range fields.Entries() {
		name, ok := starlark.AsString(key)
		if !ok {
			return nil, fmt.Errorf("host.post_form: field name must be string, got %s", key.Type())
		}
		if strings.ContainsAny(name, "\r\n\x00") {
			return nil, fmt.Errorf("host.post_form: field names cannot contain line breaks or NUL")
		}
		text, ok := starlark.AsString(value)
		if !ok {
			return nil, fmt.Errorf("host.post_form: field %q must be string, got %s", name, value.Type())
		}
		keys = append(keys, name)
		values[name] = text
	}
	sort.Strings(keys)
	for _, name := range keys {
		if err := form.WriteField(name, values[name]); err != nil {
			return nil, err
		}
	}
	header := make(textproto.MIMEHeader)
	// Match multipart.Writer.CreateFormFile exactly: some S3-compatible servers
	// require quoted field names and the conventional name-before-filename order.
	escape := strings.NewReplacer("\\", "\\\\", "\"", "\\\"")
	header.Set("Content-Disposition", fmt.Sprintf("form-data; name=\"%s\"; filename=\"%s\"", escape.Replace(fileField), escape.Replace(fileName)))
	header.Set("Content-Type", contentType)
	if _, err := form.CreatePart(header); err != nil {
		return nil, err
	}
	// Stream the existing body string to avoid retaining a second upload-sized copy.
	prefix := bytes.Clone(encoded.Bytes())
	encoded.Reset()
	if closeErr := form.Close(); closeErr != nil {
		return nil, closeErr
	}
	payload := io.MultiReader(bytes.NewReader(prefix), strings.NewReader(body), bytes.NewReader(encoded.Bytes()))
	requestCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, address, payload)
	if err != nil {
		return nil, err
	}
	request.ContentLength = int64(len(prefix)) + int64(len(body)) + int64(encoded.Len())
	request.Header.Set("Content-Type", form.FormDataContentType())
	// Upload URLs carry their own authorization; never forward it to redirects.
	client := &http.Client{CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return httpResult(0, "", err.Error()), nil
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return httpResult(response.StatusCode, "", err.Error()), nil
	}
	if len(data) > maxResponseBytes {
		return httpResult(response.StatusCode, "", "response exceeds 1 MiB"), nil
	}
	return httpResult(response.StatusCode, string(data), ""), nil
}

func httpResult(status int, body, message string) starlark.Value {
	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		"status_code": starlark.MakeInt(status), "body": starlark.String(body), "error": starlark.String(message),
	})
}
