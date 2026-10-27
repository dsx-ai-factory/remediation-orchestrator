// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

// LaunchArgsFor defers launch arguments until can_launch has accepted a node
// subset, so arguments cannot target nodes that the gate refused. Returned keys
// must be declared by the validator and override its registered defaults.
type LaunchArgsFor func(launchable []string) (map[string]any, error)
