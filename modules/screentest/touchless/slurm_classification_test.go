// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Tests for Slurm classification: the pure mapper's table and the capability
// wrapper's read, labeling, chunking, and fail-closed accounting
package touchless

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestClassifySlurmLaunchability(t *testing.T) {
	tests := []struct {
		name   string
		tokens []string
		want   Launchability
	}{
		{
			name:   "plain idle is launchable",
			tokens: []string{"IDLE"},
			want:   Launchable,
		},
		{
			name:   "idle in a reservation is launchable",
			tokens: []string{"IDLE", "RESERVED"},
			want:   Launchable,
		},
		{
			// Maintenance windows overlap screening by design, so MAINT is
			// deliberately a benign companion, not an exclusion.
			name:   "idle under maintenance is launchable",
			tokens: []string{"IDLE", "MAINT", "RESERVED"},
			want:   Launchable,
		},
		{
			name:   "allocated under maintenance is resolving",
			tokens: []string{"ALLOCATED", "MAINT"},
			want:   Resolving,
		},
		{
			// MAINTENANCE is the full-word token the state parser emits;
			// MAINT is accepted alongside it.
			name:   "idle under full-word maintenance token is launchable",
			tokens: []string{"IDLE", "MAINTENANCE"},
			want:   Launchable,
		},
		{
			// Hard-unhealthy wins regardless of token order.
			name:   "hard-unhealthy token after resolving tokens is non-launchable",
			tokens: []string{"ALLOCATED", "DRAIN", "DOWN"},
			want:   NonLaunchable,
		},
		{
			// The drained-idle hold case: benignly drained with no unhealthy
			// co-state waits for its owner (covers SSH-launched work invisible
			// to the scheduler). A single-token signature cannot represent
			// this case, which is why the input is the full token list.
			name:   "drained idle in a reservation is resolving",
			tokens: []string{"IDLE", "DRAIN", "RESERVED"},
			want:   Resolving,
		},
		{
			name:   "allocated and draining off a foreign job is resolving",
			tokens: []string{"ALLOCATED", "DRAIN"},
			want:   Resolving,
		},
		{
			name:   "busy without drain is resolving",
			tokens: []string{"ALLOCATED"},
			want:   Resolving,
		},
		{
			name:   "mixed is resolving",
			tokens: []string{"MIXED", "RESERVED"},
			want:   Resolving,
		},
		{
			name:   "completing is resolving",
			tokens: []string{"COMPLETING"},
			want:   Resolving,
		},
		{
			name:   "draining is resolving",
			tokens: []string{"DRAINING", "RESERVED"},
			want:   Resolving,
		},
		{
			// Hard-unhealthy wins over drain: a DOWN node carrying DRAIN is
			// broken, not temporarily occupied.
			name:   "down with drain is non-launchable",
			tokens: []string{"DOWN", "DRAIN"},
			want:   NonLaunchable,
		},
		{
			name:   "not responding is non-launchable",
			tokens: []string{"NOT_RESPONDING", "IDLE"},
			want:   NonLaunchable,
		},
		{
			name:   "fail is non-launchable",
			tokens: []string{"FAIL"},
			want:   NonLaunchable,
		},
		{
			name:   "failing is non-launchable",
			tokens: []string{"FAILING", "ALLOCATED"},
			want:   NonLaunchable,
		},
		{
			// an idle node claimed by a pending job: the scheduler resolves
			// the claim on its own, so it holds rather than routes out
			name:   "planned is resolving",
			tokens: []string{"PLANNED"},
			want:   Resolving,
		},
		{
			name:   "invalid registration is non-launchable",
			tokens: []string{"INVALID_REG"},
			want:   NonLaunchable,
		},
		{
			name:   "unknown state token is non-launchable",
			tokens: []string{"UNKNOWN"},
			want:   NonLaunchable,
		},
		{
			name:   "future is non-launchable",
			tokens: []string{"FUTURE"},
			want:   NonLaunchable,
		},
		{
			// The asterisk is the scheduler's not-responding marker. Trimming
			// it would reclassify an unreachable node as launchable, so it is
			// never trimmed.
			name:   "asterisk suffix means not responding and is non-launchable",
			tokens: []string{"IDLE*"},
			want:   NonLaunchable,
		},
		{
			// Fail closed: a token the pipeline does not understand is not a
			// condition it can wait out.
			name:   "unrecognized token fails closed to unhealthy",
			tokens: []string{"IDLE", "POWERED_DOWN"},
			want:   NonLaunchable,
		},
		{
			// A combined unsplit string is a caller bug; it must fail closed
			// rather than be guessed at.
			name:   "combined unsplit token fails closed to unhealthy",
			tokens: []string{"IDLE+DRAIN"},
			want:   NonLaunchable,
		},
		{
			name:   "empty token list is non-launchable",
			tokens: nil,
			want:   NonLaunchable,
		},
		{
			name:   "dynamically registered idle node is launchable (divergence ledger row 48)",
			tokens: []string{"IDLE", "RESERVED", "DYNAMIC_NORM"},
			want:   Launchable,
		},
		{
			name:   "lowercase and whitespace are normalized",
			tokens: []string{" idle ", "reserved"},
			want:   Launchable,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := classifySlurmLaunchability(tt.tokens)
			if got != tt.want {
				t.Errorf("classifySlurmLaunchability(%v) = %v, want %v", tt.tokens, got, tt.want)
			}
			if !got.Valid() {
				t.Errorf("classifySlurmLaunchability(%v) returned invalid Launchability %q", tt.tokens, got)
			}
		})
	}
}

func testClassifier(slurmFake *fakeSlurm) *slurmClassifier {
	return newSlurmClassifier(slurmFake)
}

// the whole token list crosses into the mapper: single-token classification
// would read a drained-idle node as launchable
func TestClassifyNodesUsesFullTokenLists(t *testing.T) {
	slurmFake := &fakeSlurm{statesByHost: map[string][]string{
		"n1": {"IDLE"},
		"n2": {"IDLE", "DRAIN", "RESERVED"},
		"n3": {"DOWN", "DRAIN"},
	}}
	classifications, err := testClassifier(slurmFake).ClassifyNodes(nil, []string{"n1", "n2", "n3"}, groupingUnitNode)
	if err != nil {
		t.Fatalf("ClassifyNodes: %v", err)
	}
	want := []Launchability{Launchable, Resolving, NonLaunchable}
	for i, classification := range classifications {
		if classification.Launchability != want[i] {
			t.Errorf("%s health = %s, want %s", classification.Hostname, classification.Launchability, want[i])
		}
	}
	if classifications[1].PlatformState != "IDLE+DRAIN+RESERVED" {
		t.Errorf("state token = %q, want the joined list", classifications[1].PlatformState)
	}
}

func TestClassifyNodesGroupLabels(t *testing.T) {
	slurmFake := &fakeSlurm{
		statesByHost: map[string][]string{"n1": {"IDLE"}},
		domainByHost: map[string]string{"n1": "domain-a"},
		rackByHost:   map[string]string{"n1": "rack-a1"},
	}
	wantGroup := map[groupingUnit]string{groupingUnitNode: "n1", groupingUnitRack: "rack-a1", groupingUnitDomain: "domain-a"}
	for _, unit := range unitsFineToCoarse {
		classifications, err := testClassifier(slurmFake).ClassifyNodes(nil, []string{"n1"}, unit)
		if err != nil {
			t.Fatalf("ClassifyNodes(%s): %v", unit, err)
		}
		if classifications[0].Group != wantGroup[unit] {
			t.Errorf("unit %s group = %q, want %q", unit, classifications[0].Group, wantGroup[unit])
		}
		if classifications[0].Domain != "domain-a" || classifications[0].Rack != "rack-a1" {
			t.Errorf("unit %s location = (%q, %q), want (domain-a, rack-a1)", unit, classifications[0].Domain, classifications[0].Rack)
		}
	}
}

// per-node trouble excludes the node visibly and the cohort proceeds; a
// producer-level bug (a unit nothing can label, a node the naming cannot
// name) fails the call
func TestClassifyNodesExclusionAndFailure(t *testing.T) {
	slurmFake := &fakeSlurm{
		statesByHost: map[string][]string{"n1": {"IDLE"}},
		freshOmits:   []string{"n9"},
	}

	if _, err := testClassifier(slurmFake).ClassifyNodes(nil, []string{"n1"}, groupingUnit("cluster")); err == nil {
		t.Error("an unlabelable unit is a producer bug and must fail the call")
	}

	// n9 has no row (gone since the population read): no evidence of
	// launchability is not launchability
	classifications, err := testClassifier(slurmFake).ClassifyNodes(nil, []string{"n1", "n9"}, groupingUnitNode)
	if err != nil {
		t.Fatalf("ClassifyNodes: %v", err)
	}
	if classifications[1].Launchability != NonLaunchable || classifications[1].Reason == "" {
		t.Errorf("absent-row classification = %+v, want NON_LAUNCHABLE with a reason", classifications[1])
	}
	// unclassifiable is not the same claim as unhealthy: nothing here
	// witnessed the node's own state, so no platform reason code applies
	if classifications[1].ReasonCode != "" {
		t.Errorf("absent-row reason code = %q, want none: no evidence of the node's state is not a platform-unhealthy verdict", classifications[1].ReasonCode)
	}

	// n1 exists but its domain does not resolve: the census admits only named
	// nodes, so a naming failure is a producer bug, never a blank label
	slurmFake.domainByHost = map[string]string{}
	if _, err := testClassifier(slurmFake).ClassifyNodes(nil, []string{"n1"}, groupingUnitDomain); err == nil || !strings.Contains(err.Error(), "name the domain of n1") {
		t.Errorf("err = %v, want the unnamed node refused", err)
	}
}

// a rack is kept only when the naming yields one: a rackless node carries
// no rack rather than a guessed one
func TestClassifyNodesRacklessNodeKeepsNoRack(t *testing.T) {
	slurmFake := &fakeSlurm{statesByHost: map[string][]string{"n1": {"IDLE"}}, domainByHost: map[string]string{"n1": "d1"}, rackByHost: map[string]string{}}
	classifications, err := testClassifier(slurmFake).ClassifyNodes(nil, []string{"n1"}, groupingUnitDomain)
	if err != nil {
		t.Fatalf("ClassifyNodes: %v", err)
	}
	if got := classifications[0].NodeRef; got.Domain != "d1" || got.Rack != "" {
		t.Errorf("location = (%q, %q), want domain d1 and no rack", got.Domain, got.Rack)
	}
}

// a rack-grouped phase needs a real rack: a node the naming gives none is
// refused, never grouped under a guessed or blank label
func TestClassifyNodesRefusesARacklessNodeInARackPhase(t *testing.T) {
	slurmFake := &fakeSlurm{statesByHost: map[string][]string{"n1": {"IDLE"}}, domainByHost: map[string]string{"n1": "d1"}, rackByHost: map[string]string{}}
	if _, err := testClassifier(slurmFake).ClassifyNodes(nil, []string{"n1"}, groupingUnitRack); err == nil || !strings.Contains(err.Error(), "no rack label") {
		t.Errorf("err = %v, want the rackless node refused", err)
	}
}

// a pattern can capture an empty domain without erroring; that is refused
// like a failed lookup, never kept as a blank label
func TestClassifyNodesRefusesAnEmptyDomainCapture(t *testing.T) {
	slurmFake := &fakeSlurm{statesByHost: map[string][]string{"n1": {"IDLE"}}, domainByHost: map[string]string{"n1": ""}}
	if _, err := testClassifier(slurmFake).ClassifyNodes(nil, []string{"n1"}, groupingUnitDomain); err == nil || !strings.Contains(err.Error(), "empty domain") {
		t.Errorf("err = %v, want the empty domain refused", err)
	}
}

func TestClassifyNodesEmptyInput(t *testing.T) {
	slurmFake := &fakeSlurm{}
	classifications, err := testClassifier(slurmFake).ClassifyNodes(nil, nil, groupingUnitNode)
	if err != nil || len(classifications) != 0 {
		t.Fatalf("empty input = (%v, %v), want empty and no error", classifications, err)
	}
	if len(slurmFake.calls) != 0 {
		t.Errorf("calls = %v, want no reads for an empty cohort", slurmFake.calls)
	}
}

// chunking is transport only: the cohort comes back whole, in request order
func TestClassifyNodesChunksReads(t *testing.T) {
	states := map[string][]string{}
	hostnames := make([]string, 0, slurmReadPageSize*2+1)
	for i := 0; i < slurmReadPageSize*2+1; i++ {
		hostname := fmt.Sprintf("n%05d", i)
		states[hostname] = []string{"IDLE"}
		hostnames = append(hostnames, hostname)
	}
	slurmFake := &fakeSlurm{statesByHost: states}
	classifications, err := testClassifier(slurmFake).ClassifyNodes(nil, hostnames, groupingUnitNode)
	if err != nil {
		t.Fatalf("ClassifyNodes: %v", err)
	}
	if len(classifications) != len(hostnames) {
		t.Fatalf("classified %d of %d", len(classifications), len(hostnames))
	}
	for i, classification := range classifications {
		if classification.Hostname != hostnames[i] {
			t.Fatalf("classification %d = %s, want request order", i, classification.Hostname)
		}
	}
	reads := 0
	for _, call := range slurmFake.calls {
		if strings.HasPrefix(call, "getbyids:") {
			reads++
		}
	}
	if reads != 3 {
		t.Errorf("read calls = %d, want 3 chunks", reads)
	}
}

// a 2,592-node cohort reads as chunks of at most 1,000: a page of drained
// rows must stay under the per-payload limit
func TestClassifyNodesReadsInThousandNodeChunks(t *testing.T) {
	states := map[string][]string{}
	hostnames := make([]string, 0, 2592)
	for i := range 2592 {
		hostname := fmt.Sprintf("n%05d", i)
		states[hostname] = []string{"IDLE"}
		hostnames = append(hostnames, hostname)
	}
	slurmFake := &fakeSlurm{statesByHost: states}
	if _, err := testClassifier(slurmFake).ClassifyNodes(nil, hostnames, groupingUnitNode); err != nil {
		t.Fatalf("ClassifyNodes: %v", err)
	}
	var sizes []string
	for _, call := range slurmFake.calls {
		if size, found := strings.CutPrefix(call, "getbyids:"); found {
			sizes = append(sizes, size)
		}
	}
	if want := []string{"1000", "1000", "592"}; !reflect.DeepEqual(sizes, want) {
		t.Errorf("chunk sizes = %v, want %v", sizes, want)
	}
}
