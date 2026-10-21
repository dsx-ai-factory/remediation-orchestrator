// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package temporalcodec provides Maestro's Temporal payload compression and
// backward-compatible decoding. Decoding remains enabled when writes are disabled.
package temporalcodec

import (
	"fmt"
	"time"

	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/sdk/converter"
	"google.golang.org/protobuf/proto"
)

type payloadCodec struct {
	compress bool
	zlib     converter.PayloadCodec
	source   string
	metrics  func() (*codecMetrics, error)
}

func newCodec(compress bool, source string) *payloadCodec {
	return &payloadCodec{
		compress: compress,
		zlib:     converter.NewZlibCodec(converter.ZlibCodecOptions{}),
		source:   source,
		metrics:  loadMetrics,
	}
}

func (c *payloadCodec) Encode(payloads []*commonpb.Payload) (encoded []*commonpb.Payload, err error) {
	m, err := c.metrics()
	if err != nil {
		return nil, err
	}
	start := time.Now()
	defer func() { m.recordOperation(c.source, "encode", start, err) }()

	encoded = payloads
	if c.compress {
		encoded, err = c.zlib.Encode(payloads)
		if err != nil {
			return nil, err
		}
	}
	for i, payload := range encoded {
		before, after := proto.Size(payloads[i]), proto.Size(payload)
		outcome := "disabled"
		if c.compress {
			outcome = "compressed"
			// Include the encoding metadata in the size comparison: tiny payloads
			// can otherwise grow even when their compressed data is smaller.
			if after >= before {
				encoded[i] = payloads[i]
				after = before
				outcome = "not_smaller"
			}
		}
		m.recordPayload(c.source, outcome, before, after)
	}
	return encoded, nil
}

func (c *payloadCodec) Decode(payloads []*commonpb.Payload) (decoded []*commonpb.Payload, err error) {
	m, err := c.metrics()
	if err != nil {
		return nil, err
	}
	start := time.Now()
	defer func() { m.recordOperation(c.source, "decode", start, err) }()
	return c.zlib.Decode(payloads)
}

// NewDataConverter returns a converter that reads both plain and zlib payloads.
// compress controls only new writes, allowing compression to be disabled without
// losing access to histories already written by this version.
func NewDataConverter(compress bool) converter.DataConverter {
	return converter.NewCodecDataConverter(converter.GetDefaultDataConverter(), newCodec(compress, sourceSDK))
}

// NewHistoryDataConverter keeps replay and history metrics separate from SDK
// traffic. It decodes compressed payloads but leaves new writes uncompressed.
func NewHistoryDataConverter() converter.DataConverter {
	return converter.NewCodecDataConverter(converter.GetDefaultDataConverter(), historyCodec)
}

var (
	historyCodec     = newCodec(false, sourceHistory)
	historyConverter = NewHistoryDataConverter()
)

// FromPayload decodes a value read directly from Temporal history.
func FromPayload(payload *commonpb.Payload, value any) error {
	if payload == nil {
		return fmt.Errorf("missing Temporal payload")
	}
	return historyConverter.FromPayload(payload, value)
}

// DecodePayload removes compression while preserving the original serialization
// and metadata, for history views that display the serialized value directly.
func DecodePayload(payload *commonpb.Payload) (*commonpb.Payload, error) {
	if payload == nil {
		return nil, fmt.Errorf("missing Temporal payload")
	}
	decoded, err := historyCodec.Decode([]*commonpb.Payload{payload})
	if err != nil {
		return nil, err
	}
	return decoded[0], nil
}
