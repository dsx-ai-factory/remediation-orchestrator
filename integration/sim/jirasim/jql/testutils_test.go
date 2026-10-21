// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jql

// mockFieldSource implements FieldSource for testing
type mockFieldSource struct {
	fields  map[string]any
	history map[string]FieldHistory
}

func newMockFieldSource() *mockFieldSource {
	return &mockFieldSource{
		fields:  make(map[string]any),
		history: make(map[string]FieldHistory),
	}
}

func (m *mockFieldSource) FieldValue(fieldName string) (any, error) {
	return m.fields[fieldName], nil
}

func (m *mockFieldSource) FieldHistory(fieldName string) (FieldHistory, error) {
	return m.history[fieldName], nil
}
