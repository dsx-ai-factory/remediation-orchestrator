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
	"context"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/sdk/converter"
	"google.golang.org/protobuf/proto"
)

// Rollout metrics must include metadata and skipped compression to avoid overstating savings.
func TestCodecMetricsSizesAndDecisions(t *testing.T) {
	m, reader := testCodecMetrics(t)
	payloads, err := converter.GetDefaultDataConverter().ToPayloads(strings.Repeat("large payload", 1000), 7)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := measuredCodec(m, true, sourceSDK).Encode(payloads.Payloads)
	if err != nil {
		t.Fatal(err)
	}
	if _, encodeErr := measuredCodec(m, false, sourceSDK).Encode(payloads.Payloads[1:]); encodeErr != nil {
		t.Fatal(encodeErr)
	}
	data := collectCodecMetrics(t, reader)
	sizes := data[payloadSizeMetric].(metricdata.Histogram[int64])
	wantSums := map[string]int64{
		"before": int64(proto.Size(payloads.Payloads[0]) + 2*proto.Size(payloads.Payloads[1])),
		"after":  int64(proto.Size(encoded[0]) + 2*proto.Size(payloads.Payloads[1])),
	}
	if len(sizes.DataPoints) != len(wantSums) {
		t.Fatalf("size series = %d, want %d", len(sizes.DataPoints), len(wantSums))
	}
	for _, dp := range sizes.DataPoints {
		stage, _ := dp.Attributes.Value("stage")
		want, ok := wantSums[stage.AsString()]
		if !ok || dp.Count != 3 || dp.Sum != want {
			t.Fatalf("size %s: count=%d sum=%d, want count=3 sum=%d", stage.AsString(), dp.Count, dp.Sum, want)
		}
		checkMetricAttributes(t, dp.Attributes, "source", sourceSDK, "stage", stage.AsString())
	}
	decisions := data[compressionMetric].(metricdata.Sum[int64])
	wantOutcomes := map[string]bool{"compressed": true, "not_smaller": true, "disabled": true}
	if len(decisions.DataPoints) != len(wantOutcomes) {
		t.Fatalf("decision series = %d, want %d", len(decisions.DataPoints), len(wantOutcomes))
	}
	for _, dp := range decisions.DataPoints {
		outcome, _ := dp.Attributes.Value("outcome")
		if !wantOutcomes[outcome.AsString()] || dp.Value != 1 {
			t.Fatalf("unexpected decision %s = %d", outcome.AsString(), dp.Value)
		}
		checkMetricAttributes(t, dp.Attributes, "source", sourceSDK, "outcome", outcome.AsString())
	}
	durations := data[codecDurationMetric].(metricdata.Histogram[float64])
	if len(durations.DataPoints) != 1 || durations.DataPoints[0].Count != 2 {
		t.Fatalf("durations = %+v, want two encode calls", durations.DataPoints)
	}
	checkMetricAttributes(t, durations.DataPoints[0].Attributes, "source", sourceSDK, "operation", "encode")
	if _, ok := data[codecErrorsMetric]; ok {
		t.Fatal("successful calls recorded errors")
	}
}

// Codec failures must remain visible by source without inflating successful compression statistics.
func TestCodecMetricsFailuresBySource(t *testing.T) {
	m, reader := testCodecMetrics(t)
	// An invalid protobuf map key makes the SDK encoder fail before producing a payload.
	invalid := &commonpb.Payload{Metadata: map[string][]byte{string([]byte{0xff}): []byte("invalid")}}
	if _, err := measuredCodec(m, true, sourceSDK).Encode([]*commonpb.Payload{invalid}); err == nil {
		t.Fatal("expected an encoding error")
	}
	corrupt := &commonpb.Payload{Metadata: map[string][]byte{"encoding": []byte("binary/zlib")}, Data: []byte("corrupt")}
	for _, source := range []string{sourceHistory, sourceHTTP} {
		if _, err := measuredCodec(m, false, source).Decode([]*commonpb.Payload{corrupt}); err == nil {
			t.Fatalf("expected a decoding error for %s", source)
		}
	}
	data := collectCodecMetrics(t, reader)
	wantOperations := map[string]string{sourceSDK: "encode", sourceHistory: "decode", sourceHTTP: "decode"}
	errors := data[codecErrorsMetric].(metricdata.Sum[int64])
	durations := data[codecDurationMetric].(metricdata.Histogram[float64])
	if len(errors.DataPoints) != 3 || len(durations.DataPoints) != 3 {
		t.Fatal("each source must have an error and duration series")
	}
	for _, dp := range errors.DataPoints {
		source, _ := dp.Attributes.Value("source")
		checkMetricAttributes(t, dp.Attributes, "source", source.AsString(), "operation", wantOperations[source.AsString()])
		if dp.Value != 1 {
			t.Fatalf("error count = %d, want 1", dp.Value)
		}
	}
	for _, dp := range durations.DataPoints {
		source, _ := dp.Attributes.Value("source")
		checkMetricAttributes(t, dp.Attributes, "source", source.AsString(), "operation", wantOperations[source.AsString()])
		if dp.Count != 1 || dp.Sum < 0 {
			t.Fatalf("duration = %+v, want one nonnegative observation", dp)
		}
	}
	if _, ok := data[payloadSizeMetric]; ok {
		t.Fatal("failed calls recorded successful payload sizes")
	}
	if _, ok := data[compressionMetric]; ok {
		t.Fatal("failed calls recorded compression decisions")
	}
}

// Readers disable compressed writes, so they must not overwrite the startup setting reported to operators.
func TestCompressionEnabledMetricIndependentOfReaders(t *testing.T) {
	m, reader := testCodecMetrics(t)
	m.recordEnabled(t.Context(), true)
	for _, source := range []string{sourceSDK, sourceHistory, sourceHTTP} {
		if _, err := measuredCodec(m, false, source).Decode(nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, enabled := range []bool{true, false} {
		if !enabled {
			m.recordEnabled(t.Context(), false)
		}
		data := collectCodecMetrics(t, reader)
		gauge := data[compressionEnabledMetric].(metricdata.Gauge[int64])
		var want int64
		if enabled {
			want = 1
		}
		if len(gauge.DataPoints) != 1 || gauge.DataPoints[0].Value != want || gauge.DataPoints[0].Attributes.Len() != 0 {
			t.Fatalf("enabled gauge = %+v, want %d without codec labels", gauge.DataPoints, want)
		}
	}
}

func testCodecMetrics(t *testing.T) (*codecMetrics, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	m, err := newCodecMetrics(provider.Meter("codec-test"))
	if err != nil {
		t.Fatal(err)
	}
	return m, reader
}

func measuredCodec(m *codecMetrics, compress bool, source string) *payloadCodec {
	codec := newCodec(compress, source)
	codec.metrics = func() (*codecMetrics, error) { return m, nil }
	return codec
}

func collectCodecMetrics(t *testing.T, reader *sdkmetric.ManualReader) map[string]metricdata.Aggregation {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	data := make(map[string]metricdata.Aggregation)
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			data[m.Name] = m.Data
		}
	}
	return data
}

func checkMetricAttributes(t *testing.T, got attribute.Set, pairs ...string) {
	t.Helper()
	attrs := make([]attribute.KeyValue, 0, len(pairs)/2)
	for i := 0; i < len(pairs); i += 2 {
		attrs = append(attrs, attribute.String(pairs[i], pairs[i+1]))
	}
	want := attribute.NewSet(attrs...)
	if !got.Equals(&want) {
		t.Fatalf("attributes = %v, want %v", got.ToSlice(), want.ToSlice())
	}
}
