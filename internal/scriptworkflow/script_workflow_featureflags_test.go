// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptworkflow

import (
	"context"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store/mockstore"
)

func TestGetAllFeatureFlagsFromStore_Activity(t *testing.T) {
	mockStore := mockstore.NewMockStore(mockstore.MockStoreData{})
	_ = mockStore.SetFeatureFlag(context.Background(), "flag1", true)
	_ = mockStore.SetFeatureFlag(context.Background(), "flag2", false)

	swa := &scriptWorkflowActivities{store: mockStore}
	res, err := swa.getAllFeatureFlagsFromStore(context.Background(), getAllFeatureFlagsFromStoreArgs{})
	if err != nil {
		t.Fatalf("getAllFeatureFlagsFromStore error: %v", err)
	}
	if res == nil {
		t.Fatalf("nil result")
	}
	if res.Flags["flag1"] != true || res.Flags["flag2"] != false {
		t.Fatalf("unexpected flags: %+v", res.Flags)
	}
}
