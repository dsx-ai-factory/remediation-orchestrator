// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalcodec

import (
	"strings"
	"testing"

	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/sdk/converter"
	"google.golang.org/protobuf/proto"
)

// Staged rollouts need disabled compression to preserve the default payload format.
func TestCompressionDisabledWritesPlainPayloads(t *testing.T) {
	want := strings.Repeat("node-registry-data", 1000)
	plain, err := converter.GetDefaultDataConverter().ToPayload(want)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := NewDataConverter(false).ToPayload(want)
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(payload, plain) {
		t.Fatal("disabling compression changed the plain payload")
	}
}

// Compression must not grow payloads when metadata costs more than the saved bytes.
func TestCompressionIncludesMetadataOverhead(t *testing.T) {
	// The SDK compresses this value, but encoding metadata cancels out the savings.
	value := "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ" +
		"0123456789abcdefghijklmnopqrstuvwxyzAB"
	plain, err := converter.GetDefaultDataConverter().ToPayload(value)
	if err != nil {
		t.Fatal(err)
	}
	sdkEncoded, err := converter.NewZlibCodec(converter.ZlibCodecOptions{}).Encode([]*commonpb.Payload{plain})
	if err != nil {
		t.Fatal(err)
	}
	if string(sdkEncoded[0].Metadata[converter.MetadataEncoding]) != "binary/zlib" || len(sdkEncoded[0].Data) >= proto.Size(plain) {
		t.Fatal("fixture must save space before counting encoding metadata")
	}
	if proto.Size(sdkEncoded[0]) < proto.Size(plain) {
		t.Fatal("fixture must not save space after counting encoding metadata")
	}
	encoded, err := newCodec(true, sourceSDK).Encode([]*commonpb.Payload{plain})
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(encoded[0], plain) {
		t.Fatal("compression kept a payload that did not save space including metadata")
	}
}
