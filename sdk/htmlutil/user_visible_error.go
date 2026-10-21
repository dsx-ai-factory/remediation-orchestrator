// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package htmlutil

// UserVisibleError represents an error caused by invalid user input that should
// be displayed gracefully in the UI, if possible.
type UserVisibleError interface {
	error
	// DisplayMessage returns the string the users sees.
	DisplayMessage() string
}

// NewUserVisibleError creates an error whose DisplayMessage is shown to the user.
// You can wrap it to add log-only detail while keeping the user message clean:
//
//	return fmt.Errorf("%w: got foo=%q and bar=%q",
//		htmlutil.NewUserVisibleError("Pick one, not both"), foo, bar)
func NewUserVisibleError(displayMsg string) error {
	return &userVisibleError{msg: displayMsg}
}

type userVisibleError struct {
	msg string
}

func (e *userVisibleError) Error() string          { return "Invalid input: " + e.msg }
func (e *userVisibleError) DisplayMessage() string { return e.msg }
