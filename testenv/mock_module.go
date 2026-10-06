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
	"log/slog"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

// MockModule implements the scriptrt.Module interface using a StarDict
type MockModule struct {
	name     string
	doc      string
	starDict scriptrt.StarDict
	types    []scriptrt.StarType
}

func (m *MockModule) Name() string {
	return m.name
}

func (m *MockModule) Doc() string {
	return m.doc
}

func (m *MockModule) ToStarDict(session *scriptrt.Session, logger *slog.Logger) scriptrt.StarDict {
	return m.starDict
}

// StarTypes implements the scriptrt.HasStarTypes interface
func (m *MockModule) StarTypes() []scriptrt.StarType {
	return m.types
}

// NewMockModule retains real typed Starlark values while replacing module functions.
func NewMockModule(name string, dictionary scriptrt.StarDict, types ...scriptrt.StarType) *MockModule {
	return &MockModule{name: name, doc: "Mock module for " + name, starDict: dictionary, types: types}
}
