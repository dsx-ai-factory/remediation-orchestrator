// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalindexer

import (
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/indexer"
)

func DefaultConfig() indexer.IndexerConfig {
	return indexer.IndexerConfig{
		BatchSize:    10,
		PollInterval: time.Minute,
	}
}
