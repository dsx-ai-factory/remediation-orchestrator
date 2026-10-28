// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package bindings

import (
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

type messageValue struct {
	catalog *Catalog
	message proto.Message
}

// Attrs leaves unset presence-aware fields as None so reuse cannot select a oneof alternative.
func (m messageValue) Attrs() scriptrt.StarDict {
	message := m.message.ProtoReflect()
	fields := message.Descriptor().Fields()
	spec := m.catalog.byName[message.Descriptor().FullName()]
	attrs := make(scriptrt.StarDict, fields.Len())
	for i := range fields.Len() {
		field := fields.Get(i)
		attrs[string(field.Name())] = &messageField{
			StarValue:  scriptrt.MakeStarValue(spec.FieldDocumentation[i], nil),
			catalog:    m.catalog,
			descriptor: field,
			value:      message.Get(field),
			present:    !field.HasPresence() || message.Has(field),
		}
	}
	return attrs
}

func (m messageValue) ProtobufMessage() proto.Message {
	return m.message
}

// MarshalJSON retains protobuf JSON encoding for bytes, 64-bit integers and well-known types.
func (m messageValue) MarshalJSON() ([]byte, error) {
	return (protojson.MarshalOptions{UseProtoNames: true}).Marshal(m.message)
}
