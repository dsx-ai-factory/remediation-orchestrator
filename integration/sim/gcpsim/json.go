// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package gcpsim

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// The wrapper keeps protobuf JSON at the wire boundary without changing the
// simulator's typed Go API or exposing generated struct tags as a seed schema.
type protoJSON[T any, P interface {
	*T
	proto.Message
}] struct{ value P }

func (p protoJSON[T, P]) MarshalJSON() ([]byte, error) {
	if !p.value.ProtoReflect().IsValid() {
		return []byte("null"), nil
	}
	return protojson.Marshal(p.value)
}

func (p *protoJSON[T, P]) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		p.value = nil
		return nil
	}
	value := P(new(T))
	if err := protojson.Unmarshal(data, value); err != nil {
		return err
	}
	p.value = value
	return nil
}

func wrapMessages[T any, P interface {
	*T
	proto.Message
}](messages []P) []protoJSON[T, P] {
	if messages == nil {
		return nil
	}
	result := make([]protoJSON[T, P], len(messages))
	for i, message := range messages {
		result[i].value = message
	}
	return result
}

func unwrapMessages[T any, P interface {
	*T
	proto.Message
}](messages []protoJSON[T, P]) []P {
	if messages == nil {
		return nil
	}
	result := make([]P, len(messages))
	for i, message := range messages {
		result[i] = message.value
	}
	return result
}

func decodeJSON(data []byte, value any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("unexpected trailing JSON")
	}
	return nil
}

// Canonicalize keys and whitespace before hashing: protojson deliberately
// does not promise byte-stable output, even between builds of one version.
func canonicalJSON(data []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func (s *Seed) UnmarshalJSON(data []byte) error {
	type plain Seed
	var decoded plain
	if err := decodeJSON(data, &decoded); err != nil {
		return err
	}
	*s = Seed(decoded)
	return nil
}

func (s InstanceSeed) MarshalJSON() ([]byte, error) {
	type plain InstanceSeed
	return json.Marshal(struct {
		Resource protoJSON[computepb.Instance, *computepb.Instance] `json:"resource"`
		plain
	}{protoJSON[computepb.Instance, *computepb.Instance]{s.Resource}, plain(s)})
}

func (s *InstanceSeed) UnmarshalJSON(data []byte) error {
	type plain InstanceSeed
	var decoded struct {
		Resource protoJSON[computepb.Instance, *computepb.Instance] `json:"resource"`
		plain
	}
	if err := decodeJSON(data, &decoded); err != nil {
		return err
	}
	*s = InstanceSeed(decoded.plain)
	s.Resource = decoded.Resource.value
	return nil
}

func (s ReservationSeed) MarshalJSON() ([]byte, error) {
	type plain ReservationSeed
	return json.Marshal(struct {
		Resource protoJSON[computepb.Reservation, *computepb.Reservation] `json:"resource"`
		plain
	}{protoJSON[computepb.Reservation, *computepb.Reservation]{s.Resource}, plain(s)})
}

func (s *ReservationSeed) UnmarshalJSON(data []byte) error {
	type plain ReservationSeed
	var decoded struct {
		Resource protoJSON[computepb.Reservation, *computepb.Reservation] `json:"resource"`
		plain
	}
	if err := decodeJSON(data, &decoded); err != nil {
		return err
	}
	*s = ReservationSeed(decoded.plain)
	s.Resource = decoded.Resource.value
	return nil
}

func (s BlockSeed) MarshalJSON() ([]byte, error) {
	type plain BlockSeed
	return json.Marshal(struct {
		Resource protoJSON[computepb.ReservationBlock, *computepb.ReservationBlock] `json:"resource"`
		plain
	}{protoJSON[computepb.ReservationBlock, *computepb.ReservationBlock]{s.Resource}, plain(s)})
}

func (s *BlockSeed) UnmarshalJSON(data []byte) error {
	type plain BlockSeed
	var decoded struct {
		Resource protoJSON[computepb.ReservationBlock, *computepb.ReservationBlock] `json:"resource"`
		plain
	}
	if err := decodeJSON(data, &decoded); err != nil {
		return err
	}
	*s = BlockSeed(decoded.plain)
	s.Resource = decoded.Resource.value
	return nil
}

func (s SubBlockSeed) MarshalJSON() ([]byte, error) {
	type plain SubBlockSeed
	return json.Marshal(struct {
		Resource protoJSON[computepb.ReservationSubBlock, *computepb.ReservationSubBlock] `json:"resource"`
		plain
	}{protoJSON[computepb.ReservationSubBlock, *computepb.ReservationSubBlock]{s.Resource}, plain(s)})
}

func (s *SubBlockSeed) UnmarshalJSON(data []byte) error {
	type plain SubBlockSeed
	var decoded struct {
		Resource protoJSON[computepb.ReservationSubBlock, *computepb.ReservationSubBlock] `json:"resource"`
		plain
	}
	if err := decodeJSON(data, &decoded); err != nil {
		return err
	}
	*s = SubBlockSeed(decoded.plain)
	s.Resource = decoded.Resource.value
	return nil
}

func (s InstanceTransition) MarshalJSON() ([]byte, error) {
	type plain InstanceTransition
	return json.Marshal(struct {
		Maintenance []protoJSON[computepb.UpcomingMaintenance, *computepb.UpcomingMaintenance] `json:"maintenance,omitempty"`
		plain
	}{wrapMessages[computepb.UpcomingMaintenance](s.Maintenance), plain(s)})
}

func (s *InstanceTransition) UnmarshalJSON(data []byte) error {
	type plain InstanceTransition
	var decoded struct {
		Maintenance []protoJSON[computepb.UpcomingMaintenance, *computepb.UpcomingMaintenance] `json:"maintenance,omitempty"`
		plain
	}
	if err := decodeJSON(data, &decoded); err != nil {
		return err
	}
	*s = InstanceTransition(decoded.plain)
	s.Maintenance = unwrapMessages(decoded.Maintenance)
	return nil
}

func (s Observation) MarshalJSON() ([]byte, error) {
	type plain Observation
	return json.Marshal(struct {
		Operations []protoJSON[computepb.Operation, *computepb.Operation] `json:"operations"`
		plain
	}{wrapMessages[computepb.Operation](s.Operations), plain(s)})
}

func (s *Observation) UnmarshalJSON(data []byte) error {
	type plain Observation
	var decoded struct {
		Operations []protoJSON[computepb.Operation, *computepb.Operation] `json:"operations"`
		plain
	}
	if err := decodeJSON(data, &decoded); err != nil {
		return err
	}
	*s = Observation(decoded.plain)
	s.Operations = unwrapMessages(decoded.Operations)
	return nil
}

func (s SubBlockState) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Health      protoJSON[computepb.ReservationSubBlockHealthInfo, *computepb.ReservationSubBlockHealthInfo] `json:"health"`
		Maintenance protoJSON[computepb.GroupMaintenanceInfo, *computepb.GroupMaintenanceInfo]                   `json:"maintenance"`
	}{protoJSON[computepb.ReservationSubBlockHealthInfo, *computepb.ReservationSubBlockHealthInfo]{s.Health}, protoJSON[computepb.GroupMaintenanceInfo, *computepb.GroupMaintenanceInfo]{s.Maintenance}})
}

func (s *SubBlockState) UnmarshalJSON(data []byte) error {
	var decoded struct {
		Health      protoJSON[computepb.ReservationSubBlockHealthInfo, *computepb.ReservationSubBlockHealthInfo] `json:"health"`
		Maintenance protoJSON[computepb.GroupMaintenanceInfo, *computepb.GroupMaintenanceInfo]                   `json:"maintenance"`
	}
	if err := decodeJSON(data, &decoded); err != nil {
		return err
	}
	*s = SubBlockState{Health: decoded.Health.value, Maintenance: decoded.Maintenance.value}
	return nil
}
