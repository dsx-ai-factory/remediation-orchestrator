// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package patterns

import (
	"fmt"
	"hash/fnv"
	"log/slog"
	"maps"
	"slices"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

type Module struct{}

func (m *Module) Doc() string {
	return `Provides common patterns for flow control and data types.
	Each pattern defines a mapping from a control case to a handler for that case. Patterns may be nested and, will cihild patterns will be provided with details about the case that was selected by the parent.
	Cases may be functions, which receive a precursor object detailing any previous selections. The returned value is used for selection purposes.
	Each handler is a function that receives a single value, the precursor, that provides information about the case that was chosen. The return value for the handler is pattern specific. See each pattern's documentation for additional details.
	`
}

func (m *Module) ToStarDict(s *scriptrt.Session, l *slog.Logger) scriptrt.StarDict {
	d := make(scriptrt.StarDict)
	maps.Copy(d, m.expressionAttrs(s, l))
	maps.Copy(d, m.selectAttrs(s, l))
	maps.Copy(d, m.sequenceAttrs(s, l))
	maps.Copy(d, m.switchAttrs(s, l))
	maps.Copy(d, m.spawnAttrs(s, l))
	maps.Copy(d, m.timeoutAttrs(s, l))
	maps.Copy(d, m.waitAttrs(s, l))
	maps.Copy(d, m.semaphoreAttrs(s, l))
	maps.Copy(d, m.poolAttrs(s, l))
	return d
}

func (m *Module) StarTypes() []scriptrt.StarType {
	return slices.Concat(
		m.metadataStarTypes(),
		m.expressionStarTypes(),
		[]scriptrt.StarType{
			scriptrt.MakeStarType("An event source that fires after a duration. Created by patterns.timeout().", &TimeoutEventSource{}),
			scriptrt.MakeStarType("An event source that fires once at an absolute deadline. Created by patterns.deadline().", &DeadlineEventSource{}),
			scriptrt.MakeStarType("An event source that runs a function asynchronously. Created by patterns.spawn().", &SpawnEventSource{}),
			scriptrt.MakeStarType("A bounded concurrency token. Created by patterns.semaphore().", &Semaphore{}),
		},
	)
}

func New() *Module {
	return &Module{}
}

type Options struct {
	Scenario string
	Strict   bool
	ID       string
}

func (o *Options) isStrict() bool {
	return o != nil && o.Strict
}

func (o *Options) id() string {
	if o == nil {
		return ""
	}
	if o.ID != "" {
		return o.ID
	}
	// Derive a stable id from the scenario. Sum([]byte(s)) on a fresh
	// hasher doesn't write s -- it appends the initial state bytes to s.
	// Use Write + Sum(nil) for an actual hash.
	h := fnv.New64a()
	_, _ = h.Write([]byte(o.Scenario))
	return fmt.Sprintf("%x", h.Sum(nil))
}
