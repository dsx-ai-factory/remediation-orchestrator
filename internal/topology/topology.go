// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package topology defines provider-agnostic cluster topology types: a Topology
// is a set of Blocks, each grouping the hostnames that share a physical domain
// (e.g. a rack). Providers such as the slurm module construct and enrich these
// types; consumers depend on this package without depending on any provider.
package topology

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// ErrRackNamingNotConfigured is returned by domain-name providers when the
// rack naming pattern is unset. Use errors.Is to check; substring matching on
// the message would break silently if the wording changes.
var ErrRackNamingNotConfigured = errors.New("rack naming pattern is not configured")

// ErrNoDomainForHostname means the provider answered and this hostname has no
// domain. Callers skip it and treat any other error as a failed lookup, so a
// provider must never wrap it around a failure to answer.
var ErrNoDomainForHostname = errors.New("hostname does not resolve to any domain")

// Topology is the block-level layout of a cluster as reported by a provider.
type Topology struct {
	Blocks []*Block

	// SyncedAt is when the provider's data was last refreshed, for providers
	// that answer from a periodic sync rather than a live source. Zero when
	// the provider does not track it.
	SyncedAt time.Time

	// derived lazily from Blocks, never serialized; go through FindBlockForHostname
	hostnameIndex map[string]*Block
}

// FindBlockForHostname finds the block that contains a given hostname, if there is one.
func (t *Topology) FindBlockForHostname(hostname string) (*Block, error) {
	if t.hostnameIndex == nil {
		t.hostnameIndex = IndexBlocksByHostname(t.Blocks)
	}
	block, ok := t.hostnameIndex[hostname]
	if !ok {
		return nil, fmt.Errorf("hostname did not match any topology block")
	}
	return block, nil
}

// IndexBlocksByHostname maps each hostname to its containing block; the first block
// wins, matching the linear scan it replaced. Providers that cache an index
// share this so the tie-break rule cannot drift.
func IndexBlocksByHostname(blocks []*Block) map[string]*Block {
	index := make(map[string]*Block)
	for _, block := range blocks {
		for _, h := range block.hostnames {
			if _, ok := index[h]; !ok {
				index[h] = block
			}
		}
	}
	return index
}

// Block is a group of hostnames that share a physical domain, such as a rack.
type Block struct {
	Name        string
	Index       int
	Size        int // as reported by the provider; may differ from len(Hostnames())
	NodePattern string
	DomainName  string // may be empty
	// always sorted; the invariant can only be established by NewBlock or UnmarshalJSON
	hostnames []string
}

// NewBlock constructs a Block with sorted hostnames. Size defaults to
// len(hostnames); providers may override it with their own reported value.
func NewBlock(index int, name, nodePattern string, hostnames []string) *Block {
	return &Block{
		Name:        name,
		Index:       index,
		Size:        len(hostnames),
		NodePattern: nodePattern,
		hostnames:   slices.Sorted(slices.Values(hostnames)),
	}
}

// MarshalJSON emits hostnames as an exported Hostnames field, keeping the wire
// shape compatible with existing Temporal history.
func (b Block) MarshalJSON() ([]byte, error) {
	type plain Block // methodless copy; avoids recursing into this method
	return json.Marshal(struct {
		plain
		Hostnames []string
	}{plain(b), b.hostnames})
}

// UnmarshalJSON restores hostnames from the wire and sorts them.
func (b *Block) UnmarshalJSON(data []byte) error {
	type plain Block
	var w struct {
		plain
		Hostnames []string
	}
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	*b = Block(w.plain)
	b.hostnames = slices.Sorted(slices.Values(w.Hostnames))
	return nil
}

// Hostnames returns a sorted copy of the block's node list.
func (b *Block) Hostnames() []string {
	return slices.Clone(b.hostnames)
}

// DisplayName returns DomainName, falling back to NodePattern.
func (b *Block) DisplayName() string {
	if b.DomainName != "" {
		return b.DomainName
	}
	return b.NodePattern
}

// ContainsNode checks if the block contains a given node.
func (b *Block) ContainsNode(node string) bool {
	return slices.Contains(b.hostnames, node)
}
