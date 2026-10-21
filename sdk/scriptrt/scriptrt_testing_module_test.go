// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptrt

import (
	"testing"

	"github.com/neilotoole/slogt"
)

// The activity-backed bindings dispatch bare, multi-argument Temporal
// activities that only the static loader can serve. Without a worker they
// must be absent, so a call to one fails as an undefined attribute when it
// runs instead of dispatching to nothing. create_file needs no activity and
// stays either way.
func TestTestingModuleBindingsFollowTheWorker(t *testing.T) {
	t.Parallel()

	activityBacked := []string{"read_file", "read_file_content", "create_large_file"}
	logger := slogt.New(t)
	cfg := &TestingModuleConfig{RegisterMemoryFileSource: true}

	dict := NewTestingModuleWithConfig(nil, cfg).ToStarDict(nil, logger)
	for _, name := range activityBacked {
		if _, ok := dict[name]; ok {
			t.Errorf("%s is bound without a worker; it would fail at dispatch", name)
		}
	}
	if _, ok := dict["create_file"]; !ok {
		t.Error("create_file needs no activity and must stay bound without a worker")
	}
}
