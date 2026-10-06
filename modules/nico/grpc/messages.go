// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nicogrpc

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

type typedMessage interface {
	scriptrt.HasAttrs
	protobufMessage() proto.Message
}

type messageSpec struct {
	name               string
	documentation      string
	newMessage         func() proto.Message
	wrap               func(messageValue) typedMessage
	fieldDocumentation []string
}

type messageRegistry struct {
	specs  []messageSpec
	byName map[protoreflect.FullName]messageSpec
}

type messageValue struct {
	registry *messageRegistry
	message  proto.Message
}

type messageConstructor struct {
	registry *messageRegistry
	spec     messageSpec
}

type messageField struct {
	scriptrt.StarValue
	registry   *messageRegistry
	descriptor protoreflect.FieldDescriptor
	value      protoreflect.Value
	present    bool
}

// Attrs exposes unset presence-aware fields as None, rather than inventing a
// value that would select a oneof alternative when the object is reused.
func (m messageValue) Attrs() scriptrt.StarDict {
	message := m.message.ProtoReflect()
	fields := message.Descriptor().Fields()
	spec := m.registry.byName[message.Descriptor().FullName()]
	attrs := make(scriptrt.StarDict, fields.Len())
	for i := range fields.Len() {
		field := fields.Get(i)
		attrs[string(field.Name())] = &messageField{
			StarValue:  scriptrt.MakeStarValue(spec.fieldDocumentation[i], nil),
			registry:   m.registry,
			descriptor: field,
			value:      message.Get(field),
			present:    !field.HasPresence() || message.Has(field),
		}
	}
	return attrs
}

func (m messageValue) protobufMessage() proto.Message {
	return m.message
}

// MarshalJSON retains protobuf JSON encoding for nested messages, including
// bytes, 64-bit integers and well-known types.
func (m messageValue) MarshalJSON() ([]byte, error) {
	return (protojson.MarshalOptions{UseProtoNames: true}).Marshal(m.message)
}

func (c *messageConstructor) StarType(_ *scriptrt.Runtime) (string, error) {
	return "function", nil
}

func (c *messageConstructor) ReflectType() reflect.Type {
	return nil
}

func (c *messageConstructor) Doc() string {
	return "Construct " + string(c.spec.newMessage().ProtoReflect().Descriptor().FullName()) + "."
}

// Params omits field listings to bound completion payloads. Constructor calls
// bind fields directly in ToStarValue and do not use this documentation metadata.
func (c *messageConstructor) Params(_ *scriptrt.Runtime) ([]scriptrt.ArgType, error) {
	return nil, nil
}

// Returns omits redundant constructor metadata; RPCs still document their types.
func (c *messageConstructor) Returns(_ *scriptrt.Runtime) ([]scriptrt.ArgType, error) {
	return nil, nil
}

// ToStarValue binds optional fields directly because ordinary Go zero-value
// defaults cannot distinguish omission from explicitly selecting a oneof field.
func (c *messageConstructor) ToStarValue(rt *scriptrt.Runtime, name string) (starlark.Value, error) {
	return starlark.NewBuiltin(name, func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		message := c.spec.newMessage()
		fields := message.ProtoReflect().Descriptor().Fields()
		values := make([]starlark.Value, fields.Len())
		unpack := make([]any, 0, fields.Len()*2)
		for i := range fields.Len() {
			values[i] = starlark.None
			unpack = append(unpack, string(fields.Get(i).Name())+"?", &values[i])
		}
		if err := starlark.UnpackArgs(name, args, kwargs, unpack...); err != nil {
			return starlark.None, err
		}
		jsonFields := make(map[string]any, fields.Len())
		for i, value := range values {
			if value == starlark.None {
				continue
			}
			field := fields.Get(i)
			converted, err := messageFieldJSON(field, value)
			if err != nil {
				return starlark.None, fmt.Errorf("%s: field %q: %w", name, field.Name(), err)
			}
			jsonFields[string(field.Name())] = converted
		}
		encoded, err := json.Marshal(jsonFields)
		if err != nil {
			return starlark.None, fmt.Errorf("%s: encode fields: %w", name, err)
		}
		if err := decodeMessageFields(encoded, message); err != nil {
			return starlark.None, fmt.Errorf("%s: %w", name, err)
		}
		return scriptrt.MakeStarValue(c.spec.documentation, c.registry.wrap(message)).ToStarValue(rt, "")
	}), nil
}

func (c *messageConstructor) MarshalJSON() ([]byte, error) {
	return nil, fmt.Errorf("message constructors cannot be serialized")
}

func (f *messageField) StarType(rt *scriptrt.Runtime) (string, error) {
	return f.registry.fieldType(rt, f.descriptor)
}

func (f *messageField) ToStarValue(rt *scriptrt.Runtime, name string) (starlark.Value, error) {
	if !f.present {
		return starlark.None, nil
	}
	return f.registry.fieldValue(rt, name, f.descriptor, f.value)
}

func (f *messageField) MarshalJSON() ([]byte, error) {
	return nil, fmt.Errorf("serialize the containing protobuf message instead")
}

// newMessageRegistry restricts constructors to messages reachable from exposed
// methods, keeping method overrides useful for small modules and tests.
func newMessageRegistry(specs []messageSpec, methods []MethodSpec) *messageRegistry {
	needed := make(map[protoreflect.FullName]bool)
	var visit func(protoreflect.MessageDescriptor)
	visit = func(message protoreflect.MessageDescriptor) {
		if needed[message.FullName()] {
			return
		}
		needed[message.FullName()] = true
		fields := message.Fields()
		for i := range fields.Len() {
			field := fields.Get(i)
			if field.Message() != nil {
				visit(field.Message())
			}
		}
	}
	for _, method := range methods {
		visit(method.NewRequest().ProtoReflect().Descriptor())
		visit(method.NewResponse().ProtoReflect().Descriptor())
	}
	registry := &messageRegistry{byName: make(map[protoreflect.FullName]messageSpec)}
	for _, spec := range specs {
		fullName := spec.newMessage().ProtoReflect().Descriptor().FullName()
		if needed[fullName] {
			registry.specs = append(registry.specs, spec)
			registry.byName[fullName] = spec
		}
	}
	return registry
}

func (r *messageRegistry) wrap(message proto.Message) typedMessage {
	return r.byName[message.ProtoReflect().Descriptor().FullName()].wrap(messageValue{registry: r, message: message})
}

func (r *messageRegistry) starTypes() []scriptrt.StarType {
	types := make([]scriptrt.StarType, 0, len(r.specs))
	for _, spec := range r.specs {
		starType := scriptrt.MakeStarTypeWithName("", r.wrap(spec.newMessage()), "nico.grpc."+spec.name)
		// Omit model field metadata from documentation to keep completions
		// below Temporal's query result limit.
		// This does not change attributes on actual message values.
		clear(starType.Attrs())
		types = append(types, starType)
	}
	return types
}

func (r *messageRegistry) messageType(rt *scriptrt.Runtime, message protoreflect.MessageDescriptor) (string, error) {
	spec := r.byName[message.FullName()]
	typeInfo, err := rt.GetStarType("nico.grpc." + spec.name)
	if err != nil {
		return "", err
	}
	return typeInfo.StarType(rt)
}

func (r *messageRegistry) fieldType(rt *scriptrt.Runtime, field protoreflect.FieldDescriptor) (string, error) {
	if field.IsMap() {
		keyType, err := r.fieldType(rt, field.MapKey())
		if err != nil {
			return "", err
		}
		valueType, err := r.fieldType(rt, field.MapValue())
		return "dict[" + keyType + ":" + valueType + "]", err
	}
	typeName := "int"
	if field.Message() != nil {
		var err error
		typeName, err = r.messageType(rt, field.Message())
		if err != nil {
			return "", err
		}
	} else {
		switch field.Kind() {
		case protoreflect.BoolKind:
			typeName = "bool"
		case protoreflect.StringKind:
			typeName = "string"
		case protoreflect.BytesKind:
			typeName = "bytes"
		case protoreflect.FloatKind, protoreflect.DoubleKind:
			typeName = "float"
		case protoreflect.EnumKind:
			typeName = "string | int"
		}
	}
	if field.IsList() {
		typeName = "list[" + typeName + "]"
	}
	return typeName, nil
}

// fieldValue keeps nested messages typed and traverses maps in sorted order
// so inspecting a message remains deterministic inside a workflow.
func (r *messageRegistry) fieldValue(rt *scriptrt.Runtime, name string, field protoreflect.FieldDescriptor, value protoreflect.Value) (starlark.Value, error) {
	if field.IsList() {
		list := value.List()
		values := make([]starlark.Value, 0, list.Len())
		for i := range list.Len() {
			item, err := r.scalarValue(rt, name, field, list.Get(i))
			if err != nil {
				return starlark.None, err
			}
			values = append(values, item)
		}
		result := starlark.NewList(values)
		result.Freeze()
		return result, nil
	}
	if field.IsMap() {
		mapping := value.Map()
		keys := make([]protoreflect.MapKey, 0, mapping.Len())
		mapping.Range(func(key protoreflect.MapKey, _ protoreflect.Value) bool {
			keys = append(keys, key)
			return true
		})
		slices.SortFunc(keys, func(a, b protoreflect.MapKey) int {
			return strings.Compare(fmt.Sprint(a.Interface()), fmt.Sprint(b.Interface()))
		})
		dict := starlark.NewDict(len(keys))
		for _, key := range keys {
			starKey, err := r.scalarValue(rt, name, field.MapKey(), key.Value())
			if err != nil {
				return starlark.None, err
			}
			starValue, err := r.scalarValue(rt, name, field.MapValue(), mapping.Get(key))
			if err != nil {
				return starlark.None, err
			}
			if err := dict.SetKey(starKey, starValue); err != nil {
				return starlark.None, err
			}
		}
		dict.Freeze()
		return dict, nil
	}
	return r.scalarValue(rt, name, field, value)
}

func (r *messageRegistry) scalarValue(rt *scriptrt.Runtime, name string, field protoreflect.FieldDescriptor, value protoreflect.Value) (starlark.Value, error) {
	converted := value.Interface()
	switch field.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		converted = r.wrap(value.Message().Interface())
	case protoreflect.BytesKind:
		converted = starlark.Bytes(value.Bytes())
	case protoreflect.EnumKind:
		converted = int32(value.Enum())
		if enum := field.Enum().Values().ByNumber(value.Enum()); enum != nil {
			converted = string(enum.Name())
		}
	}
	return scriptrt.MakeStarValue("", converted).ToStarValue(rt, name)
}

// decodeMessageFields accepts seconds/nanos constructors for timestamps and
// durations even though their protobuf JSON representation is a single string.
func decodeMessageFields(encoded []byte, message proto.Message) error {
	switch message.ProtoReflect().Descriptor().FullName() {
	case "google.protobuf.Timestamp", "google.protobuf.Duration":
		if err := json.Unmarshal(encoded, message); err != nil {
			return err
		}
		_, err := protojson.Marshal(message)
		return err
	default:
		return protojson.Unmarshal(encoded, message)
	}
}

// messageFieldJSON converts containers and typed messages to protobuf JSON;
// protobuf decoding owns range checks and oneof exclusivity.
func messageFieldJSON(field protoreflect.FieldDescriptor, value starlark.Value) (any, error) {
	if field.IsMap() {
		dict, ok := value.(*starlark.Dict)
		if !ok {
			return nil, fmt.Errorf("expected a dictionary, got %s", value.Type())
		}
		converted := make(map[string]any, dict.Len())
		for _, item := range dict.Items() {
			key, err := scalarFieldJSON(field.MapKey(), item[0])
			if err != nil {
				return nil, err
			}
			entry, err := scalarFieldJSON(field.MapValue(), item[1])
			if err != nil {
				return nil, err
			}
			converted[fmt.Sprint(key)] = entry
		}
		return converted, nil
	}
	if field.IsList() {
		var values starlark.Indexable
		switch list := value.(type) {
		case *starlark.List:
			values = list
		case starlark.Tuple:
			values = list
		default:
			return nil, fmt.Errorf("expected a list or tuple, got %s", value.Type())
		}
		converted := make([]any, 0, values.Len())
		for i := range values.Len() {
			item, err := scalarFieldJSON(field, values.Index(i))
			if err != nil {
				return nil, fmt.Errorf("item %d: %w", i, err)
			}
			converted = append(converted, item)
		}
		return converted, nil
	}
	return scalarFieldJSON(field, value)
}

func scalarFieldJSON(field protoreflect.FieldDescriptor, value starlark.Value) (any, error) {
	if field.Message() != nil {
		converted, err := scriptrt.FromStarValue(value)
		if err != nil {
			return nil, err
		}
		message, ok := converted.(typedMessage)
		if !ok || message.protobufMessage().ProtoReflect().Descriptor().FullName() != field.Message().FullName() {
			return nil, fmt.Errorf("expected %s, got %s", field.Message().FullName(), value.Type())
		}
		encoded, err := protojson.Marshal(message.protobufMessage())
		return json.RawMessage(encoded), err
	}
	valid := false
	switch field.Kind() {
	case protoreflect.BoolKind:
		_, valid = value.(starlark.Bool)
	case protoreflect.StringKind:
		_, valid = value.(starlark.String)
	case protoreflect.BytesKind:
		bytes, ok := value.(starlark.Bytes)
		if ok {
			return []byte(bytes), nil
		}
	case protoreflect.EnumKind:
		_, isString := value.(starlark.String)
		_, isInt := value.(starlark.Int)
		valid = isString || isInt
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		_, isFloat := value.(starlark.Float)
		_, isInt := value.(starlark.Int)
		valid = isFloat || isInt
	default:
		_, valid = value.(starlark.Int)
	}
	if !valid {
		return nil, fmt.Errorf("expected protobuf %s, got %s", field.Kind(), value.Type())
	}
	return scriptrt.FromStarValue(value)
}
