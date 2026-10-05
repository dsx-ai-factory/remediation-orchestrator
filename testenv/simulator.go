// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package testenv

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
)

// LocalSimulator is the existing protocol handler and its module configuration.
type LocalSimulator interface {
	http.Handler
	AdditionalModuleConfig(address string) (moduleName, config string)
}

// HTTPSimulator adapts existing handlers without changing their protocol behavior.
type HTTPSimulator struct{ Handler LocalSimulator }

func (s HTTPSimulator) Start(ctx context.Context) (string, string, func() error, error) {
	address, closeServer, err := StartHTTP(ctx, s.Handler)
	if err != nil {
		return "", "", nil, err
	}
	name, config := s.Handler.AdditionalModuleConfig(address)
	return name, config, closeServer, nil
}

// StartHTTP returns an owned loopback server and waits for Serve during cleanup.
func StartHTTP(ctx context.Context, handler http.Handler) (string, func() error, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, fmt.Errorf("listen for simulator: %w", err)
	}
	server := &http.Server{Handler: handler}
	done := make(chan error, 1)
	go func() {
		serveErr := server.Serve(listener)
		if errors.Is(serveErr, http.ErrServerClosed) {
			serveErr = nil
		}
		done <- serveErr
	}()
	var once sync.Once
	var closeErr error
	closeServer := func() error {
		once.Do(func() { closeErr = errors.Join(server.Close(), <-done) })
		return closeErr
	}
	return listener.Addr().String(), closeServer, nil
}
