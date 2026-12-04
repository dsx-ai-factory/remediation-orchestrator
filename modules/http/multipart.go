// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package http

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/textproto"
	"strings"
	"sync"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// encodeMultipart owns framing for both buffered Upload and sized streaming
// requests. Only Upload buffers Files, ignoring their size metadata so unknown
// sizes and replayable redirects retain that entry point's behavior.
func encodeMultipart(ctx context.Context, parts []multipartPart, bufferFiles bool) (io.Reader, string, error) {
	var framing bytes.Buffer
	writer := multipart.NewWriter(&framing)
	var readers []io.Reader
	body := &multipartBody{}
	addLength := func(n int64) error {
		if n < 0 || body.length > math.MaxInt64-n {
			return fmt.Errorf("http: multipart Content-Length overflow")
		}
		body.length += n
		return nil
	}

	for _, part := range parts {
		if (part.Text == nil) == (part.File == nil) {
			return nil, "", fmt.Errorf("http: multipart requires exactly one text or file per part")
		}
		disposition := fmt.Sprintf(`form-data; name="%s"`, strings.NewReplacer("\\", "\\\\", `"`, `\"`).Replace(part.Name))
		contentType := part.ContentType
		if part.File != nil {
			disposition = multipart.FileContentDisposition(part.Name, part.File.Name)
			if contentType == "" {
				contentType = "application/octet-stream"
			}
		}
		header := textproto.MIMEHeader{}
		header.Set("Content-Disposition", disposition)
		header.Set("Content-Type", contentType)
		if _, err := writer.CreatePart(header); err != nil {
			return nil, "", fmt.Errorf("http: create multipart framing")
		}

		if bufferFiles {
			if part.File != nil {
				reader, err := part.File.Open(ctx)
				if err != nil {
					return nil, "", fmt.Errorf("http: open file %q: %w", part.File.Name, err)
				}
				_, copyErr := io.Copy(&framing, reader)
				reader.Close()
				if copyErr != nil {
					return nil, "", fmt.Errorf("http: copy file %q: %w", part.File.Name, copyErr)
				}
			} else {
				framing.WriteString(*part.Text)
			}
			continue
		}

		// Interleave the same framing with lazy, size-checked File readers.
		segment := strings.Clone(framing.String())
		framing.Reset()
		readers = append(readers, strings.NewReader(segment))
		if err := addLength(int64(len(segment))); err != nil {
			return nil, "", err
		}
		if part.File != nil {
			file := &multipartFileReader{ctx: ctx, file: part.File, remaining: part.File.Size}
			body.files = append(body.files, file)
			readers = append(readers, file)
			if err := addLength(part.File.Size); err != nil {
				return nil, "", err
			}
		} else {
			readers = append(readers, strings.NewReader(*part.Text))
			if err := addLength(int64(len(*part.Text))); err != nil {
				return nil, "", err
			}
		}
	}

	if err := writer.Close(); err != nil {
		return nil, "", fmt.Errorf("http: close multipart framing")
	}
	if bufferFiles {
		return &framing, writer.FormDataContentType(), nil
	}
	trailer := framing.String()
	if err := addLength(int64(len(trailer))); err != nil {
		return nil, "", err
	}
	readers = append(readers, strings.NewReader(trailer))
	body.reader = io.MultiReader(readers...)

	// HTTP/1 waits for its write loop on cancellation, so a blocked source
	// must close before do's deferred Close can run.
	body.stopCancel = context.AfterFunc(ctx, body.closeFiles)
	return body, writer.FormDataContentType(), nil
}

type multipartBody struct {
	length     int64
	reader     io.Reader
	files      []*multipartFileReader
	stopCancel func() bool
}

func (b *multipartBody) Read(p []byte) (int, error) { return b.reader.Read(p) }

func (b *multipartBody) Close() error {
	if b.stopCancel != nil {
		b.stopCancel()
	}
	b.closeFiles()
	return nil
}

func (b *multipartBody) closeFiles() {
	for _, f := range b.files {
		f.Close()
	}
}

// multipartFileReader checks source length before letting the next framing
// bytes through. Close can interrupt Read, including cancellation by HTTP.
type multipartFileReader struct {
	ctx       context.Context
	file      *scriptrt.File
	remaining int64
	mu        sync.Mutex
	reader    io.ReadCloser
	closed    bool
}

func (f *multipartFileReader) Read(p []byte) (int, error) {
	if err := f.ctx.Err(); err != nil {
		return 0, err
	}

	f.mu.Lock()
	closed, reader := f.closed, f.reader
	f.mu.Unlock()
	if closed {
		return 0, io.ErrClosedPipe
	}

	// Cancellation may close the File while its lazy Open is in progress.
	if reader == nil {
		var err error
		reader, err = f.file.Open(f.ctx)
		if err != nil {
			return 0, fmt.Errorf("http: open multipart File failed")
		}
		f.mu.Lock()
		if f.closed {
			f.mu.Unlock()
			reader.Close()
			return 0, io.ErrClosedPipe
		}
		f.reader = reader
		f.mu.Unlock()
	}

	// Require EOF at the declared size before allowing the next boundary.
	if f.remaining == 0 {
		var probe [1]byte
		n, err := reader.Read(probe[:])
		if n != 0 {
			f.Close()
			return 0, fmt.Errorf("http: multipart File exceeds declared size")
		}
		if err != nil {
			f.Close()
		}
		return 0, err
	}

	if int64(len(p)) > f.remaining {
		p = p[:f.remaining]
	}
	n, err := reader.Read(p)
	f.remaining -= int64(n)
	if err == io.EOF && f.remaining != 0 {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		f.Close()
	}
	return n, err
}

func (f *multipartFileReader) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed && f.reader != nil {
		f.reader.Close()
	}
	f.closed = true
	return nil
}
