// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"errors"
	"fmt"

	"go.temporal.io/sdk/workflow"
)

// ResolveScreeningOperatingSystem returns the hall's current screening
// operating system definition. Old image generations stay registered and
// active beside the current one, so a prefix match cannot pick a winner; the
// current definition is the one whose content-addressed name the current
// manifest and SSH CA key hash to, derived by the reconciler's own helper,
// then looked up in the hall and gated on Ready+active. After a CA key
// rotation the lookup misses until the reconciler runs again. Config is
// snapshotted through a side effect so a replay keeps the inputs the original
// run resolved.
func (m *Module) ResolveScreeningOperatingSystem(ctx workflow.Context, dataHall string) (*OperatingSystem, error) {
	var image ScreeningImageConfig
	if err := workflow.SideEffect(ctx, func(workflow.Context) interface{} {
		return m.config.ScreeningImage
	}).Get(&image); err != nil {
		return nil, fmt.Errorf("decode screening image config: %w", err)
	}
	if !image.configured() {
		return nil, errors.New("no screening image is configured ([modules.nico.screening_image])")
	}
	dataHall, err := m.routeDataHall(ctx, dataHall)
	if err != nil {
		return nil, err
	}
	target, err := m.deriveScreeningOSTarget(ctx, image.osNamePrefix(), image.ManifestURL)
	if err != nil {
		return nil, err
	}
	definition, err := m.lookupScreeningOS(ctx, dataHall, target.name)
	if err != nil {
		return nil, err
	}
	if definition == nil {
		return nil, fmt.Errorf("data hall %q has no screening operating system %q; the reconciler has not registered the current image and CA key there yet", dataHall, target.name)
	}
	if err := screeningDefinitionUsable(target.name, definition); err != nil {
		return nil, err
	}
	return definition, nil
}
