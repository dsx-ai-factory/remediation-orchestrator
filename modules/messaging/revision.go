// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package messaging

import (
	"encoding/json"
	"iter"
	"reflect"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/wfutil"
)

const (
	HeaderElement     = "ELEMENT"
	HeaderDescription = "DESCRIPTION"
	HeaderTimestamp   = "TIMESTAMP"
	HeaderRemove      = "REMOVE"
)

type headerEntry struct {
	value  any
	params map[string]string
}

// Revision describes a change to a message, modelled after a multi-part MIME request:
// headers are flat metadata and content are typed content representations.
type Revision struct {
	headers map[string]headerEntry
	content map[string]any
}

func NewRevision(opts ...Option) *Revision {
	rev := &Revision{
		headers: make(map[string]headerEntry),
		content: make(map[string]any),
	}
	for _, opt := range opts {
		opt(rev)
	}
	return rev
}

// ParseElement parses a content-disposition-style element string into its type and parameters.
// e.g. `field; name="summary"` → ("field", {"name": "summary"}), `status` → ("status", {}).
func ParseElement(s string) (element string, params map[string]string) {
	params = make(map[string]string)
	typ, rest, ok := strings.Cut(s, ";")
	if !ok {
		return strings.TrimSpace(s), params
	}
	element = strings.TrimSpace(typ)
	for part := range strings.SplitSeq(rest, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		params[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"`)
	}
	return element, params
}

// FormatElement formats an element type and parameters as a content-disposition-style string.
// e.g. ("field", {"name": "summary"}) → `field; name="summary"`, ("status", nil) → "status".
func FormatElement(element string, params map[string]string) string {
	if len(params) == 0 {
		return element
	}
	// wfutil.DeterministicKeys keeps this safe to call from workflow code.
	var sb strings.Builder
	sb.WriteString(element)
	for k := range wfutil.DeterministicKeys(params) {
		sb.WriteString(`; `)
		sb.WriteString(k)
		sb.WriteString(`="`)
		sb.WriteString(params[k])
		sb.WriteByte('"')
	}
	return sb.String()
}

func (rev *Revision) Element() string {
	s, _ := rev.headers[HeaderElement].value.(string)
	return s
}

// ElementString returns the ELEMENT header formatted as a content-disposition-style string,
// including any parameters (e.g. `field; name="summary"`).
func (rev *Revision) ElementString() string {
	e := rev.headers[HeaderElement]
	s, _ := e.value.(string)
	return FormatElement(s, e.params)
}

func (rev *Revision) Content(contentType string) (any, bool) {
	if rev.content == nil {
		return nil, false
	}
	if prefix, ok := strings.CutSuffix(contentType, "/*"); ok {
		if v, ok := rev.content[contentType]; ok {
			return v, true
		}
		for k, v := range wfutil.Iterate(rev.content) {
			if strings.HasPrefix(k, prefix+"/") {
				return v, true
			}
		}
		return nil, false
	}
	v, ok := rev.content[contentType]
	return v, ok
}

func (rev *Revision) ContentTypes() iter.Seq[string] {
	return wfutil.DeterministicKeys(rev.content)
}

func (rev *Revision) Header(key string, out any) bool {
	e, ok := rev.headers[key]
	if !ok {
		return false
	}
	v := e.value
	rv := reflect.ValueOf(v)
	// Untyped nil (e.g. a Starlark None passed straight through into a
	// generic headers dict) gives a zero Value whose Type() panics. Treat
	// it as "header absent." Typed-nil pointers like (*T)(nil) reflect
	// fine and pass through to the assignment below.
	if !rv.IsValid() {
		return false
	}
	rout := reflect.ValueOf(out)
	if !rv.Type().AssignableTo(rout.Type()) {
		rout = reflect.Indirect(rout)
		if !rv.Type().AssignableTo(rout.Type()) {
			// A header value that was round-tripped through a Starlark
			// dict (e.g. a partial script copying rev.headers into a
			// new headers={} kwarg) loses its concrete map type: Go's
			// starlark bridge always materializes dict conversions as
			// map[string]interface{}, even though each element retains
			// its original concrete type. Rebuild a target-typed map by
			// re-asserting each element, rather than rejecting the whole
			// header.
			if decoded, ok := decodeMapHeader(rv, rout.Type()); ok {
				rout.Set(decoded)
				return true
			}
			return false
		}
	}

	rout.Set(reflect.ValueOf(v))
	return true
}

// decodeMapHeader rebuilds a map value whose static type was flattened to
// map[string]interface{} by a Starlark dict round-trip into the concrete
// map type wanted by out, provided every key/value is still assignable to
// the target's key/value types once unwrapped from its interface{}.
func decodeMapHeader(rv reflect.Value, targetType reflect.Type) (reflect.Value, bool) {
	if rv.Kind() != reflect.Map || targetType.Kind() != reflect.Map {
		return reflect.Value{}, false
	}
	keyType, elemType := targetType.Key(), targetType.Elem()
	out := reflect.MakeMapWithSize(targetType, rv.Len())
	for _, k := range rv.MapKeys() {
		key := k
		if key.Kind() == reflect.Interface {
			key = key.Elem()
		}
		if !key.IsValid() || !key.Type().AssignableTo(keyType) {
			return reflect.Value{}, false
		}

		val := rv.MapIndex(k)
		if val.Kind() == reflect.Interface {
			val = val.Elem()
		}
		if !val.IsValid() {
			// Untyped nil element (e.g. an unresolved media id that
			// crossed Starlark as None) — zero value for the target's
			// element type.
			val = reflect.Zero(elemType)
		} else if !val.Type().AssignableTo(elemType) {
			return reflect.Value{}, false
		}

		out.SetMapIndex(key, val)
	}
	return out, true
}

func (rev *Revision) Key() (string, bool) {
	name, ok := rev.headers[HeaderElement].params["name"]
	return name, ok
}

// Clone deep-copies via the JSON round-trip Temporal uses for workflow
// state, so values inside headers/content don't alias between original
// and copy.
func (rev *Revision) Clone() (*Revision, error) {
	data, err := rev.MarshalJSON()
	if err != nil {
		return nil, err
	}
	clone := &Revision{}
	if err := clone.UnmarshalJSON(data); err != nil {
		return nil, err
	}
	return clone, nil
}

// With clones rev and applies opts to the copy.
func (rev *Revision) With(opts ...Option) (*Revision, error) {
	clone, err := rev.Clone()
	if err != nil {
		return nil, err
	}
	for _, opt := range opts {
		opt(clone)
	}
	return clone, nil
}

func (rev *Revision) IsRemoval() bool {
	if len(rev.content) == 0 {
		return true
	}
	var remove bool
	rev.Header(HeaderRemove, &remove)
	return remove
}

func (rev *Revision) MarshalJSON() ([]byte, error) {
	// Since we're storing headers and content as "any" we need to also store the type
	// so we can properly rehydrate it. We use DurableValue to do that.
	// Headers with params (e.g. ELEMENT) are encoded as their full content-disposition string.
	return json.Marshal(struct {
		Headers map[string]*scriptrt.DurableValue `json:"headers,omitempty"`
		Content map[string]*scriptrt.DurableValue `json:"content,omitempty"`
	}{
		Headers: func() map[string]*scriptrt.DurableValue {
			m := make(map[string]*scriptrt.DurableValue)
			for k, e := range wfutil.Iterate(rev.headers) {
				v := e.value
				if len(e.params) > 0 {
					s, _ := e.value.(string)
					v = FormatElement(s, e.params)
				}
				m[k] = &scriptrt.DurableValue{Value: v}
			}
			return m
		}(),
		Content: func() map[string]*scriptrt.DurableValue {
			m := make(map[string]*scriptrt.DurableValue)
			for k, v := range wfutil.Iterate(rev.content) {
				m[k] = &scriptrt.DurableValue{Value: v}
			}
			return m
		}(),
	})
}

func (rev *Revision) UnmarshalJSON(data []byte) error {
	var val struct {
		Headers map[string]*scriptrt.DurableValue `json:"headers,omitempty"`
		Content map[string]*scriptrt.DurableValue `json:"content,omitempty"`
	}
	if err := json.Unmarshal(data, &val); err != nil {
		return err
	}
	if rev.headers == nil {
		rev.headers = make(map[string]headerEntry)
	}
	for k, h := range wfutil.Iterate(val.Headers) {
		if k == HeaderElement {
			if s, ok := h.Value.(string); ok {
				element, params := ParseElement(s)
				rev.headers[k] = headerEntry{value: element, params: params}
				continue
			}
		}
		rev.headers[k] = headerEntry{value: h.Value}
	}
	if rev.content == nil {
		rev.content = make(map[string]any)
	}
	for k, v := range wfutil.Iterate(val.Content) {
		rev.content[k] = v.Value
	}
	return nil
}

func (rev *Revision) Attrs() scriptrt.StarDict {
	headers := make(map[string]any, len(rev.headers))
	for k, e := range rev.headers {
		if k == HeaderElement {
			s, _ := e.value.(string)
			headers[k] = FormatElement(s, e.params)
		} else {
			headers[k] = e.value
		}
	}
	return scriptrt.StarDict{
		"element": scriptrt.MakeStarValue("the type of messaging element that is being revised.", rev.Element()),
		"headers": scriptrt.MakeStarValue("flat metadata for the revision.", headers),
		"content": scriptrt.MakeStarValue("typed content representations keyed by MIME content-type.", rev.content),
	}
}
