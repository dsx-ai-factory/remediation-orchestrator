// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package freeport

import (
	"fmt"
	"net"
)

const maxAttempts = 5

// Option configures Find/FindN behavior.
type Option func(*options)

type options struct {
	// When non-nil, only errors where retryIf returns true are retried.
	// When nil (default), all errors from fn are retried.
	retryIf func(error) bool
}

// RetryIf restricts which errors trigger a retry. By default all errors
// from fn are retried with fresh ports; use this to only retry specific ones.
func RetryIf(f func(error) bool) Option {
	return func(o *options) {
		o.retryIf = f
	}
}

// Find allocates a free port, then calls fn with it.
// The listener is held open until just before fn is called, minimizing
// the race window. If fn returns an error, Find retries with a fresh port
// (up to 5 attempts). Use RetryIf to restrict which errors are retried.
func Find(fn func(port int) error, opts ...Option) error {
	return FindN(1, func(ports []int) error {
		return fn(ports[0])
	}, opts...)
}

// FindN allocates n distinct free ports, then calls fn with all of them.
// All listeners are held open simultaneously, closed together, then fn
// is called immediately. Retries all errors by default (up to 5 attempts).
// Use RetryIf to restrict which errors are retried.
func FindN(n int, fn func(ports []int) error, opts ...Option) error {
	var cfg options
	for _, o := range opts {
		o(&cfg)
	}

	var lastErr error
	for range maxAttempts {
		ports, err := allocate(n)
		if err != nil {
			return fmt.Errorf("failed to allocate ports: %w", err)
		}

		err = fn(ports)
		if err == nil {
			return nil
		}

		if cfg.retryIf != nil && !cfg.retryIf(err) {
			return err
		}

		lastErr = err
	}
	return fmt.Errorf("still failing after %d attempts: %w", maxAttempts, lastErr)
}

func allocate(n int) ([]int, error) {
	listeners := make([]*net.TCPListener, 0, n)
	defer func() {
		for _, l := range listeners {
			l.Close()
		}
	}()

	ports := make([]int, 0, n)
	for range n {
		l, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4zero})
		if err != nil {
			return nil, err
		}
		listeners = append(listeners, l)
		ports = append(ports, l.Addr().(*net.TCPAddr).Port)
	}

	// Close all listeners together, right before returning.
	for _, l := range listeners {
		l.Close()
	}
	listeners = nil // prevent double-close in defer

	return ports, nil
}
