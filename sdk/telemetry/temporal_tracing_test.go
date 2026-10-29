// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/contrib/opentelemetry"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

func testWorkflowTracer(t *testing.T) (interceptor.Tracer, *tracetest.InMemoryExporter, *sdktrace.TracerProvider) {
	t.Helper()
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithSyncer(exporter),
		sdktrace.WithIDGenerator(workflowIDGenerator{}),
	)
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	tracer, err := opentelemetry.NewTracer(opentelemetry.TracerOptions{
		Tracer: provider.Tracer("test"), SpanStarter: TemporalSpanStarter,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tracer, exporter, provider
}

func startTemporalSpan(t *testing.T, tracer interceptor.Tracer, options interceptor.TracerStartSpanOptions) interceptor.TracerSpan {
	t.Helper()
	span, err := tracer.StartSpan(&options)
	if err != nil {
		t.Fatal(err)
	}
	return span
}

func TestWorkflowTracingReconstructionKeepsDistinctSpans(t *testing.T) {
	tracer, exporter, provider := testWorkflowTracer(t)
	caller := startTemporalSpan(t, tracer, interceptor.TracerStartSpanOptions{
		Operation: "StartWorkflow", Name: "caller", ToHeader: true,
	})
	header, err := tracer.MarshalSpan(caller)
	if err != nil {
		t.Fatal(err)
	}
	caller.Finish(&interceptor.TracerFinishSpanOptions{})
	callerContext := onlySpanNamed(t, exporter, "StartWorkflow:caller").SpanContext

	for _, phase := range []string{"before", "after"} {
		// Use the persisted header to recreate the parent, as a new worker would.
		reconstructed, err := opentelemetry.NewTracer(opentelemetry.TracerOptions{
			Tracer: provider.Tracer("test"), SpanStarter: TemporalSpanStarter,
		})
		if err != nil {
			t.Fatal(err)
		}
		parent, err := reconstructed.UnmarshalSpan(header)
		if err != nil {
			t.Fatal(err)
		}
		// Temporal may assign a different idempotency key during reconstruction;
		// trace identity must depend only on the persisted caller context.
		wf := startTemporalSpan(t, reconstructed, interceptor.TracerStartSpanOptions{
			Operation: "RunWorkflow", Name: "Example", Parent: parent,
			IdempotencyKey: "execution:" + phase, FromHeader: true,
		})
		activity := startTemporalSpan(t, reconstructed, interceptor.TracerStartSpanOptions{
			Operation: "StartActivity", Name: phase, Parent: wf, ToHeader: true,
		})
		activity.Finish(&interceptor.TracerFinishSpanOptions{})
		finish := &interceptor.TracerFinishSpanOptions{}
		if phase == "after" {
			finish.Error = errors.New("workflow failed")
		}
		wf.Finish(finish)
	}

	var workflows []tracetest.SpanStub
	for _, span := range exporter.GetSpans() {
		if span.Name == "RunWorkflow:Example" {
			workflows = append(workflows, span)
		}
	}
	if len(workflows) != 2 {
		t.Fatalf("got %d workflow spans, want both instances", len(workflows))
	}
	before, after := workflows[0], workflows[1]
	if before.SpanContext.TraceID() != after.SpanContext.TraceID() {
		t.Fatal("reconstruction changed the workflow trace")
	}
	if before.SpanContext.SpanID() == after.SpanContext.SpanID() {
		t.Fatal("partial and completed workflow spans share an identity")
	}
	if before.Status.Code != codes.Unset || after.Status.Code != codes.Error || after.Status.Description != "workflow failed" {
		t.Fatalf("workflow statuses = %v, %v; want separate unset and error results", before.Status, after.Status)
	}
	if before.Parent.IsValid() || after.Parent.IsValid() {
		t.Fatal("workflow spans must be real roots for trace search")
	}
	for i, phase := range []string{"before", "after"} {
		wf := workflows[i]
		act := onlySpanNamed(t, exporter, "StartActivity:"+phase)
		if wf.SpanContext.TraceID() == callerContext.TraceID() {
			t.Fatal("workflow shares the caller's trace")
		}
		if act.SpanContext.TraceID() != wf.SpanContext.TraceID() || act.Parent.SpanID() != wf.SpanContext.SpanID() {
			t.Fatal("activity does not belong to its workflow span")
		}
		if len(wf.Links) != 1 || (wf.Links[0].SpanContext.TraceID() != callerContext.TraceID() || wf.Links[0].SpanContext.SpanID() != callerContext.SpanID()) {
			t.Fatalf("workflow links = %v, want caller %v", wf.Links, callerContext)
		}
	}
}

func TestWorkflowTracingSeparatesStarts(t *testing.T) {
	tracer, exporter, _ := testWorkflowTracer(t)
	ancestor := startTemporalSpan(t, tracer, interceptor.TracerStartSpanOptions{Operation: "RunActivity", Name: "launcher"})
	seen := make(map[trace.TraceID]bool)
	for _, withCaller := range []bool{true, false} {
		for range 2 {
			var caller interceptor.TracerSpan
			if withCaller {
				caller = startTemporalSpan(t, tracer, interceptor.TracerStartSpanOptions{
					Operation: "StartWorkflow", Name: "caller", Parent: ancestor, ToHeader: true,
				})
			}
			wf := startTemporalSpan(t, tracer, interceptor.TracerStartSpanOptions{
				Operation: "RunWorkflow", Name: "Example", Parent: caller,
			})
			wf.Finish(&interceptor.TracerFinishSpanOptions{})
			span := onlySpanNamed(t, exporter, "RunWorkflow:Example")
			id := span.SpanContext.TraceID()
			if seen[id] {
				t.Fatalf("separate starts share trace %s", id)
			}
			seen[id] = true
			if span.Parent.IsValid() {
				t.Fatal("workflow span must be a real root for trace search")
			}
			if !withCaller && len(span.Links) != 0 {
				t.Fatal("workflow without a caller must be an unlinked root")
			}
			if caller != nil {
				caller.Finish(&interceptor.TracerFinishSpanOptions{})
			}
			exporter.Reset()
		}
	}
	ancestor.Finish(&interceptor.TracerFinishSpanOptions{})
}

func TestWorkflowTracingChildWorkflow(t *testing.T) {
	tracer, exporter, _ := testWorkflowTracer(t)
	var suite testsuite.WorkflowTestSuite
	suite.SetLogger(log.NewStructuredLogger(slogt.New(t)))
	env := suite.NewTestWorkflowEnvironment()
	env.SetWorkerOptions(worker.Options{
		Interceptors: []interceptor.WorkerInterceptor{interceptor.NewTracingInterceptor(tracer)},
	})
	for _, name := range []string{"parent_activity", "child_activity"} {
		env.RegisterActivityWithOptions(func(context.Context) error { return nil }, activity.RegisterOptions{Name: name})
	}
	env.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
		return workflow.ExecuteActivity(ctx, "child_activity").Get(ctx, nil)
	}, workflow.RegisterOptions{Name: "child"})
	env.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
		if err := workflow.ExecuteActivity(ctx, "parent_activity").Get(ctx, nil); err != nil {
			return err
		}
		return workflow.ExecuteChildWorkflow(ctx, "child").Get(ctx, nil)
	}, workflow.RegisterOptions{Name: "parent"})
	env.ExecuteWorkflow("parent")
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}

	parent := onlySpanNamed(t, exporter, "RunWorkflow:parent")
	child := onlySpanNamed(t, exporter, "RunWorkflow:child")
	startChild := onlySpanNamed(t, exporter, "StartChildWorkflow:child")
	parentActivity := onlySpanNamed(t, exporter, "RunActivity:parent_activity")
	childActivity := onlySpanNamed(t, exporter, "RunActivity:child_activity")
	if parent.Parent.IsValid() || child.Parent.IsValid() {
		t.Fatal("workflow spans must be real roots for trace search")
	}
	if parent.SpanContext.TraceID() == child.SpanContext.TraceID() {
		t.Fatal("child workflow shares parent's trace")
	}
	if startChild.SpanContext.TraceID() != parent.SpanContext.TraceID() || startChild.Parent.SpanID() != parent.SpanContext.SpanID() {
		t.Fatal("child launch span is detached from the parent workflow")
	}
	if len(child.Links) != 1 || child.Links[0].SpanContext.SpanID() != startChild.SpanContext.SpanID() || child.Links[0].SpanContext.TraceID() != startChild.SpanContext.TraceID() {
		t.Fatalf("child links = %v, want launch span %v", child.Links, startChild.SpanContext)
	}
	if parentActivity.SpanContext.TraceID() != parent.SpanContext.TraceID() || childActivity.SpanContext.TraceID() != child.SpanContext.TraceID() {
		t.Fatal("activity trace does not match its workflow")
	}
	attrs := attribute.NewSet(child.Attributes...)
	if !attrs.HasValue("temporalWorkflowID") || !attrs.HasValue("temporalRunID") {
		t.Fatal("workflow identity attributes were lost")
	}
}

func TestWorkflowIDGeneratorLeavesOrdinarySpansRandom(t *testing.T) {
	_, _, provider := testWorkflowTracer(t)
	tracer := provider.Tracer("ordinary")
	var previous trace.TraceID
	for range 2 {
		ctx, root := tracer.Start(context.Background(), "root")
		_, child := tracer.Start(ctx, "child")
		if !root.SpanContext().IsValid() || root.SpanContext().TraceID() == previous {
			t.Fatal("ordinary roots must get fresh trace IDs")
		}
		if !child.SpanContext().IsValid() || child.SpanContext().TraceID() != root.SpanContext().TraceID() || child.SpanContext().SpanID() == root.SpanContext().SpanID() {
			t.Fatal("ordinary child must share its parent's trace with a fresh span ID")
		}
		previous = root.SpanContext().TraceID()
		child.End()
		root.End()
	}
}

func TestTemporalTracingClampsEndTime(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		start time.Time
		end   time.Time
	}{
		{name: "clock skew", start: start, end: start.Add(-time.Second)},
		{name: "normal duration", start: start, end: start.Add(time.Second)},
		{name: "default start", end: start},
		{name: "default end", start: time.Now().Add(time.Hour)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, exporter, provider := testWorkflowTracer(t)
			span := TemporalSpanStarter(context.Background(), provider.Tracer("test"), "RunActivity:Example", trace.WithTimestamp(tc.start))
			span.End(trace.WithTimestamp(tc.end))
			got := onlySpanNamed(t, exporter, "RunActivity:Example")
			if !tc.start.IsZero() && !got.StartTime.Equal(tc.start) {
				t.Fatalf("start = %s, want %s", got.StartTime, tc.start)
			}
			wantEnd := tc.end
			if wantEnd.IsZero() || wantEnd.Before(got.StartTime) {
				wantEnd = got.StartTime
			}
			if !got.EndTime.Equal(wantEnd) {
				t.Fatalf("end = %s, want %s", got.EndTime, wantEnd)
			}
		})
	}
}

func onlySpanNamed(t *testing.T, exporter *tracetest.InMemoryExporter, name string) tracetest.SpanStub {
	t.Helper()
	var found []tracetest.SpanStub
	for _, s := range exporter.GetSpans() {
		if s.Name == name {
			found = append(found, s)
		}
	}
	if len(found) != 1 {
		t.Fatalf("got %d spans named %q, want one", len(found), name)
	}
	return found[0]
}
