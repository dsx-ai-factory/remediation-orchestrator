// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package akamai

import (
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"sync"
	"time"
)

func (c *apiClient) upload(ctx context.Context, r request, spec requestSpec) (*result, error) {
	src, err := r.File.Open(ctx)
	if err != nil {
		return nil, failure("NotSubmitted", "could not open attachment")
	}
	var once sync.Once
	closeSource := func() { once.Do(func() { _ = src.Close() }) }
	defer closeSource()
	reader, writer := io.Pipe()
	form := multipart.NewWriter(writer)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.config.BaseURL+spec.path, reader)
	if err != nil {
		reader.Close()
		writer.Close()
		return nil, failure("NotSubmitted", "could not construct upload request")
	}
	req.Header.Set("Authorization", "Bearer "+c.config.Token)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	done := make(chan error, 1)
	go func() {
		part, writeErr := form.CreateFormFile("file", r.File.Name)
		if writeErr == nil {
			_, writeErr = io.Copy(part, src)
		}
		if writeErr == nil {
			writeErr = form.Close()
		}
		_ = writer.CloseWithError(writeErr)
		done <- writeErr
	}()
	stop := context.AfterFunc(ctx, func() { closeSource(); _ = reader.CloseWithError(ctx.Err()) })
	defer stop()
	resp, sendErr := c.http.Do(req)
	_ = reader.Close()
	closeSource()
	produceErr := <-done
	if sendErr != nil {
		return nil, failure("SubmissionUnknown", "upload response lost; reconcile before retrying")
	}
	defer resp.Body.Close()
	if !successfulResponse(resp.StatusCode, true) {
		return nil, responseError(resp.StatusCode, true, retryDelay(resp.Header.Get("Retry-After"), time.Now()))
	}
	if produceErr != nil {
		return nil, failure("AcceptedUnresolved", "provider accepted upload before local streaming completed")
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONBytes+1))
	if err != nil || len(b) > maxJSONBytes {
		return nil, failure("AcceptedUnresolved", "provider accepted upload but acknowledgement could not be read")
	}
	v, err := decodeResponse(r, b)
	if err != nil {
		return nil, failure("AcceptedUnresolved", "provider accepted upload but acknowledgement was invalid")
	}
	return v, nil
}
