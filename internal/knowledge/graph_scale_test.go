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
	"errors"
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
)

// setupScaleTestGraph creates a test graph with access to pool for EXPLAIN queries.
func setupScaleTestGraph(t *testing.T) (Graph, *pgxpool.Pool, func()) {
	pool := dbtest.NewMaestroTestDB(t)
	return New(pool), pool, func() { pool.Close() }
}

// Test helpers

func selectRandomIndices(n, max int) []int {
	seen := make(map[int]bool, n)
	indices := make([]int, 0, n)
	for len(indices) < n {
		idx := rand.Intn(max)
		if !seen[idx] {
			seen[idx] = true
			indices = append(indices, idx)
		}
	}
	return indices
}

func formatBMCMAC(i int) string {
	return fmt.Sprintf("00:1e:67:%02x:%02x:%02x", i/65536, (i/256)%256, i%256)
}

// Datacenter simulation: Multiple systems with realistic linkage patterns

// generateSlurmNodes creates slurm scheduler state.
func generateSlurmNodes(numNodes int) []*Fact {
	facts := make([]*Fact, numNodes)
	for i := 0; i < numNodes; i++ {
		hostname := fmt.Sprintf("dgx-%03d", i)
		facts[i] = &Fact{
			System:    "slurm",
			SystemKey: hostname,
			Properties: []Property{
				{Type: "hostname", Value: hostname},
				{Type: "serial", Value: fmt.Sprintf("SN%08d", i)},
				{Type: "bmc_mac", Value: formatBMCMAC(i)},
			},
		}
	}
	return facts
}

func randomSlurmState() string {
	states := []string{"idle", "allocated", "down", "draining", "drained", "mixed"}
	return states[rand.Intn(len(states))]
}

func randomPartition() string {
	partitions := []string{"batch", "gpu", "interactive", "preempt", "reserved"}
	return partitions[rand.Intn(len(partitions))]
}

// generateGCPInstances creates GCP VM state.
func generateGCPInstances(numInstances int) []*Fact {
	facts := make([]*Fact, numInstances)
	for i := 0; i < numInstances; i++ {
		instanceID := fmt.Sprintf("instance-%d", 1000000000000+i)
		facts[i] = &Fact{
			System:    "gcp",
			SystemKey: instanceID,
			Properties: []Property{
				{Type: "gcp_instance_id", Value: instanceID},
				{Type: "hostname", Value: fmt.Sprintf("dgx-%03d", i)},
			},
		}
	}
	return facts
}

func randomGCPStatus() string {
	statuses := []string{"RUNNING", "PROVISIONING", "STAGING", "STOPPING", "TERMINATED", "SUSPENDED"}
	return statuses[rand.Intn(len(statuses))]
}

// generateScreenResults creates hardware screening data.
func generateScreenResults(numResults int) []*Fact {
	facts := make([]*Fact, numResults)
	for i := 0; i < numResults; i++ {
		serial := fmt.Sprintf("SN%08d", i)
		facts[i] = &Fact{
			System:    "screening",
			SystemKey: serial,
			Properties: []Property{
				{Type: "serial", Value: serial},
			},
		}
	}
	return facts
}

// generateBMCState creates BMC/iDRAC state.
func generateBMCState(numBMCs int) []*Fact {
	facts := make([]*Fact, numBMCs)
	for i := 0; i < numBMCs; i++ {
		bmcMAC := formatBMCMAC(i)
		facts[i] = &Fact{
			System:    "bmc",
			SystemKey: bmcMAC,
			Properties: []Property{
				{Type: "bmc_mac", Value: bmcMAC},
				{Type: "serial", Value: fmt.Sprintf("SN%08d", i)},
			},
		}
	}
	return facts
}

func randomPowerState() string {
	r := rand.Float64()
	if r < 0.95 {
		return "on"
	}
	states := []string{"off", "reset", "cycle"}
	return states[rand.Intn(len(states))]
}

func randomHealth() string {
	r := rand.Float64()
	if r < 0.90 {
		return "ok"
	} else if r < 0.97 {
		return "warning"
	}
	return "critical"
}

// generateMonitoringMetrics creates monitoring/observability state.
func generateMonitoringMetrics(numHosts int) []*Fact {
	facts := make([]*Fact, numHosts)
	for i := 0; i < numHosts; i++ {
		hostname := fmt.Sprintf("dgx-%03d", i)
		facts[i] = &Fact{
			System:    "monitoring",
			SystemKey: hostname,
			Properties: []Property{
				{Type: "hostname", Value: hostname},
			},
		}
	}
	return facts
}

// TestScale_InitialLoad tests initial bulk insert performance.
func TestScale_InitialLoad(t *testing.T) {
	g, _, cleanup := setupScaleTestGraph(t)
	defer cleanup()

	ctx := context.Background()
	numNodes := 1000

	t.Logf("Loading %d initial slurm nodes...", numNodes)
	start := time.Now()

	nodes := generateSlurmNodes(numNodes)
	if _, err := g.Insert(ctx, nodes); err != nil {
		t.Fatalf("Failed to insert initial nodes: %v", err)
	}

	duration := time.Since(start)
	t.Logf("Inserted %d nodes in %v (%.0f nodes/sec)",
		numNodes, duration, float64(numNodes)/duration.Seconds())

	// Verify we can query them
	q := &Query{System: "slurm"}
	count := 0
	seq, _, _ := g.Query(ctx, q)
	for d, err := range seq {
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}
		count++
		_ = d
	}

	if count != numNodes {
		t.Errorf("Expected %d nodes, got %d", numNodes, count)
	}
}

// TestScale_RepeatedUpdates simulates daily state changes over time.
func TestScale_RepeatedUpdates(t *testing.T) {
	g, _, cleanup := setupScaleTestGraph(t)
	defer cleanup()

	ctx := context.Background()
	numNodes := 1000
	updatesPerDay := 10
	numDays := 2

	t.Logf("Simulating %d nodes with %d updates/day for %d days...",
		numNodes, updatesPerDay, numDays)

	nodes := generateSlurmNodes(numNodes)
	if _, err := g.Insert(ctx, nodes); err != nil {
		t.Fatalf("Failed initial insert: %v", err)
	}

	for day := 0; day < numDays; day++ {
		updateBatches := updatesPerDay / 4
		nodesPerBatch := numNodes / 4

		var totalDuration time.Duration
		totalUpdates := 0

		for batch := 0; batch < updateBatches; batch++ {
			indices := selectRandomIndices(nodesPerBatch, numNodes)
			updates := make([]*Fact, nodesPerBatch)
			for i, nodeIdx := range indices {
				hostname := fmt.Sprintf("node-%05d", nodeIdx)
				updates[i] = &Fact{
					System:    "slurm",
					SystemKey: hostname,
					Properties: []Property{
						{Type: "hostname", Value: hostname},
						{Type: "serial", Value: fmt.Sprintf("SN%08d", nodeIdx)},
					},
				}
			}

			start := time.Now()
			if _, err := g.Insert(ctx, updates); err != nil {
				t.Fatalf("Failed batch update day=%d batch=%d: %v", day, batch, err)
			}
			totalDuration += time.Since(start)
			totalUpdates += nodesPerBatch

			time.Sleep(10 * time.Millisecond)
		}

		t.Logf("Day %d: %d updates in %v (%.0f updates/sec)",
			day, totalUpdates, totalDuration,
			float64(totalUpdates)/totalDuration.Seconds())
	}

	// Test query performance after all updates
	t.Logf("\nTesting query performance after %d days of updates...", numDays)

	queryStart := time.Now()
	hostname := "node-00000"
	allowedTypes := []string{"hostname", "serial"}
	periods, _, _ := g.QueryLinkedHistory(ctx, "hostname", hostname, allowedTypes)

	// Count total facts across all periods
	count := 0
	for _, period := range periods {
		count += len(period.Facts)
	}
	queryDuration := time.Since(queryStart)

	t.Logf("QueryLinkedHistory returned %d periods with %d total linked facts in %v", len(periods), count, queryDuration)
}

// TestScale_DatacenterSimulation simulates realistic datacenter with multiple linked systems.
func TestScale_DatacenterSimulation(t *testing.T) {
	g, pool, cleanup := setupScaleTestGraph(t)
	defer cleanup()

	ctx := context.Background()
	numHosts := 1000

	t.Logf("=== Simulating datacenter with %d hosts across 5 systems ===\n", numHosts)

	t.Logf("Phase 1: Hardware screening at intake...")
	start := time.Now()
	screens := generateScreenResults(numHosts)
	if _, err := g.Insert(ctx, screens); err != nil {
		t.Fatalf("Failed to insert screening results: %v", err)
	}
	t.Logf("  Loaded %d screening results in %v\n", numHosts, time.Since(start))

	t.Logf("Phase 2: Initial datacenter deployment...")

	start = time.Now()
	gcpInstances := generateGCPInstances(numHosts)
	if _, err := g.Insert(ctx, gcpInstances); err != nil {
		t.Fatalf("Failed to insert GCP instances: %v", err)
	}
	t.Logf("  Provisioned %d GCP instances in %v", numHosts, time.Since(start))

	start = time.Now()
	bmcState := generateBMCState(numHosts)
	if _, err := g.Insert(ctx, bmcState); err != nil {
		t.Fatalf("Failed to insert BMC state: %v", err)
	}
	t.Logf("  Registered %d BMC controllers in %v", numHosts, time.Since(start))

	start = time.Now()
	slurmNodes := generateSlurmNodes(numHosts)
	if _, err := g.Insert(ctx, slurmNodes); err != nil {
		t.Fatalf("Failed to insert Slurm nodes: %v", err)
	}
	t.Logf("  Initialized %d Slurm nodes in %v", numHosts, time.Since(start))

	start = time.Now()
	monitoring := generateMonitoringMetrics(numHosts)
	if _, err := g.Insert(ctx, monitoring); err != nil {
		t.Fatalf("Failed to insert monitoring metrics: %v", err)
	}
	t.Logf("  Started monitoring on %d hosts in %v\n", numHosts, time.Since(start))

	t.Logf("Phase 3: Simulating operations (sampling for test speed)...")

	slurmUpdates := 2
	var slurmDuration time.Duration
	for i := 0; i < slurmUpdates; i++ {
		batchSize := numHosts / 5
		indices := selectRandomIndices(batchSize, numHosts)
		updates := make([]*Fact, batchSize)
		for i, idx := range indices {
			hostname := fmt.Sprintf("dgx-%03d", idx)
			updates[i] = &Fact{
				System:    "slurm",
				SystemKey: hostname,
				Properties: []Property{
					{Type: "hostname", Value: hostname},
					{Type: "serial", Value: fmt.Sprintf("SN%08d", idx)},
					{Type: "bmc_mac", Value: formatBMCMAC(idx)},
				},
			}
		}
		updateStart := time.Now()
		if _, err := g.Insert(ctx, updates); err != nil {
			t.Fatalf("Failed Slurm update %d: %v", i, err)
		}
		slurmDuration += time.Since(updateStart)
		time.Sleep(5 * time.Millisecond)
	}
	t.Logf("  Slurm: %d updates in %v (%.0f updates/sec, production: 48x/day)",
		slurmUpdates, slurmDuration, float64(slurmUpdates)/slurmDuration.Seconds())

	bmcUpdates := 4
	var bmcDuration time.Duration
	for i := 0; i < bmcUpdates; i++ {
		batchSize := numHosts / 10
		indices := selectRandomIndices(batchSize, numHosts)
		updates := make([]*Fact, batchSize)
		for i, idx := range indices {
			bmcMAC := formatBMCMAC(idx)
			updates[i] = &Fact{
				System:    "bmc",
				SystemKey: bmcMAC,
				Properties: []Property{
					{Type: "bmc_mac", Value: bmcMAC},
					{Type: "serial", Value: fmt.Sprintf("SN%08d", idx)},
				},
			}
		}
		updateStart := time.Now()
		if _, err := g.Insert(ctx, updates); err != nil {
			t.Fatalf("Failed BMC update %d: %v", i, err)
		}
		bmcDuration += time.Since(updateStart)
		time.Sleep(5 * time.Millisecond)
	}
	t.Logf("  BMC: %d updates in %v (%.0f updates/sec, production: 96x/day)",
		bmcUpdates, bmcDuration, float64(bmcUpdates)/bmcDuration.Seconds())

	monitoringUpdates := 2
	var monitoringDuration time.Duration
	for i := 0; i < monitoringUpdates; i++ {
		allMetrics := generateMonitoringMetrics(numHosts)
		batchSize := 500
		for batch := 0; batch < numHosts/batchSize; batch++ {
			updates := allMetrics[batch*batchSize : (batch+1)*batchSize]
			updateStart := time.Now()
			if _, err := g.Insert(ctx, updates); err != nil {
				t.Fatalf("Failed monitoring update %d.%d: %v", i, batch, err)
			}
			monitoringDuration += time.Since(updateStart)
			time.Sleep(2 * time.Millisecond)
		}
	}
	t.Logf("  Monitoring: %d updates in %v (%.0f updates/sec, production: 1440x/day)\n",
		monitoringUpdates, monitoringDuration, float64(monitoringUpdates)/monitoringDuration.Seconds())

	// Run ANALYZE so query planner has accurate statistics
	t.Log("\nRunning ANALYZE for accurate query plans...")
	if _, err := pool.Exec(ctx, "ANALYZE knowledgegraph_facts"); err != nil {
		t.Fatalf("Failed to ANALYZE facts: %v", err)
	}
	if _, err := pool.Exec(ctx, "ANALYZE knowledgegraph_properties"); err != nil {
		t.Fatalf("Failed to ANALYZE properties: %v", err)
	}

	t.Logf("Phase 4: Testing query patterns...")

	// Query by serial (links screening -> BMC)
	serial := "SN00000000"
	start = time.Now()
	count := 0
	seq, _, _ := g.Query(ctx, &Query{
		Properties: []Property{{Type: "serial", Value: serial}},
	})
	for d, err := range seq {
		if err != nil {
			t.Fatalf("Query by serial failed: %v", err)
		}
		count++
		_ = d
	}
	t.Logf("  Query by serial: %d systems in %v", count, time.Since(start))

	// QueryLinkedHistory by hostname with EXPLAIN
	start = time.Now()
	count = 0
	linkedSystems := make(map[string]int)
	allowedTypes := []string{"hostname", "serial", "bmc_mac"}
	linkedPeriods, linkedStats, _ := g.QueryLinkedHistory(ctx, "hostname", "dgx-000", allowedTypes,
		WithMaxFacts(10_000), // Override default for scale test
		WithExplainLinkedHistory())
	for _, period := range linkedPeriods {
		for _, f := range period.Facts {
			count++
			linkedSystems[f.System]++
		}
	}
	t.Logf("  QueryLinkedHistory by hostname: %d periods with %d linked facts in %v", len(linkedPeriods), count, time.Since(start))
	t.Logf("    Systems linked: %v", linkedSystems)

	// Log EXPLAIN for QueryLinkedHistory
	if lines, ok := linkedStats.Explain["query_linked"]; ok {
		t.Log("\n=== EXPLAIN: QueryLinkedHistory by hostname ===")
		for _, line := range lines {
			t.Log(line)
		}
	}

	// Query by hostname with EXPLAIN
	start = time.Now()
	count = 0
	hostSeq, hostStats, _ := g.Query(ctx, &Query{
		Properties: []Property{{Type: "hostname", Value: "dgx-000"}},
	}, WithExplainQuery())
	for d, err := range hostSeq {
		if err != nil {
			t.Fatalf("Query by hostname failed: %v", err)
		}
		count++
		_ = d
	}
	t.Logf("  Query by hostname: %d systems in %v", count, time.Since(start))

	// Log EXPLAIN for Query by identifier
	if lines, ok := hostStats.Explain["query"]; ok {
		t.Log("\n=== EXPLAIN: Query by identifier ===")
		for _, line := range lines {
			t.Log(line)
		}
	}
}

// TestScale_MillionRecords loads ~1M records and provides EXPLAIN analysis.
func TestScale_MillionRecords(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping million-record test in short mode")
	}

	g, pool, cleanup := setupScaleTestGraph(t)
	defer cleanup()

	ctx := context.Background()

	numNodes := 10000
	numUpdateCycles := 150
	batchSize := 1000

	t.Logf("Loading initial %d nodes...", numNodes)
	nodes := generateSlurmNodes(numNodes)
	if _, err := g.Insert(ctx, nodes); err != nil {
		t.Fatalf("Failed initial load: %v", err)
	}

	t.Logf("Running %d update cycles with batch size %d...", numUpdateCycles, batchSize)
	for cycle := 0; cycle < numUpdateCycles; cycle++ {
		indices := selectRandomIndices(batchSize, numNodes)
		updates := make([]*Fact, batchSize)
		for i, nodeIdx := range indices {
			hostname := fmt.Sprintf("node-%05d", nodeIdx)
			updates[i] = &Fact{
				System:    "slurm",
				SystemKey: hostname,
				Properties: []Property{
					{Type: "hostname", Value: hostname},
					{Type: "serial", Value: fmt.Sprintf("SN%08d", nodeIdx)},
				},
			}
		}

		if _, err := g.Insert(ctx, updates); err != nil {
			t.Fatalf("Failed update cycle %d: %v", cycle, err)
		}

		if cycle%10 == 0 {
			t.Logf("Completed cycle %d/%d", cycle, numUpdateCycles)
		}
	}

	// Run ANALYZE for query planning
	t.Log("Running ANALYZE on tables...")
	if _, err := pool.Exec(ctx, "ANALYZE knowledgegraph_facts"); err != nil {
		t.Fatalf("Failed to ANALYZE facts: %v", err)
	}
	if _, err := pool.Exec(ctx, "ANALYZE knowledgegraph_properties"); err != nil {
		t.Fatalf("Failed to ANALYZE properties: %v", err)
	}

	// Get table sizes
	var factsCount int64
	var propertiesCount int64
	pool.QueryRow(ctx, "SELECT COUNT(*) FROM knowledgegraph_facts").Scan(&factsCount)
	pool.QueryRow(ctx, "SELECT COUNT(*) FROM knowledgegraph_properties").Scan(&propertiesCount)

	t.Logf("\n=== DATABASE STATS ===")
	t.Logf("Facts: %d", factsCount)
	t.Logf("Properties: %d", propertiesCount)

	// Run EXPLAIN with BUFFERS to see cache hit rates using WithExplainQuery
	t.Logf("\n=== EXPLAIN ANALYZE (BUFFERS): Query by identifier ===")
	explainQuery := &Query{
		Properties: []Property{{Type: "hostname", Value: "node-00000"}},
	}
	explainSeq, explainStats, err := g.Query(ctx, explainQuery, WithExplainQuery())
	if err != nil {
		t.Fatalf("Failed Query with EXPLAIN: %v", err)
	}
	// Consume iterator (required for stats to populate)
	for _, err := range explainSeq {
		if err != nil {
			t.Fatalf("Query iteration failed: %v", err)
		}
	}
	// Print EXPLAIN output
	if lines, ok := explainStats.Explain["query"]; ok {
		for _, line := range lines {
			t.Log(line)
		}
	}

	t.Logf("\n=== EXPLAIN ANALYZE (BUFFERS): QueryLinkedHistory ===")
	allowedTypes := []string{"hostname", "serial"}
	linkedPeriods, linkedStats, err := g.QueryLinkedHistory(ctx, "hostname", "node-00000", allowedTypes, WithExplainLinkedHistory())
	if err != nil {
		t.Fatalf("Failed QueryLinkedHistory with EXPLAIN: %v", err)
	}
	// Count facts across periods
	linkedFactCount := 0
	for _, period := range linkedPeriods {
		linkedFactCount += len(period.Facts)
	}
	t.Logf("Found %d periods with %d total facts", len(linkedPeriods), linkedFactCount)

	// Print EXPLAIN output
	if lines, ok := linkedStats.Explain["query_linked"]; ok {
		for _, line := range lines {
			t.Log(line)
		}
	}

	// Measure actual query performance with various patterns
	t.Logf("\n=== QUERY PERFORMANCE ===")

	// 1. Point query by identifier (should be fast with index)
	start := time.Now()
	count := 0
	idSeq, _, _ := g.Query(ctx, &Query{
		Properties: []Property{{Type: "hostname", Value: "node-00000"}},
	})
	for d, err := range idSeq {
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}
		count++
		_ = d
	}
	t.Logf("Query by identifier: %d results in %v", count, time.Since(start))

	// 2. QueryLinkedHistory for transitive closure (more complex)
	start = time.Now()
	count = 0
	allowedTypes = []string{"hostname", "serial"}
	linkPeriods, _, _ := g.QueryLinkedHistory(ctx, "hostname", "node-00000", allowedTypes)
	for _, period := range linkPeriods {
		count += len(period.Facts)
	}
	t.Logf("QueryLinkedHistory: %d periods with %d facts in %v", len(linkPeriods), count, time.Since(start))

	// 3. Query by system only (wider scan)
	start = time.Now()
	count = 0
	sysSeq, _, _ := g.Query(ctx, &Query{System: "slurm"})
	for d, err := range sysSeq {
		if err != nil {
			t.Fatalf("Query by system failed: %v", err)
		}
		count++
		_ = d
		if count >= 100 { // Limit to avoid overwhelming output
			break
		}
	}
	t.Logf("Query by system (first 100): %d results in %v", count, time.Since(start))

	// 4. Historical query (point in time in the past)
	pastTime := time.Now().Add(-30 * 24 * time.Hour) // 30 days ago
	start = time.Now()
	count = 0
	histSeq, _, _ := g.Query(ctx, &Query{
		System:     "slurm",
		SystemKeys: []string{"node-00000"},
		ValidAt:    &pastTime,
	})
	for d, err := range histSeq {
		if err != nil {
			t.Fatalf("Historical query failed: %v", err)
		}
		count++
		_ = d
	}
	t.Logf("Historical point-in-time query: %d results in %v", count, time.Since(start))
}

// TestScale_Limits tests MaxFacts and MaxPeriods limits using the scale test infrastructure.
func TestScale_Limits(t *testing.T) {
	g, _, cleanup := setupScaleTestGraph(t)
	defer cleanup()

	ctx := context.Background()

	t.Run("MaxFactsLimit", func(t *testing.T) {
		// Create a source fact with serial and hostname
		sourceFact := &Fact{
			System:    "slurm",
			SystemKey: "source-node",
			Properties: []Property{
				{Type: "serial", Value: "LIMIT-SERIAL"},
				{Type: "hostname", Value: "shared-hostname"},
			},
		}

		// Create 15 linked facts via shared hostname (none have the serial)
		linkedFacts := make([]*Fact, 15)
		for i := 0; i < 15; i++ {
			linkedFacts[i] = &Fact{
				System:    "gcp",
				SystemKey: fmt.Sprintf("limit-instance-%03d", i),
				Properties: []Property{
					{Type: "hostname", Value: "shared-hostname"},
				},
			}
		}

		allFacts := append([]*Fact{sourceFact}, linkedFacts...)
		_, err := g.Insert(ctx, allFacts)
		if err != nil {
			t.Fatalf("Insert failed: %v", err)
		}

		// Query by serial with limit of 10 facts - should hit limit since we have 15 linked
		allowedTypes := []string{"hostname"}
		periods, stats, err := g.QueryLinkedHistory(
			ctx,
			"serial",
			"LIMIT-SERIAL",
			allowedTypes,
			WithMaxFacts(10),
		)

		if !errors.Is(err, ErrTooManyResults) {
			t.Fatalf("expected ErrTooManyResults, got %v", err)
		}

		if periods != nil {
			t.Error("expected nil periods when limit exceeded")
		}

		if !stats.LimitReached || stats.LimitType != "facts" {
			t.Errorf("expected LimitReached=true and LimitType=facts, got %v/%s", stats.LimitReached, stats.LimitType)
		}
	})

	t.Run("WithinLimit", func(t *testing.T) {
		// Create source fact with serial and hostname
		sourceFact := &Fact{
			System:    "slurm",
			SystemKey: "small-source-node",
			Properties: []Property{
				{Type: "serial", Value: "SMALL-SERIAL"},
				{Type: "hostname", Value: "small-hostname"},
			},
		}

		// Create 5 linked facts via shared hostname (well within limit)
		linkedFacts := make([]*Fact, 5)
		for i := 0; i < 5; i++ {
			linkedFacts[i] = &Fact{
				System:    "gcp",
				SystemKey: fmt.Sprintf("small-instance-%03d", i),
				Properties: []Property{
					{Type: "hostname", Value: "small-hostname"},
				},
			}
		}

		allFacts := append([]*Fact{sourceFact}, linkedFacts...)
		_, err := g.Insert(ctx, allFacts)
		if err != nil {
			t.Fatalf("Insert failed: %v", err)
		}

		// Query with limit of 10 (should succeed)
		allowedTypes := []string{"hostname"}
		periods, stats, err := g.QueryLinkedHistory(
			ctx,
			"serial",
			"SMALL-SERIAL",
			allowedTypes,
			WithMaxFacts(10),
		)
		if err != nil {
			t.Fatalf("QueryLinkedHistory failed: %v", err)
		}

		if periods == nil {
			t.Fatal("expected periods to be non-nil")
		}

		if stats.LimitReached {
			t.Error("expected LimitReached to be false")
		}
	})

	t.Run("DefaultLimits", func(t *testing.T) {
		// Create a source fact and a linked fact
		facts := []*Fact{
			{
				System:    "slurm",
				SystemKey: "default-node-001",
				Properties: []Property{
					{Type: "serial", Value: "DEFAULT-SERIAL"},
					{Type: "hostname", Value: "default-hostname"},
				},
			},
			{
				System:    "gcp",
				SystemKey: "default-instance-123",
				Properties: []Property{
					{Type: "hostname", Value: "default-hostname"},
				},
			},
		}

		_, err := g.Insert(ctx, facts)
		if err != nil {
			t.Fatalf("Insert failed: %v", err)
		}

		// Query without specifying limits (should use defaults: 1k facts, 100 periods)
		allowedTypes := []string{"hostname"}
		periods, stats, err := g.QueryLinkedHistory(
			ctx,
			"serial",
			"DEFAULT-SERIAL",
			allowedTypes,
		)
		if err != nil {
			t.Fatalf("QueryLinkedHistory failed: %v", err)
		}

		if periods == nil {
			t.Fatal("expected periods to be non-nil")
		}

		if stats.LimitReached {
			t.Error("expected LimitReached to be false with small dataset")
		}

		if len(periods) == 0 {
			t.Error("expected at least one period")
		}
	})
}
