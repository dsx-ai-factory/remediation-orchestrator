// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package knowledge

import (
	"context"
	"iter"
)

type noop struct{}

// NewNoop returns a no-op implementation of Graph.
// All operations succeed immediately without doing any work.
// Use this for gradual rollout or when knowledge graph is disabled.
func NewNoop() Graph {
	return &noop{}
}

func (n *noop) Insert(ctx context.Context, facts []*Fact, opts ...InsertOption) (*InsertStats, error) {
	return &InsertStats{
		NumFacts:  len(facts),
		NumChunks: 0,
	}, nil
}

func (n *noop) Query(ctx context.Context, q *Query, opts ...QueryOption) (iter.Seq2[*Fact, error], *QueryStats, error) {
	stats := &QueryStats{}
	seq := func(yield func(*Fact, error) bool) {}
	return seq, stats, nil
}

func (n *noop) QueryLinkedHistory(ctx context.Context, identType, identValue string, allowedJoinTypes []string, opts ...QueryLinkedHistoryOption) ([]*LinkedPeriod, *QueryStats, error) {
	stats := &QueryStats{}
	return []*LinkedPeriod{}, stats, nil
}
