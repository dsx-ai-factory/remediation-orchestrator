// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporaltest

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync/atomic"
	"testing"

	"github.com/neilotoole/slogt"
)

func TestStartServerRespectsCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := StartServer(ctx, slogt.New(t))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("StartServer error = %v, want context.Canceled", err)
	}
}

func TestInProcessTemporalFrontendBindsLoopback(t *testing.T) {
	instance, err := StartServer(t.Context(), slogt.New(t))
	if err != nil {
		t.Fatalf("setup in-process Temporal: %v", err)
	}
	t.Cleanup(instance.Shutdown)

	frontend := instance.serverConf.Services["frontend"].RPC
	if !frontend.BindOnLocalHost {
		t.Fatal("frontend BindOnLocalHost = false, want true")
	}
	if frontend.BindOnIP != "" {
		t.Fatalf("frontend BindOnIP = %q, want empty", frontend.BindOnIP)
	}

	host, _, err := net.SplitHostPort(instance.GetAddress())
	if err != nil {
		t.Fatalf("split Temporal address %q: %v", instance.GetAddress(), err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		t.Fatalf("Temporal frontend address = %q, want loopback IP", instance.GetAddress())
	}
	namespace, err := instance.NewNamespace(t.Context(), slogt.New(t), t.Name())
	if err != nil {
		t.Fatal(err)
	}
	namespace.Shutdown()
	if err = instance.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestNamespacesUseTheirOwnersLogger(t *testing.T) {
	newLogger := func(t *testing.T, messages *atomic.Int32) *slog.Logger {
		return slogt.New(t, slogt.Factory(func(w io.Writer) slog.Handler {
			return slog.NewTextHandler(w, &slog.HandlerOptions{
				ReplaceAttr: func(groups []string, attr slog.Attr) slog.Attr {
					if attr.Key == slog.MessageKey {
						switch attr.Value.String() {
						case "namespace client marker", "Namespace-specific Temporal instance shutdown complete":
							messages.Add(1)
						}
					}
					return attr
				},
			})
		}))
	}
	var serverMessages atomic.Int32
	server, err := StartServer(t.Context(), newLogger(t, &serverMessages))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Shutdown)
	for _, name := range []string{"first", "second"} {
		t.Run(name, func(t *testing.T) {
			var messages atomic.Int32
			namespace, err := server.NewNamespace(t.Context(), newLogger(t, &messages), t.Name())
			if err != nil {
				t.Fatal(err)
			}
			namespace.(*namespaceTemporalInstance).clientOpts.Logger.Info("namespace client marker")
			namespace.Shutdown()
			if got := messages.Load(); got != 2 {
				t.Errorf("owner received %d namespace messages, want 2", got)
			}
		})
	}
	if got := serverMessages.Load(); got != 0 {
		t.Errorf("shared server received %d namespace messages, want 0", got)
	}
}
