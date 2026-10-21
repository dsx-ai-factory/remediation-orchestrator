// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptrt

import (
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"strings"
	"sync"
	"time"
)

// DurableValue is a wrapper type that can roundtrip values through JSON serialization when the type for the serialized JSON is unknown at runtime.
// It does so by serializing type information for the value so that it can be deserialized later. Types must be registered using RegisterDurableValueType().
type DurableValue struct {
	Value any `json:"value,omitempty"`
}

func (dv *DurableValue) UnmarshalJSON(data []byte) error {
	type rehydrate struct {
		Type  string          `json:"type,omitempty"`
		Value json.RawMessage `json:"value,omitempty"`
	}
	var raw rehydrate
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	if raw.Type == "" {
		dv.Value = nil
		return nil
	}

	t, err := stringToType(raw.Type)
	if err != nil {
		return err
	}

	// json.Unmarshal into an any slot type-erases (numbers to float64, objects
	// to map[string]any). Substitute *DurableValue envelopes so each slot
	// carries its own type tag.
	decodeType := substituteAnyWithDurable(t)
	v := reflect.New(decodeType)
	if err := json.Unmarshal(raw.Value, v.Interface()); err != nil {
		return err
	}

	dv.Value = unwrapDurableEnvelopes(v.Elem(), t).Interface()
	return nil
}

func (dv *DurableValue) MarshalJSON() ([]byte, error) {
	type dehydrate struct {
		Type  string `json:"type,omitempty"`
		Value any    `json:"value,omitempty"`
	}
	if dv.Value == nil {
		return []byte(`{ "type": null }`), nil
	}

	typ := reflect.TypeOf(dv.Value)
	payload := wrapDurableEnvelopes(reflect.ValueOf(dv.Value)).Interface()

	return json.Marshal(dehydrate{
		Type:  typeToString(typ),
		Value: payload,
	})
}

func wrapDurableEnvelopes(v reflect.Value) reflect.Value {
	if !v.IsValid() {
		return v
	}
	t := v.Type()
	switch t.Kind() {
	case reflect.Interface:
		if t.NumMethod() == 0 {
			if v.IsNil() {
				return reflect.ValueOf(&DurableValue{})
			}
			return reflect.ValueOf(&DurableValue{Value: v.Elem().Interface()})
		}
	case reflect.Map:
		newElemT := substituteAnyWithDurable(t.Elem())
		if newElemT == t.Elem() {
			return v
		}
		out := reflect.MakeMapWithSize(reflect.MapOf(t.Key(), newElemT), v.Len())
		for iter := v.MapRange(); iter.Next(); {
			out.SetMapIndex(iter.Key(), wrapDurableEnvelopes(iter.Value()))
		}
		return out
	case reflect.Slice:
		newElemT := substituteAnyWithDurable(t.Elem())
		if newElemT == t.Elem() {
			return v
		}
		out := reflect.MakeSlice(reflect.SliceOf(newElemT), v.Len(), v.Len())
		for i := 0; i < v.Len(); i++ {
			out.Index(i).Set(wrapDurableEnvelopes(v.Index(i)))
		}
		return out
	case reflect.Pointer:
		if v.IsNil() {
			return v
		}
		newElemT := substituteAnyWithDurable(t.Elem())
		if newElemT == t.Elem() {
			return v
		}
		wrapped := wrapDurableEnvelopes(v.Elem())
		out := reflect.New(newElemT)
		out.Elem().Set(wrapped)
		return out
	}
	return v
}

func unwrapDurableEnvelopes(v reflect.Value, orig reflect.Type) reflect.Value {
	if orig.Kind() == reflect.Interface && orig.NumMethod() == 0 {
		out := reflect.New(orig).Elem()
		if !v.IsValid() || v.IsNil() {
			return out
		}
		dv := v.Interface().(*DurableValue)
		if dv == nil || dv.Value == nil {
			return out
		}
		out.Set(reflect.ValueOf(dv.Value))
		return out
	}
	switch orig.Kind() {
	case reflect.Map:
		out := reflect.MakeMapWithSize(orig, v.Len())
		for iter := v.MapRange(); iter.Next(); {
			out.SetMapIndex(iter.Key(), unwrapDurableEnvelopes(iter.Value(), orig.Elem()))
		}
		return out
	case reflect.Slice:
		out := reflect.MakeSlice(orig, v.Len(), v.Len())
		for i := 0; i < v.Len(); i++ {
			out.Index(i).Set(unwrapDurableEnvelopes(v.Index(i), orig.Elem()))
		}
		return out
	case reflect.Pointer:
		if !v.IsValid() || v.IsNil() {
			return reflect.Zero(orig)
		}
		out := reflect.New(orig.Elem())
		out.Elem().Set(unwrapDurableEnvelopes(v.Elem(), orig.Elem()))
		return out
	}
	return v
}

func substituteAnyWithDurable(t reflect.Type) reflect.Type {
	switch t.Kind() {
	case reflect.Interface:
		if t.NumMethod() == 0 {
			return reflect.TypeFor[*DurableValue]()
		}
	case reflect.Map:
		return reflect.MapOf(t.Key(), substituteAnyWithDurable(t.Elem()))
	case reflect.Slice:
		return reflect.SliceOf(substituteAnyWithDurable(t.Elem()))
	case reflect.Pointer:
		return reflect.PointerTo(substituteAnyWithDurable(t.Elem()))
	}
	return t
}

func typeToString(typ reflect.Type) string {
	switch typ.Kind() {
	case reflect.Array, reflect.Slice:
		return "[]" + typeToString(typ.Elem())
	case reflect.Map:
		return fmt.Sprintf("map[%s]%s", typeToString(typ.Key()), typeToString(typ.Elem()))
	case reflect.Pointer:
		return "*" + typeToString(typ.Elem())
	default:
		pkgPath := typ.PkgPath()
		if pkgPath == "" {
			if typ == reflect.TypeFor[any]() {
				return "interface {}"
			}
			return typ.Name()
		}
		// Stored names predate the public module path and use maestro/ for it.
		if rest, ok := strings.CutPrefix(pkgPath, "github.com/dsx-ai-factory/remediation-orchestrator/"); ok {
			pkgPath = "maestro/" + rest
		} else {
			pkgPath = strings.TrimPrefix(pkgPath, storedTypePrefix)
		}
		return fmt.Sprintf("%s.%s", pkgPath, typ.Name())
	}
}

func stringToType(s string) (reflect.Type, error) {
	switch {
	case strings.HasPrefix(s, "*"):
		t, err := stringToType(s[1:])
		if err != nil {
			return nil, err
		}
		return reflect.PointerTo(t), nil
	case strings.HasPrefix(s, "]"):
		return nil, fmt.Errorf("malformed type string, hanging ']' %q", s)
	case strings.HasPrefix(s, "[]"):
		t, err := stringToType(s[2:])
		if err != nil {
			return nil, err
		}
		return reflect.SliceOf(t), nil
	case strings.HasPrefix(s, "map["):
		brackets := 1
		divider := -1
		for i := 4; i < len(s); i++ {
			if s[i] == '[' {
				brackets++
			}
			if s[i] == ']' {
				brackets--
				if brackets == 0 {
					divider = i
					break
				}
			}
		}
		if divider == -1 {
			return nil, fmt.Errorf("malformed map; could not find end of key type in %q", s)
		}

		k, err := stringToType(s[4:divider])
		if err != nil {
			return nil, err
		}
		v, err := stringToType(s[divider+1:])
		if err != nil {
			return nil, err
		}
		return reflect.MapOf(k, v), nil
	default:
		typedValueRegistryMu.RLock()
		typ, ok := typedValueRegistry[s]
		if rest, moved := strings.CutPrefix(s, "maestro/internal/"); !ok && moved {
			// Every package under maestro/internal moved to maestro/sdk, and
			// values stored before the move still carry the old path.
			typ, ok = typedValueRegistry["maestro/sdk/"+rest]
		}
		typedValueRegistryMu.RUnlock()
		if !ok {
			return nil, fmt.Errorf("unregistered type %q found while unmarshaling value", s)
		}
		return typ, nil

	}
}

var (
	typedValueRegistry   = make(map[string]reflect.Type)
	typedValueRegistryMu sync.RWMutex
)

// storedTypePrefix is cut from the package path of types outside this module
// when naming them in stored values. A build sets it with the linker's -X flag
// when its own packages were named without that prefix before they took it.
var storedTypePrefix string

// registerDurableBaseType registers the simplified base type (value form) in the durable registry,
func registerDurableBaseType(typ reflect.Type) {
	switch typ.Kind() {
	case reflect.Array, reflect.Slice:
		registerDurableBaseType(typ.Elem())
	case reflect.Map:
		registerDurableBaseType(typ.Key())
		registerDurableBaseType(typ.Elem())
	case reflect.Pointer:
		registerDurableBaseType(typ.Elem())
	default:
		typedValueRegistryMu.Lock()
		typedValueRegistry[typeToString(typ)] = typ
		typedValueRegistryMu.Unlock()
	}
}

func RegisterDurableValueType[T any]() {
	registerDurableBaseType(reflect.TypeFor[T]())
}

func init() {
	// register all of the basic types
	RegisterDurableValueType[bool]()
	RegisterDurableValueType[int8]()
	RegisterDurableValueType[int16]()
	RegisterDurableValueType[int32]()
	RegisterDurableValueType[int64]()
	RegisterDurableValueType[int]()
	RegisterDurableValueType[uint8]()
	RegisterDurableValueType[uint16]()
	RegisterDurableValueType[uint32]()
	RegisterDurableValueType[uint64]()
	RegisterDurableValueType[uint]()
	RegisterDurableValueType[float32]()
	RegisterDurableValueType[float64]()
	RegisterDurableValueType[complex64]()
	RegisterDurableValueType[complex128]()
	RegisterDurableValueType[byte]()
	RegisterDurableValueType[rune]()
	RegisterDurableValueType[string]()
	RegisterDurableValueType[time.Time]()
	RegisterDurableValueType[big.Int]()
	// Only for stringToType to resolve "interface {}" inside container
	// tags like map[string]interface {}. No value is stored as plain any:
	// envelopes carry the concrete type at each slot.
	RegisterDurableValueType[any]()
}
