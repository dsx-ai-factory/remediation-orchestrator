// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tenant

import "context"

// ConfigRef identifies one tenant config row and its content hash.
type ConfigRef struct {
	ConfigID  int64
	ConfigSHA string
}

func (r ConfigRef) IsZero() bool {
	return r.ConfigID == 0
}

// ConfigSnapshot is the selected tenant module configuration plus its stable
// database identity.
type ConfigSnapshot struct {
	ConfigRef
	ConfigTOML string
}

type configRefChangeProbeKey struct{}

type configRefChangeProbe func(context.Context) (bool, error)

// WithConfigRefChangeProbe lets a dynamic activity check whether its selected
// tenant config ref has changed. Static modules have no probe.
func WithConfigRefChangeProbe(ctx context.Context, probe func(context.Context) (bool, error)) context.Context {
	return context.WithValue(ctx, configRefChangeProbeKey{}, configRefChangeProbe(probe))
}

// ConfigRefChanged returns false for static modules, whose configuration is
// fixed for the lifetime of the worker.
func ConfigRefChanged(ctx context.Context) (bool, error) {
	probe, ok := ctx.Value(configRefChangeProbeKey{}).(configRefChangeProbe)
	if !ok {
		return false, nil
	}
	return probe(ctx)
}
