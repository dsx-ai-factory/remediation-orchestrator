// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalcodec_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/proto"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalcodec"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
)

func compressedWorkflow(ctx workflow.Context, input string) (string, error) {
	if checkErr := workflow.SetQueryHandler(ctx, "data", func() (string, error) { return input, nil }); checkErr != nil {
		return "", checkErr
	}
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
	var output string
	err := workflow.ExecuteActivity(ctx, compressedActivity, input, 7).Get(ctx, &output)
	return output, err
}

func compressedActivity(_ context.Context, input string, _ int) (string, error) { return input, nil }

// Compression must let oversized activity payloads complete against a real server.
// Disabling new compression must not break access to existing results or queries.
func TestLargePayloadHistoryAndQuery(t *testing.T) {
	instance := temporaltest.GetSharedTemporal(t, func(o *client.Options) { o.DataConverter = temporalcodec.NewDataConverter(true) })
	c := instance.GetClient()
	w := worker.New(c, t.Name(), worker.Options{})
	w.RegisterWorkflow(compressedWorkflow)
	w.RegisterActivity(compressedActivity)
	if checkErr := w.Start(); checkErr != nil {
		t.Fatal(checkErr)
	}
	t.Cleanup(w.Stop)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	want := strings.Repeat("x", 3*1024*1024)
	run, err := c.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: t.Name(), TaskQueue: t.Name()}, compressedWorkflow, want)
	if err != nil {
		t.Fatal(err)
	}
	var got string
	if checkErr := run.Get(ctx, &got); checkErr != nil {
		t.Fatal(checkErr)
	}
	if got != want {
		t.Fatal("activity/workflow result differs")
	}

	reader, err := client.Dial(client.Options{HostPort: instance.GetAddress(), Namespace: instance.GetNamespace(), DataConverter: temporalcodec.NewDataConverter(false)})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	query, err := reader.QueryWorkflow(ctx, run.GetID(), run.GetRunID(), "data")
	if err != nil {
		t.Fatal(err)
	}
	var queryResult string
	if checkErr := query.Get(&queryResult); checkErr != nil {
		t.Fatal(checkErr)
	}
	if queryResult != want {
		t.Fatal("query result differs")
	}
	var disabledResult string
	if checkErr := reader.GetWorkflow(ctx, run.GetID(), run.GetRunID()).Get(ctx, &disabledResult); checkErr != nil {
		t.Fatal(checkErr)
	}
	if disabledResult != want {
		t.Fatal("disabled-writes client cannot read result")
	}

	iter := reader.GetWorkflowHistory(ctx, run.GetID(), run.GetRunID(), false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	sawInput, sawResult := false, false
	for iter.HasNext() {
		event, nextErr := iter.Next()
		if nextErr != nil {
			t.Fatal(nextErr)
		}
		if attrs := event.GetActivityTaskScheduledEventAttributes(); attrs != nil {
			p := attrs.Input.Payloads
			if string(p[0].Metadata[converter.MetadataEncoding]) != "binary/zlib" || string(p[1].Metadata[converter.MetadataEncoding]) != "json/plain" {
				t.Fatal("expected mixed compressed/plain activity inputs")
			}
			if proto.Size(attrs.Input) >= 2*1024*1024 {
				t.Fatal("activity input exceeds limit")
			}
			sawInput = true
		}
		if attrs := event.GetActivityTaskCompletedEventAttributes(); attrs != nil {
			if string(attrs.Result.Payloads[0].Metadata[converter.MetadataEncoding]) != "binary/zlib" {
				t.Fatal("activity result was not compressed")
			}
			sawResult = true
		}
	}
	if !sawInput || !sawResult {
		t.Fatal("missing activity history")
	}
}
