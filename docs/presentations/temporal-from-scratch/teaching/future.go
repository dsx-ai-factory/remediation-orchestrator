// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package teaching

// Future represents a value that will be available later.
// Calling Get blocks until the value is ready.
type Future[T any] interface {
	Get(ctx *Ctx) (T, error)
}

// ValueFuture is a simple future that can be resolved manually.
// Used for teaching and testing.
type ValueFuture[T any] struct {
	value T
	err   error
	ready bool
}

// NewValueFuture creates a new unresolved future.
func NewValueFuture[T any]() *ValueFuture[T] {
	return &ValueFuture[T]{}
}

// Get blocks until the future is resolved, then returns the value.
func (f *ValueFuture[T]) Get(ctx *Ctx) (T, error) {
	ctx.Await(func() bool { return f.ready })
	return f.value, f.err
}

// Resolve sets the future's value and marks it ready.
func (f *ValueFuture[T]) Resolve(value T) {
	f.value = value
	f.ready = true
}

// Reject sets the future's error and marks it ready.
func (f *ValueFuture[T]) Reject(err error) {
	f.err = err
	f.ready = true
}

// IsReady returns true if the future has been resolved.
func (f *ValueFuture[T]) IsReady() bool {
	return f.ready
}
