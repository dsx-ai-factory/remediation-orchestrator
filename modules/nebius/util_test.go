// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nebius

import (
	"errors"
	"fmt"
	"testing"

	"go.temporal.io/sdk/temporal"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestWrapGrpcErrorPreservesOtherErrors(t *testing.T) {
	plain := errors.New("local failure")
	for _, err := range []error{nil, plain, fmt.Errorf("request: %w", plain), status.Error(codes.OK, "success")} {
		if got := WrapGrpcError(err); got != err {
			t.Errorf("WrapGrpcError(%v) = %v, want original error", err, got)
		}
	}
}

func TestWrapGrpcErrorClassification(t *testing.T) {
	for _, test := range []struct {
		code      codes.Code
		retryable bool
	}{
		{codes.Canceled, false},
		{codes.Unknown, false},
		{codes.InvalidArgument, false},
		{codes.DeadlineExceeded, true},
		{codes.NotFound, false},
		{codes.AlreadyExists, false},
		{codes.PermissionDenied, false},
		{codes.ResourceExhausted, true},
		{codes.FailedPrecondition, false},
		{codes.Aborted, true},
		{codes.OutOfRange, false},
		{codes.Unimplemented, false},
		{codes.Internal, true},
		{codes.Unavailable, true},
		{codes.DataLoss, false},
		{codes.Unauthenticated, false},
		{codes.Code(100), true},
	} {
		for _, wrapped := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/wrapped=%t", test.code, wrapped), func(t *testing.T) {
				err := status.Error(test.code, "request failed")
				if wrapped {
					err = fmt.Errorf("request context: %w", err)
				}
				got := WrapGrpcError(err)
				if test.retryable {
					if got != err {
						t.Fatalf("retryable error = %v, want original error %v", got, err)
					}
					return
				}
				var applicationErr *temporal.ApplicationError
				if !errors.As(got, &applicationErr) {
					t.Fatalf("error = %v, want Temporal application error", got)
				}
				if !applicationErr.NonRetryable() || applicationErr.Type() != test.code.String() {
					t.Errorf("classification = %s, non-retryable=%t", applicationErr.Type(), applicationErr.NonRetryable())
				}
				if want := status.Convert(err).Message(); applicationErr.Message() != want {
					t.Errorf("message = %q, want %q", applicationErr.Message(), want)
				}
				if !errors.Is(got, err) {
					t.Errorf("error %v does not preserve cause %v", got, err)
				}
			})
		}
	}
}
