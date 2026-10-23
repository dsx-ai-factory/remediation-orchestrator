// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalutil

import (
	"context"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

func TestTransformCannotReadWorkerEnvironment(t *testing.T) {
	t.Setenv("TRANSFORM_TEST_SECRET", "private-test-value")
	w := workertest.NewRecordingWorker()
	RegisterTransformActivity[map[string]string](w, "test", "transform", DefaultFastTimeout)
	transform := w.Activities["test/transform"].(func(context.Context, TransformArgs[map[string]string]) (*TransformResult, error))

	for _, fn := range []string{"env", "expandenv"} {
		t.Run(fn, func(t *testing.T) {
			_, err := transform(context.Background(), TransformArgs[map[string]string]{
				Template: `{{` + fn + ` "$TRANSFORM_TEST_SECRET"}}`,
			})
			if err == nil || !strings.Contains(err.Error(), `function "`+fn+`" not defined`) {
				t.Fatalf("expected unavailable template function, got %v", err)
			}
		})
	}

	result, err := transform(context.Background(), TransformArgs[map[string]string]{
		Data: map[string]string{"name": "world"}, Template: `{{upper .name}} {{add 2 3}}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Text != "WORLD 5" {
		t.Fatalf("ordinary template returned %q", result.Text)
	}
}
