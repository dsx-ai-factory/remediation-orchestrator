// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalutil

import (
	"errors"
	"fmt"

	"go.temporal.io/sdk/temporal"
)

// WrapAsNonRetryable wraps err with a formatted message and forces the result
// to be a non-retryable *temporal.ApplicationError. If err already carries an
// *temporal.ApplicationError in its chain, its type is preserved; otherwise a
// plain fmt.Errorf wrap is returned (which Temporal treats as retryable).
//
// Temporal converts activity errors to failure protos via a type switch (not
// errors.As), so callers that want the non-retryable flag to survive must go
// through a helper like this instead of fmt.Errorf.
func WrapAsNonRetryable(err error, format string, args ...any) error {
	msg := fmt.Sprintf(format, args...)
	var appErr *temporal.ApplicationError
	if errors.As(err, &appErr) {
		return temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("%s: %s", msg, appErr.Error()),
			appErr.Type(),
			nil,
		)
	}
	return fmt.Errorf("%s: %w", msg, err)
}
