// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package http

import (
	"fmt"
	"mime"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/wfutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// multipartPart is a literal text value or File reference in a multipart body.
type multipartPart struct {
	Name        string         `json:"field"`
	ContentType string         `json:"content_type,omitempty"`
	Text        *string        `json:"body,omitempty"`
	File        *scriptrt.File `json:"file,omitempty"`
}

func (p *multipartPart) Attrs() scriptrt.StarDict { return scriptrt.StarDict{} }

func newPart(_ *starlark.Thread, name string, text starlark.Value, file *scriptrt.File, contentType string) (*multipartPart, error) {
	part := &multipartPart{Name: name, ContentType: contentType, File: file}
	if text != starlark.None {
		value, ok := text.(starlark.String)
		if !ok {
			return nil, fmt.Errorf("http: part text must be a string")
		}
		literal := string(value)
		part.Text = &literal
	}
	if part.ContentType == "" {
		part.ContentType = "application/octet-stream"
		if part.Text != nil {
			part.ContentType = "text/plain"
		}
	}
	if err := validateMultipartParts([]multipartPart{*part}); err != nil {
		return nil, err
	}
	return part, nil
}

// requestBody is the normalized text-or-parts request body.
// A non-nil Multipart identifies multipart even when its sequence is invalid/empty.
type requestBody struct {
	Text      string
	Multipart []multipartPart
}

// parseRequestBody accepts the native value of a Starlark body argument.
func parseRequestBody(value any) (requestBody, error) {
	var body requestBody
	switch value := value.(type) {
	case string:
		body.Text = value
	case []any:
		if len(value) == 0 {
			return body, fmt.Errorf("http: multipart requires parts")
		}
		for _, element := range value {
			part, ok := element.(*multipartPart)
			if !ok || part == nil {
				return body, fmt.Errorf("http: multipart body requires http.part values")
			}
			body.Multipart = append(body.Multipart, *part)
		}
	default:
		return body, fmt.Errorf("http: body must be a string or sequence of http.part values")
	}
	return body, nil
}

func validateMultipartRequest(args requestActivityArgs) error {
	if args.Multipart == nil {
		return nil
	}
	if err := validateMultipartParts(args.Multipart); err != nil {
		return err
	}
	if args.Body != "" || args.BodyFile != nil || len(args.BodySecrets) > 0 {
		return fmt.Errorf("http: multipart cannot be combined with another body or body_secrets")
	}
	// A descriptor owns framing instead of the ordinary JSON-body default.
	if args.ContentType != "" && args.ContentType != "application/json" {
		return fmt.Errorf("http: multipart sets its own Content-Type")
	}
	for name := range wfutil.Iterate(args.Headers) {
		switch strings.ToLower(name) {
		case "content-type", "content-length", "transfer-encoding", "trailer":
			return fmt.Errorf("http: multipart sets its own framing headers")
		}
	}
	return nil
}

func validateMultipartParts(parts []multipartPart) error {
	if len(parts) == 0 {
		return fmt.Errorf("http: multipart requires parts")
	}
	for _, p := range parts {
		if p.Name == "" || strings.ContainsAny(p.Name, "\r\n") {
			return fmt.Errorf("http: multipart requires a valid part name")
		}
		if _, _, err := mime.ParseMediaType(p.ContentType); err != nil || strings.ContainsAny(p.ContentType, "\r\n") {
			return fmt.Errorf("http: multipart requires a valid content_type")
		}
		if (p.Text == nil) == (p.File == nil) {
			return fmt.Errorf("http: multipart requires exactly one text or file per part")
		}
		if p.File != nil {
			// Zero represents both empty and unknown-size File sources.
			if p.File.Size <= 0 {
				return fmt.Errorf("http: multipart File requires a positive known size")
			}
			if strings.ContainsAny(p.File.Name, "\r\n") {
				return fmt.Errorf("http: multipart requires a valid File name")
			}
		}
	}
	return nil
}
