// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scripttest

import (
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"sync"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlarkstruct"
)

// s3Bucket is the one bucket a fake serves; the test config names it.
const s3Bucket = "test"

// s3Backend reports each object's declared size instead of its real one, so
// a test can exercise size limits without large content.
type s3Backend struct {
	*s3mem.Backend
	mu    sync.RWMutex
	sizes map[string]int64
}

func (b *s3Backend) HeadObject(bucket, key string) (*gofakes3.Object, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	object, err := b.Backend.HeadObject(bucket, key)
	if size, ok := b.sizes[key]; ok && err == nil {
		object.Size = size
	}
	return object, err
}

func (e *execution) s3(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if e.loading != 0 {
		return nil, errors.New("create S3 fakes inside test functions, not during module loading")
	}
	var objects *starlark.Dict
	if err := starlark.UnpackArgs("test.s3", args, kwargs, "objects?", &objects); err != nil {
		return nil, err
	}
	backend := &s3Backend{Backend: s3mem.New(), sizes: map[string]int64{}}
	if err := backend.CreateBucket(s3Bucket); err != nil {
		return nil, err
	}
	if objects != nil {
		for _, item := range objects.Items() {
			key, body, err := s3Object(item[0], item[1], backend.sizes)
			if err != nil {
				return nil, fmt.Errorf("test.s3: %w", err)
			}
			if _, err := backend.PutObject(s3Bucket, key, nil, strings.NewReader(body), int64(len(body)), nil); err != nil {
				return nil, err
			}
		}
	}
	server := httptest.NewServer(gofakes3.New(backend).Server())
	e.closers = append(e.closers, server.Close)
	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		"url":     starlark.String(server.URL),
		"objects": starlark.NewBuiltin("s3.objects", backend.objects),
		"put":     starlark.NewBuiltin("s3.put", backend.put),
	}), nil
}

// s3Object reads an object's body, either a string or {"body"?: ..., "size"?: ...}.
func s3Object(keyValue, value starlark.Value, sizes map[string]int64) (string, string, error) {
	key, ok := starlark.AsString(keyValue)
	if !ok || key == "" {
		return "", "", fmt.Errorf("object keys must be non-empty strings, got %s", keyValue)
	}
	if body, isString := starlark.AsString(value); isString {
		return key, body, nil
	}
	fields, ok := value.(*starlark.Dict)
	if !ok {
		return "", "", fmt.Errorf("object %s must be a string or a dict, got %s", key, value.Type())
	}
	var body string
	for name, field := range fields.Entries() {
		var err error
		switch name {
		case starlark.String("body"):
			if body, ok = starlark.AsString(field); !ok {
				err = fmt.Errorf("body has type %s", field.Type())
			}
		case starlark.String("size"):
			var size int64
			if err = starlark.AsInt(field, &size); err == nil {
				sizes[key] = size
			}
		default:
			err = fmt.Errorf("unknown object field %s", name)
		}
		if err != nil {
			return "", "", fmt.Errorf("object %s: %w", key, err)
		}
	}
	return key, body, nil
}

// objects returns every object in the bucket, including those scripts put,
// as a dict from key to body.
func (b *s3Backend) objects(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := starlark.UnpackArgs("s3.objects", args, kwargs); err != nil {
		return nil, err
	}
	list, err := b.ListBucket(s3Bucket, nil, gofakes3.ListBucketPage{})
	if err != nil {
		return nil, err
	}
	objects := starlark.NewDict(len(list.Contents))
	for _, content := range list.Contents {
		object, err := b.GetObject(s3Bucket, content.Key, nil)
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(object.Contents)
		if err = errors.Join(err, object.Contents.Close()); err != nil {
			return nil, err
		}
		if err := objects.SetKey(starlark.String(content.Key), starlark.String(body)); err != nil {
			return nil, err
		}
	}
	return objects, nil
}

// put writes an object while a test is running, so callbacks can publish data
// before the workflow command that consumes it returns.
func (b *s3Backend) put(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var key, body string
	if err := starlark.UnpackArgs("s3.put", args, kwargs, "key", &key, "body", &body); err != nil {
		return nil, err
	}
	if key == "" {
		return nil, errors.New("s3.put: key must be a non-empty string")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, err := b.PutObject(s3Bucket, key, map[string]string{}, strings.NewReader(body), int64(len(body)), nil); err != nil {
		return nil, err
	}
	delete(b.sizes, key)
	return starlark.None, nil
}
