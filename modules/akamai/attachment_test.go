// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package akamai

import (
	"context"
	"io"
	"net/http"
	"testing"
	"testing/fstest"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func TestUploadAttachment(t *testing.T) {
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("test", scriptrt.FileSourceFromFS(fstest.MapFS{"data": &fstest.MapFile{Data: []byte("diagnostics")}}))
	ctx := scriptrt.WithFileSourceRegistry(context.Background(), registry)
	file := &scriptrt.File{Name: "evidence.txt", FileSource: "test", FileSourceInternalID: "data"}
	c := testClient(func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.Path != "/v4/support/tickets/12/attachments" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		reader, err := r.MultipartReader()
		if err != nil {
			t.Fatal(err)
		}
		part, err := reader.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		if part.FormName() != "file" || part.FileName() != "evidence.txt" {
			t.Errorf("unexpected part: %s %s", part.FormName(), part.FileName())
		}
		data, err := io.ReadAll(part)
		if err != nil || string(data) != "diagnostics" {
			t.Errorf("data=%q err=%v", data, err)
		}
		if _, err := reader.NextPart(); err != io.EOF {
			t.Errorf("multipart not complete: %v", err)
		}
		return response(200, `{}`), nil
	})
	v, err := c.attempt(ctx, request{Action: "attach_support_ticket_file", TicketID: 12, File: file})
	if err != nil || v == nil || v.Receipt == nil || v.Receipt.TicketID == nil || *v.Receipt.TicketID != 12 {
		t.Fatalf("result=%+v err=%v", v, err)
	}
	_, err = c.attempt(context.Background(), request{Action: "attach_support_ticket_file", TicketID: 12, File: file})
	errorType(t, err, "NotSubmitted")
	_, err = c.attempt(ctx, request{Action: "attach_support_ticket_file", TicketID: 12, File: &scriptrt.File{Name: "../bad"}})
	errorType(t, err, "InvalidArgument")
}

func TestUploadUncertainResponse(t *testing.T) {
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("test", scriptrt.FileSourceFromFS(fstest.MapFS{"data": &fstest.MapFile{Data: []byte("diagnostics")}}))
	ctx := scriptrt.WithFileSourceRegistry(context.Background(), registry)
	file := &scriptrt.File{Name: "evidence.txt", FileSource: "test", FileSourceInternalID: "data"}
	c := testClient(func(r *http.Request) (*http.Response, error) {
		_, _ = io.Copy(io.Discard, r.Body)
		return response(200, `invalid`), nil
	})
	_, err := c.attempt(ctx, request{Action: "attach_support_ticket_file", TicketID: 12, File: file})
	errorType(t, err, "AcceptedUnresolved")
}

func TestUploadEarlyResponse(t *testing.T) {
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("test", scriptrt.FileSourceFromFS(fstest.MapFS{"data": &fstest.MapFile{Data: []byte("diagnostics")}}))
	ctx := scriptrt.WithFileSourceRegistry(context.Background(), registry)
	file := &scriptrt.File{Name: "evidence.txt", FileSource: "test", FileSourceInternalID: "data"}
	for _, tc := range []struct {
		status int
		want   string
	}{{200, "AcceptedUnresolved"}, {429, "RateLimited"}} {
		c := testClient(func(*http.Request) (*http.Response, error) { return response(tc.status, `{}`), nil })
		_, err := c.attempt(ctx, request{Action: "attach_support_ticket_file", TicketID: 12, File: file})
		errorType(t, err, tc.want)
	}
}

func TestUploadUsesActivityDeadline(t *testing.T) {
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("test", scriptrt.FileSourceFromFS(fstest.MapFS{"data": &fstest.MapFile{Data: []byte("diagnostics")}}))
	ctx, cancel := context.WithTimeout(scriptrt.WithFileSourceRegistry(context.Background(), registry), 5*time.Minute)
	defer cancel()
	wantDeadline, _ := ctx.Deadline()
	file := &scriptrt.File{Name: "evidence.txt", FileSource: "test", FileSourceInternalID: "data"}
	c := testClient(func(r *http.Request) (*http.Response, error) {
		deadline, ok := r.Context().Deadline()
		if !ok || !deadline.Equal(wantDeadline) {
			t.Errorf("upload deadline=%v, want %v", deadline, wantDeadline)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		return response(200, `{}`), nil
	})
	_, err := c.attempt(ctx, request{Action: "attach_support_ticket_file", TicketID: 12, File: file})
	if err != nil {
		t.Fatal(err)
	}
}
