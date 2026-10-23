// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
