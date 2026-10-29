// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
)

func TestRouteTelemetryThroughRequestCopies(t *testing.T) {
	for _, registration := range []string{"Handle", "HandleFunc"} {
		for _, tc := range []struct {
			name, pattern, path, wantRoute string
			wantStatus                     int
		}{
			{"homepage", "GET /monitor", "/monitor?tenant=example", "/monitor", http.StatusNoContent},
			{"wildcard", "GET /nodes/{id}", "/nodes/node-123", "/nodes/{id}", http.StatusNoContent},
			{"host", "GET example.com/nodes/{id}", "/nodes/node-123", "/nodes/{id}", http.StatusNoContent},
			{"methodless", "/monitor", "/monitor", "/monitor", http.StatusNoContent},
			{"unmatched", "GET /monitor", "/missing", "", http.StatusNotFound},
		} {
			t.Run(registration+"/"+tc.name, func(t *testing.T) {
				reader := sdkmetric.NewManualReader()
				meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
				t.Cleanup(func() { _ = meterProvider.Shutdown(t.Context()) })
				recorder := tracetest.NewSpanRecorder()
				tracerProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
				t.Cleanup(func() { _ = tracerProvider.Shutdown(t.Context()) })

				mux := http.NewServeMux()
				tagged := router.WithRouteTags(mux)
				handler := func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }
				if registration == "Handle" {
					tagged.Handle(tc.pattern, http.HandlerFunc(handler))
				} else {
					tagged.HandleFunc(tc.pattern, handler)
				}
				// Authenticated middleware passes a request copy to the mux.
				copied := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mux.ServeHTTP(w, r.WithContext(r.Context()))
				})
				instrumented := otelhttp.NewHandler(copied, "server",
					otelhttp.WithMeterProvider(meterProvider), otelhttp.WithTracerProvider(tracerProvider))
				response := httptest.NewRecorder()
				instrumented.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://example.com"+tc.path, nil))
				if response.Code != tc.wantStatus {
					t.Fatalf("status = %d, want %d", response.Code, tc.wantStatus)
				}

				var metrics metricdata.ResourceMetrics
				if err := reader.Collect(t.Context(), &metrics); err != nil {
					t.Fatal(err)
				}
				var points int
				for _, scope := range metrics.ScopeMetrics {
					for _, metric := range scope.Metrics {
						if metric.Name != "http.server.request.duration" {
							continue
						}
						histogram, ok := metric.Data.(metricdata.Histogram[float64])
						if !ok {
							t.Fatalf("duration data has type %T", metric.Data)
						}
						for _, point := range histogram.DataPoints {
							points++
							route, _ := point.Attributes.Value(attribute.Key("http.route"))
							if route.AsString() != tc.wantRoute {
								t.Errorf("metric route = %q, want %q", route.AsString(), tc.wantRoute)
							}
							method, _ := point.Attributes.Value(attribute.Key("http.request.method"))
							if method.AsString() != http.MethodGet {
								t.Errorf("metric method = %q, want GET", method.AsString())
							}
							if point.Count != 1 {
								t.Errorf("request count = %d, want 1", point.Count)
							}
						}
					}
				}
				if points != 1 {
					t.Errorf("duration data points = %d, want 1", points)
				}
				spans := recorder.Ended()
				if len(spans) != 1 {
					t.Fatalf("span count = %d, want 1", len(spans))
				}
				attrs := attribute.NewSet(spans[0].Attributes()...)
				route, _ := attrs.Value(attribute.Key("http.route"))
				if route.AsString() != tc.wantRoute {
					t.Errorf("span route = %q, want %q", route.AsString(), tc.wantRoute)
				}
			})
		}
	}
}
