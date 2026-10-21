// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurm

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// testNode represents a test slurm node for our tests
type testNode struct {
	ClusterID       string
	NodeID          string
	ScontrolState   []string
	Reason          string
	Stale           bool
	ReasonChangedAt time.Time
	Partitions      []string
	Reservations    []testReservation
	LastBusyAt      time.Time
}

func defaultRackNamingConfig() RackNamingConfig {
	return RackNamingConfig{
		NodeIDPattern:       "(nvl72\\d+)-T(\\d+)",
		RackNameMatchGroup:  1,
		NodeIndexMatchGroup: 2,
		NodesPerRack:        18,
	}
}

func contextWithRackNamingConfig(ctx context.Context, tenantUUID uuid.UUID, cfg RackNamingConfig) context.Context {
	pc := &tenant.ParsedConfig{
		Modules: map[string]any{
			"slurm": map[string]any{
				"rack_naming_pattern": map[string]any{
					"node_id_pattern":        cfg.NodeIDPattern,
					"rack_name_match_group":  cfg.RackNameMatchGroup,
					"node_index_match_group": cfg.NodeIndexMatchGroup,
					"nodes_per_rack":         cfg.NodesPerRack,
				},
			},
		},
	}
	ctx = tenantcontext.WithTenantUUIDInContext(ctx, tenantUUID.String())
	return tenant.NewContext(ctx, &tenant.TenantContext{
		SelectedTenants: []uuid.UUID{tenantUUID},
		TenantInfos: map[uuid.UUID]*tenant.TenantInfo{
			tenantUUID: {ParsedConfig: pc},
		},
	})
}

func contextWithBreakfixPolicies(ctx context.Context, tenantUUID uuid.UUID, cfg BreakfixPoliciesConfig) context.Context {
	parsedConfig := &tenant.ParsedConfig{
		Modules: map[string]any{
			"slurm": map[string]any{
				"breakfix_policies": map[string]any{
					"breakfix_reservation":        cfg.BreakfixReservation,
					"allowed_ingest_reservations": cfg.AllowedIngestReservations,
				},
			},
		},
	}
	ctx = tenantcontext.WithTenantUUIDInContext(ctx, tenantUUID.String())
	return tenant.NewContext(ctx, &tenant.TenantContext{
		SelectedTenants: []uuid.UUID{tenantUUID},
		TenantInfos: map[uuid.UUID]*tenant.TenantInfo{
			tenantUUID: {ParsedConfig: parsedConfig},
		},
	})
}

func TestSlurmRacksEndpointRendersConfigurationErrorWithoutTimestamp(t *testing.T) {
	ui := newSlurmUI(&slurmActivities{})
	req := httptest.NewRequest(http.MethodGet, "/slurm/racks", nil)
	rec := httptest.NewRecorder()

	ui.slurmRacksEndpoint(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Configuration Required") {
		t.Errorf("response missing configuration error; body=%s", body)
	}
	for _, want := range []string{
		`[modules.slurm.rack_naming_pattern]
node_id_pattern = "(nvl72\\d+)-T(\\d+)"
rack_name_match_group = 1
domain_name_match_group = 0
node_index_match_group = 2
nodes_per_rack = 18`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("response missing example configuration value %q; body=%s", want, body)
		}
	}
	if strings.Contains(body, "Last updated:") {
		t.Errorf("configuration error response unexpectedly contains a timestamp; body=%s", body)
	}
}

func TestBreakfixPoliciesFromContext(t *testing.T) {
	want := BreakfixPoliciesConfig{
		BreakfixReservation:       "breakfix",
		AllowedIngestReservations: []string{"ingest-a", "ingest-b"},
	}
	ctx := contextWithBreakfixPolicies(t.Context(), tenant.DefaultTenantUUID, want)

	got, err := breakfixPoliciesFromContext(ctx)
	if err != nil {
		t.Fatalf("breakfixPoliciesFromContext() error = %v", err)
	}
	if got.BreakfixReservation != want.BreakfixReservation {
		t.Errorf("BreakfixReservation = %q, want %q", got.BreakfixReservation, want.BreakfixReservation)
	}
	if !slices.Equal(got.AllowedIngestReservations, want.AllowedIngestReservations) {
		t.Errorf("AllowedIngestReservations = %v, want %v", got.AllowedIngestReservations, want.AllowedIngestReservations)
	}
}

func TestSlurmOverviewBreakfixReservationPolicyCard(t *testing.T) {
	tests := []struct {
		name         string
		policies     BreakfixPoliciesConfig
		wantCard     bool
		wantContents []string
	}{
		{
			name:     "hidden without policy",
			policies: BreakfixPoliciesConfig{},
			wantCard: false,
		},
		{
			name: "shows configured policy",
			policies: BreakfixPoliciesConfig{
				BreakfixReservation:       "breakfix",
				AllowedIngestReservations: []string{"ingest-a", "ingest-b"},
			},
			wantCard:     true,
			wantContents: []string{"Breakfix Policies", "Breakfix Reservation", "Allowed Reservations", "breakfix", "ingest-a", "ingest-b"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rendered, err := htmlutil.RenderTemplateBytes(t.Context(), templateFS, "templates/slurm_overview.html", htmlutil.MapPage{
				"Title":              "Slurm Overview",
				"LastUpdated":        time.Now(),
				"ActiveReservations": []string{},
				"Partitions":         []string{},
				"BreakfixPolicies":   tt.policies,
			})
			if err != nil {
				t.Fatalf("render template: %v", err)
			}

			body := string(rendered)
			hasCard := strings.Contains(body, "Breakfix Policies")
			if hasCard != tt.wantCard {
				t.Fatalf("policy card presence = %t, want %t", hasCard, tt.wantCard)
			}
			for _, want := range tt.wantContents {
				if !strings.Contains(body, want) {
					t.Errorf("policy card missing %q", want)
				}
			}
		})
	}
}

// testReservation represents a test reservation for our tests
type testReservation struct {
	ClusterID string
	Name      string
	StartTime time.Time
	EndTime   time.Time
}

// insertTestData inserts the test data into the database
func insertTestData(t *testing.T, pool *pgxpool.Pool, nodes []testNode) {
	ctx := context.Background()

	// Insert nodes
	for _, node := range nodes {
		// Insert node
		_, err := pool.Exec(ctx, `
			INSERT INTO slurm_nodes (cluster_id, node_id, scontrol_state, reason, stale, reason_changed_at, last_busy_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
		`, node.ClusterID, node.NodeID, node.ScontrolState, node.Reason, node.Stale, node.ReasonChangedAt, node.LastBusyAt)
		if err != nil {
			t.Fatalf("Failed to insert test node: %v", err)
		}

		// Insert partitions
		for _, partition := range node.Partitions {
			// Insert partition if it doesn't exist
			_, err = pool.Exec(ctx, `
				INSERT INTO slurm_partitions (cluster_id, name)
				VALUES ($1, $2)
				ON CONFLICT (tenant_uuid, cluster_id, name) DO NOTHING
			`, node.ClusterID, partition)
			if err != nil {
				t.Fatalf("Failed to insert partition: %v", err)
			}

			// Link node to partition
			_, err = pool.Exec(ctx, `
				INSERT INTO slurm_nodes_partitions (cluster_id, node_id, partition_name)
				VALUES ($1, $2, $3)
			`, node.ClusterID, node.NodeID, partition)
			if err != nil {
				t.Fatalf("Failed to link node to partition: %v", err)
			}
		}

		// Insert reservations
		for _, reservation := range node.Reservations {
			// Insert reservation if it doesn't exist
			// Use reservation's cluster_id if set, otherwise use node's cluster_id
			clusterID := reservation.ClusterID
			if clusterID == "" {
				clusterID = node.ClusterID
			}
			_, err = pool.Exec(ctx, `
				INSERT INTO slurm_reservations (cluster_id, name, start_time, end_time)
				VALUES ($1, $2, $3, $4)
				ON CONFLICT (tenant_uuid, cluster_id, name) DO NOTHING
			`, clusterID, reservation.Name, reservation.StartTime, reservation.EndTime)
			if err != nil {
				t.Fatalf("Failed to insert reservation: %v", err)
			}

			// Link node to reservation
			_, err = pool.Exec(ctx, `
				INSERT INTO slurm_nodes_reservations (cluster_id, node_id, reservation_name)
				VALUES ($1, $2, $3)
			`, node.ClusterID, node.NodeID, reservation.Name)
			if err != nil {
				t.Fatalf("Failed to link node to reservation: %v", err)
			}
		}
	}
}

// generateTestData generates test data for our tests
func generateTestData() []testNode {
	now := time.Now()

	return []testNode{
		{
			ClusterID:       "cluster1",
			NodeID:          "node-001",
			ScontrolState:   []string{"IDLE"},
			Reason:          "",
			Stale:           false,
			ReasonChangedAt: now.Add(-24 * time.Hour),
			LastBusyAt:      now.Add(-24*time.Hour - time.Minute),
			Partitions:      []string{"compute", "gpu"},
			Reservations: []testReservation{
				{
					Name:      "maintenance-001",
					StartTime: now.Add(-1 * time.Hour),
					EndTime:   now.Add(5 * time.Hour),
				},
			},
		},
		{
			ClusterID:       "cluster1",
			NodeID:          "node-002",
			ScontrolState:   []string{"ALLOCATED"},
			Reason:          "",
			Stale:           false,
			ReasonChangedAt: now.Add(-12 * time.Hour),
			LastBusyAt:      now.Add(-12*time.Hour - time.Minute),
			Partitions:      []string{"compute"},
			Reservations:    []testReservation{},
		},
		{
			ClusterID:       "cluster1",
			NodeID:          "node-003",
			ScontrolState:   []string{"DOWN"},
			Reason:          "Hardware failure",
			Stale:           false,
			ReasonChangedAt: now.Add(-2 * time.Hour),
			LastBusyAt:      now.Add(-2*time.Hour - time.Minute),
			Partitions:      []string{"compute", "gpu", "high-mem"},
			Reservations:    []testReservation{},
		},
		{
			ClusterID:       "cluster1",
			NodeID:          "node-004",
			ScontrolState:   []string{"DRAINING"},
			Reason:          "Scheduled maintenance",
			Stale:           false,
			ReasonChangedAt: now.Add(-1 * time.Hour),
			LastBusyAt:      now.Add(-1*time.Hour - time.Minute),
			Partitions:      []string{"compute"},
			Reservations: []testReservation{
				{
					Name:      "maintenance-002",
					StartTime: now.Add(-30 * time.Minute),
					EndTime:   now.Add(3 * time.Hour),
				},
			},
		},
		{
			ClusterID:       "cluster1",
			NodeID:          "node-005",
			ScontrolState:   []string{"DRAINED"},
			Reason:          "OS update",
			Stale:           false,
			ReasonChangedAt: now.Add(-3 * time.Hour),
			LastBusyAt:      now.Add(-3*time.Hour - time.Minute),
			Partitions:      []string{"compute", "high-mem"},
			Reservations:    []testReservation{},
		},
		{
			ClusterID:       "cluster2",
			NodeID:          "gpu-node-001",
			ScontrolState:   []string{"IDLE"},
			Reason:          "",
			Stale:           false,
			ReasonChangedAt: now.Add(-5 * time.Hour),
			LastBusyAt:      now.Add(-5*time.Hour - time.Minute),
			Partitions:      []string{"gpu"},
			Reservations:    []testReservation{},
		},
		{
			ClusterID:       "cluster2",
			NodeID:          "gpu-node-002",
			ScontrolState:   []string{"MIXED"},
			Reason:          "",
			Stale:           false,
			ReasonChangedAt: now.Add(-6 * time.Hour),
			LastBusyAt:      now.Add(-6*time.Hour - time.Minute),
			Partitions:      []string{"gpu", "high-mem"},
			Reservations: []testReservation{
				{
					Name:      "training-001",
					StartTime: now.Add(-2 * time.Hour),
					EndTime:   now.Add(10 * time.Hour),
				},
			},
		},
		{
			ClusterID:       "cluster2",
			NodeID:          "stale-node-001",
			ScontrolState:   []string{"UNKNOWN"},
			Reason:          "Node not reporting",
			Stale:           true,
			ReasonChangedAt: now.Add(-48 * time.Hour),
			LastBusyAt:      now.Add(-48*time.Hour - time.Minute),
			Partitions:      []string{"compute"},
			Reservations:    []testReservation{},
		},
		{
			ClusterID:       "cluster1",
			NodeID:          "downnotresp001",
			ScontrolState:   []string{"DOWN", "NOT_RESPONDING"},
			Reason:          "Lost heartbeat",
			Stale:           false,
			ReasonChangedAt: now.Add(-4 * time.Hour),
			LastBusyAt:      now.Add(-4*time.Hour - time.Minute),
			Partitions:      []string{"compute"},
			Reservations:    []testReservation{},
		},
	}
}

// mockSlurmActivities creates a mock slurm activities for testing
// We'll use a special provider that doesn't depend on slurmActivities
type mockTableProvider struct {
	pool *pgxpool.Pool
}

// GetData implements the htmlutil.DataProvider interface
func (p *mockTableProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	// Setup query parameters
	queryArgs := make([]interface{}, 0)
	whereConditions := []string{}
	argPosition := 1

	// Apply filters from the request to our args
	if clusterIDFilter, ok := req.Filters["cluster_id"]; ok && clusterIDFilter != "" {
		whereConditions = append(whereConditions, "n.cluster_id ILIKE $"+strconv.Itoa(argPosition))
		queryArgs = append(queryArgs, "%"+clusterIDFilter+"%")
		argPosition++
	}

	if nodeFilter, ok := req.Filters["node_id"]; ok && nodeFilter != "" {
		whereConditions = append(whereConditions, "n.node_id ILIKE $"+strconv.Itoa(argPosition))
		queryArgs = append(queryArgs, "%"+nodeFilter+"%")
		argPosition++
	}

	if stateFilter, ok := req.Filters["state"]; ok && stateFilter != "" {
		whereConditions = append(whereConditions, "array_to_string(n.scontrol_state, ',') ILIKE $"+strconv.Itoa(argPosition))
		queryArgs = append(queryArgs, "%"+stateFilter+"%")
		argPosition++
	}

	if reasonFilter, ok := req.Filters["reason"]; ok && reasonFilter != "" {
		whereConditions = append(whereConditions, "n.reason ILIKE $"+strconv.Itoa(argPosition))
		queryArgs = append(queryArgs, "%"+reasonFilter+"%")
		argPosition++
	}

	if partitionFilter, ok := req.Filters["partitions"]; ok && partitionFilter != "" {
		whereConditions = append(whereConditions, "EXISTS (SELECT 1 FROM slurm_nodes_partitions np WHERE np.node_id = n.node_id AND np.cluster_id = n.cluster_id AND np.partition_name ILIKE $"+strconv.Itoa(argPosition)+")")
		queryArgs = append(queryArgs, "%"+partitionFilter+"%")
		argPosition++
	}

	if reservationFilter, ok := req.Filters["reservations"]; ok && reservationFilter != "" {
		whereConditions = append(whereConditions, `
			EXISTS (
				SELECT 1 
				FROM slurm_nodes_reservations nr 
				JOIN slurm_reservations r ON nr.reservation_name = r.name
				WHERE nr.node_id = n.node_id 
				  AND nr.cluster_id = n.cluster_id
				  AND nr.reservation_name ILIKE $`+strconv.Itoa(argPosition)+`
				  AND now() >= r.start_time AND now() < r.end_time
			)`)
		queryArgs = append(queryArgs, "%"+reservationFilter+"%")
		argPosition++
	}

	// Build the WHERE clause
	whereClause := ""
	if len(whereConditions) > 0 {
		whereClause = "WHERE " + whereConditions[0]
		for i := 1; i < len(whereConditions); i++ {
			whereClause += " AND " + whereConditions[i]
		}
	}

	// First get total count with filters
	countQuery := `
		SELECT COUNT(*) 
		FROM slurm_nodes n
		` + whereClause

	var totalCount int
	if p.pool == nil {
		return htmlutil.TableData{}, fmt.Errorf("database pool is nil")
	}

	err := p.pool.QueryRow(ctx, countQuery, queryArgs...).Scan(&totalCount)
	if err != nil {
		return htmlutil.TableData{}, fmt.Errorf("failed to get total count: %w", err)
	}

	// Calculate offset
	offset := (req.Page - 1) * req.PageSize

	// Add pagination arguments
	queryArgs = append(queryArgs, req.PageSize, offset)

	// Query nodes with pagination and filters
	query := `
		WITH active_node_reservations AS (
			SELECT nr.cluster_id, nr.node_id, array_agg(nr.reservation_name) as active_reservations
			FROM slurm_nodes_reservations nr
			JOIN slurm_reservations r ON nr.reservation_name = r.name AND nr.cluster_id = r.cluster_id
			WHERE now() >= r.start_time AND now() < r.end_time
			GROUP BY nr.cluster_id, nr.node_id
		),
		node_partitions AS (
			SELECT cluster_id, node_id, array_agg(partition_name) as partitions
			FROM slurm_nodes_partitions
			GROUP BY cluster_id, node_id
		)
		SELECT 
			n.cluster_id,
			n.node_id,
			n.scontrol_state,
			n.reason,
			n.reason_changed_at,
			n.last_busy_at,
			n.stale,
			COALESCE(np.partitions, ARRAY[]::text[]) as partitions,
			COALESCE(anr.active_reservations, ARRAY[]::text[]) as active_reservations
		FROM 
			slurm_nodes n
			LEFT JOIN node_partitions np ON n.cluster_id = np.cluster_id AND n.node_id = np.node_id
			LEFT JOIN active_node_reservations anr ON n.cluster_id = anr.cluster_id AND n.node_id = anr.node_id
		` + whereClause + `
		ORDER BY n.cluster_id, n.node_id
		LIMIT $` + strconv.Itoa(len(queryArgs)-1) + ` OFFSET $` + strconv.Itoa(len(queryArgs))

	rows, err := p.pool.Query(ctx, query, queryArgs...)
	if err != nil {
		return htmlutil.TableData{}, fmt.Errorf("failed to query nodes: %w", err)
	}
	defer rows.Close()

	// Collect the results
	tableRows := []any{}
	for rows.Next() {
		var (
			clusterID          string
			nodeID             string
			scontrolState      []string
			reason             string
			reasonChangedAt    time.Time
			lastBusyAt         time.Time
			stale              bool
			partitions         []string
			activeReservations []string
		)

		err := rows.Scan(
			&clusterID,
			&nodeID,
			&scontrolState,
			&reason,
			&reasonChangedAt,
			&lastBusyAt,
			&stale,
			&partitions,
			&activeReservations,
		)
		if err != nil {
			return htmlutil.TableData{}, fmt.Errorf("failed to scan row: %w", err)
		}

		// Format partitions and reservations as comma-separated strings for the UI
		partitionsStr := strings.Join(partitions, ", ")
		reservationsStr := strings.Join(activeReservations, ", ")

		// Format the data for the table
		rowData := map[string]any{
			"cluster_id":   clusterID,
			"node_id":      nodeID,
			"state":        scontrolState,
			"reason":       reason,
			"partitions":   partitionsStr,
			"reservations": reservationsStr,
			"stale":        stale,
		}

		tableRows = append(tableRows, rowData)
	}

	if err := rows.Err(); err != nil {
		return htmlutil.TableData{}, fmt.Errorf("error iterating rows: %w", err)
	}

	return htmlutil.TableData{
		TotalItems: totalCount,
		Rows:       tableRows,
	}, nil
}

// TestSlurmNodeTableProvider_GetData tests the slurmNodeTableProvider.GetData method
func TestSlurmNodeTableProvider_GetData(t *testing.T) {
	ctx := context.Background()

	// Setup test database
	pool := dbtest.NewMaestroTestDB(t)

	// Insert test data
	testData := generateTestData()
	insertTestData(t, pool, testData)

	// Create the provider directly with our mock implementation
	provider := &mockTableProvider{pool: pool}

	// Helper function to validate node rows
	validateRows := func(t *testing.T, rows []any, expected int) {
		if len(rows) != expected {
			t.Errorf("Expected %d rows, got %d", expected, len(rows))
		}

		for _, row := range rows {
			dataMap, ok := row.(map[string]any)
			if !ok {
				t.Errorf("Expected row to be map[string]any, got %T", row)
				continue
			}

			// Check that required fields exist
			requiredFields := []string{"cluster_id", "node_id", "state", "reason", "partitions", "reservations"}
			for _, field := range requiredFields {
				if _, ok := dataMap[field]; !ok {
					t.Errorf("Required field %s missing from row", field)
				}
			}
		}
	}

	// Define test cases
	tests := []struct {
		name     string
		request  htmlutil.TableRequest
		wantRows int
	}{
		{
			name: "default pagination",
			request: htmlutil.TableRequest{
				Page:     1,
				PageSize: 10,
			},
			wantRows: 9, // All test nodes
		},
		{
			name: "filter by cluster_id",
			request: htmlutil.TableRequest{
				Page:     1,
				PageSize: 10,
				Filters:  map[string]string{"cluster_id": "cluster1"},
			},
			wantRows: 6, // Only cluster1 nodes
		},
		{
			name: "filter by node_id",
			request: htmlutil.TableRequest{
				Page:     1,
				PageSize: 10,
				Filters:  map[string]string{"node_id": "gpu"},
			},
			wantRows: 2, // Only GPU nodes
		},
		{
			name: "filter by state",
			request: htmlutil.TableRequest{
				Page:     1,
				PageSize: 10,
				Filters:  map[string]string{"state": "DOWN"},
			},
			wantRows: 2, // Only DOWN nodes
		},
		{
			name: "filter by reason",
			request: htmlutil.TableRequest{
				Page:     1,
				PageSize: 10,
				Filters:  map[string]string{"reason": "maintenance"},
			},
			wantRows: 1, // Only nodes with maintenance reason
		},
		{
			name: "filter by partition",
			request: htmlutil.TableRequest{
				Page:     1,
				PageSize: 10,
				Filters:  map[string]string{"partitions": "high-mem"},
			},
			wantRows: 3, // Only nodes in high-mem partition
		},
		{
			name: "filter by reservation",
			request: htmlutil.TableRequest{
				Page:     1,
				PageSize: 10,
				Filters:  map[string]string{"reservations": "training"},
			},
			wantRows: 1, // Only nodes with training reservation
		},
		{
			name: "pagination - first page",
			request: htmlutil.TableRequest{
				Page:     1,
				PageSize: 3,
			},
			wantRows: 3, // First 3 nodes
		},
		{
			name: "pagination - second page",
			request: htmlutil.TableRequest{
				Page:     2,
				PageSize: 3,
			},
			wantRows: 3, // Next 3 nodes
		},
		{
			name: "pagination - last page",
			request: htmlutil.TableRequest{
				Page:     3,
				PageSize: 3,
			},
			wantRows: 3, // Last 3 nodes
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Get the data from the provider
			result, err := provider.GetData(ctx, tt.request)
			if err != nil {
				t.Fatalf("GetData() error = %v", err)
			}

			// Validate the total count - this depends on the filters
			if tt.request.Filters == nil && result.TotalItems != len(testData) {
				t.Errorf("Expected TotalItems = %d, got %d", len(testData), result.TotalItems)
			}

			// Validate the rows
			validateRows(t, result.Rows, tt.wantRows)
		})
	}
}

// TestSlurmNodeTableProvider_EmptyResults tests the behavior with an empty table
func TestSlurmNodeTableProvider_EmptyResults(t *testing.T) {
	ctx := context.Background()

	// Setup test database
	pool := dbtest.NewMaestroTestDB(t)

	// No test data inserted - table is empty

	// Create the provider
	provider := &mockTableProvider{pool: pool}

	// Get the data from the provider
	result, err := provider.GetData(ctx, htmlutil.TableRequest{
		Page:     1,
		PageSize: 10,
	})
	if err != nil {
		t.Fatalf("GetData() error = %v", err)
	}

	if result.TotalItems != 0 {
		t.Errorf("Expected empty result to have TotalItems = 0, got %d", result.TotalItems)
	}

	if len(result.Rows) != 0 {
		t.Errorf("Expected empty result to have 0 rows, got %d", len(result.Rows))
	}
}

// TestSlurmNodeTableProvider_ErrorHandling tests error handling
func TestSlurmNodeTableProvider_ErrorHandling(t *testing.T) {
	ctx := context.Background()

	// Setup test database
	pool := dbtest.NewMaestroTestDB(t)

	// Insert test data
	testData := generateTestData()
	insertTestData(t, pool, testData)

	// Create the provider with a nil pool to simulate errors
	provider := &mockTableProvider{pool: nil}

	// This should cause an error because the pool is nil
	_, err := provider.GetData(ctx, htmlutil.TableRequest{
		Page:     1,
		PageSize: 10,
	})

	// Expect an error
	if err == nil {
		t.Error("Expected error when using nil pool, got nil")
	}
}

func TestSlurmPopulateDB(t *testing.T) {
	ctx := context.Background()

	// Setup test database
	pool := dbtest.NewMaestroTestDB(t)

	// Create the provider
	provider := &mockTableProvider{pool: pool}

	nodeCount := 10
	_, err := PrepopulateDB(ctx, pool, nodeCount, 5, 5, false, false, false)
	if err != nil {
		t.Fatalf("failed to populate test slurm data: %v", err)
	}

	result, err := provider.GetData(ctx, htmlutil.TableRequest{
		Page:     1,
		PageSize: 100,
	})
	if err != nil {
		t.Fatalf("failed to get test slurm data: %v", err)
	}

	if result.TotalItems != nodeCount {
		t.Errorf("Expected TotalItems = %d, got %d", nodeCount, result.TotalItems)
	}
}

// TestSlurmPopulateDBWithNVL72Racks tests PrepopulateDB with NVL72 rack topology
func TestSlurmPopulateDBWithNVL72Racks(t *testing.T) {
	ctx := context.Background()

	// Setup test database
	pool := dbtest.NewMaestroTestDB(t)

	// Test with 40 nodes (2 full racks + 4 nodes in partial rack)
	nodeCount := 40
	createdCount, err := PrepopulateDB(ctx, pool, nodeCount, 5, 5, true, false, false)
	if err != nil {
		t.Fatalf("failed to populate test slurm data with NVL72 racks: %v", err)
	}

	if createdCount != nodeCount {
		t.Errorf("Expected %d nodes to be created, got %d", nodeCount, createdCount)
	}

	// Verify correct number of nodes were inserted
	var actualNodeCount int
	err = pool.QueryRow(ctx, "SELECT COUNT(*) FROM slurm_nodes").Scan(&actualNodeCount)
	if err != nil {
		t.Fatalf("failed to count nodes: %v", err)
	}

	if actualNodeCount != nodeCount {
		t.Errorf("Expected %d nodes in database, got %d", nodeCount, actualNodeCount)
	}

	// Verify topology blocks were created (40 nodes = 3 racks: 18 + 18 + 4)
	expectedBlocks := 3
	var actualBlockCount int
	err = pool.QueryRow(ctx, "SELECT COUNT(*) FROM slurm_topology_blocks WHERE cluster_id = $1", "cluster01").Scan(&actualBlockCount)
	if err != nil {
		t.Fatalf("failed to count topology blocks: %v", err)
	}

	if actualBlockCount != expectedBlocks {
		t.Errorf("Expected %d topology blocks, got %d", expectedBlocks, actualBlockCount)
	}
}

// TestSlurmPopulateDBWithSyncToNodeRegistry tests PrepopulateDB with sync to NodeRegistry DB
func TestSlurmPopulateDBWithSyncToNodeRegistry(t *testing.T) {
	const tenantUUID = "11111111-1111-1111-1111-111111111111"
	ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), tenantUUID)
	pool := dbtest.NewMaestroTestDB(t)

	nodeCount := 40
	createdCount, err := PrepopulateDB(ctx, pool, nodeCount, 5, 5, true, true, false)
	if err != nil {
		t.Fatalf("failed to populate test slurm data with sync to NodeRegistry DB: %v", err)
	}

	if createdCount != nodeCount {
		t.Errorf("Expected %d nodes to be created, got %d", nodeCount, createdCount)
	}

	var actualNodeCount int
	err = pool.QueryRow(ctx, "SELECT COUNT(*) FROM datacenter_nodes").Scan(&actualNodeCount)
	if err != nil {
		t.Fatalf("failed to count nodes: %v", err)
	}

	if actualNodeCount != nodeCount {
		t.Errorf("Expected %d nodes in NodeRegistry DB, got %d", nodeCount, actualNodeCount)
	}

	var tenantNodeCount int
	err = pool.QueryRow(ctx, "SELECT COUNT(*) FROM datacenter_nodes WHERE tenant_uuid = $1", tenantUUID).Scan(&tenantNodeCount)
	if err != nil {
		t.Fatalf("failed to count tenant nodes: %v", err)
	}
	if tenantNodeCount != nodeCount {
		t.Errorf("Expected %d tenant nodes in NodeRegistry DB, got %d", nodeCount, tenantNodeCount)
	}

	var actualIdentifierCount int
	err = pool.QueryRow(ctx, "SELECT COUNT(*) FROM datacenter_node_identifiers").Scan(&actualIdentifierCount)
	if err != nil {
		t.Fatalf("failed to count node identifiers: %v", err)
	}
	if actualIdentifierCount != nodeCount {
		t.Errorf("Expected %d node identifiers in NodeRegistry DB, got %d", nodeCount, actualIdentifierCount)
	}

	var tenantIdentifierCount int
	err = pool.QueryRow(ctx, "SELECT COUNT(*) FROM datacenter_node_identifiers WHERE tenant_uuid = $1", tenantUUID).Scan(&tenantIdentifierCount)
	if err != nil {
		t.Fatalf("failed to count tenant node identifiers: %v", err)
	}
	if tenantIdentifierCount != nodeCount {
		t.Errorf("Expected %d tenant node identifiers in NodeRegistry DB, got %d", nodeCount, tenantIdentifierCount)
	}
}

// TestGetDrainReasonData tests the getDrainReasonData function
func TestGetDrainReasonData(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)

	// Setup test data
	now := time.Now()
	testData := []testNode{
		{
			ClusterID:       "cluster1",
			NodeID:          "node001",
			ScontrolState:   []string{"DRAIN"},
			Reason:          "Hardware failure - CPU overheating",
			Stale:           false,
			ReasonChangedAt: now.Add(-24 * time.Hour),
			LastBusyAt:      now.Add(-24*time.Hour - time.Minute),
			Partitions:      []string{"compute"},
			Reservations:    []testReservation{},
		},
		{
			ClusterID:       "cluster1",
			NodeID:          "node002",
			ScontrolState:   []string{"DRAIN"},
			Reason:          "Hardware failure - CPU overheating",
			Stale:           false,
			ReasonChangedAt: now.Add(-48 * time.Hour),
			LastBusyAt:      now.Add(-48*time.Hour - time.Minute),
			Partitions:      []string{"compute"},
			Reservations:    []testReservation{},
		},
		{
			ClusterID:       "cluster1",
			NodeID:          "node003",
			ScontrolState:   []string{"DOWN"},
			Reason:          "Network connectivity lost",
			Stale:           false,
			ReasonChangedAt: now.Add(-2 * time.Hour),
			LastBusyAt:      now.Add(-2*time.Hour - time.Minute),
			Partitions:      []string{"compute"},
			Reservations:    []testReservation{},
		},
		{
			ClusterID:       "cluster1",
			NodeID:          "node004",
			ScontrolState:   []string{"DRAIN"},
			Reason:          "Scheduled maintenance",
			Stale:           false,
			ReasonChangedAt: now.Add(-30 * time.Minute),
			LastBusyAt:      now.Add(-30*time.Minute - time.Minute),
			Partitions:      []string{"gpu"},
			Reservations:    []testReservation{},
		},
		{
			ClusterID:       "cluster1",
			NodeID:          "node005",
			ScontrolState:   []string{"IDLE"},
			Reason:          "", // Not drained, should be excluded
			Stale:           false,
			ReasonChangedAt: now.Add(-1 * time.Hour),
			LastBusyAt:      now.Add(-1*time.Hour - time.Minute),
			Partitions:      []string{"compute"},
			Reservations:    []testReservation{},
		},
		{
			ClusterID:       "cluster1",
			NodeID:          "stale001",
			ScontrolState:   []string{"DRAIN"},
			Reason:          "Old reason",
			Stale:           true, // Should be excluded because it's stale
			ReasonChangedAt: now.Add(-72 * time.Hour),
			LastBusyAt:      now.Add(-72*time.Hour - time.Minute),
			Partitions:      []string{"compute"},
			Reservations:    []testReservation{},
		},
		{
			ClusterID:       "cluster1",
			NodeID:          "downnotresp001",
			ScontrolState:   []string{"DOWN", "NOT_RESPONDING"},
			Reason:          "Lost heartbeat",
			Stale:           false,
			ReasonChangedAt: now.Add(-4 * time.Hour),
			LastBusyAt:      now.Add(-4*time.Hour - time.Minute),
			Partitions:      []string{"compute"},
			Reservations:    []testReservation{},
		},
	}

	insertTestData(t, pool, testData)

	// Create UI and test getDrainReasonData
	sa := &slurmActivities{pool: pool}
	ui := &slurmUI{activities: sa}

	drainReasonData, err := ui.getDrainReasonData(ctx)
	if err != nil {
		t.Fatalf("getDrainReasonData() error = %v", err)
	}

	// Verify the results
	if len(drainReasonData) == 0 {
		t.Fatal("Expected some drain reason data, got empty slice")
	}

	// We should have 3 unique reasons (excluding the stale and non-drained nodes):
	// 1. "Hardware failure - CPU overheating" (2 nodes with DRAIN state)
	// 2. "Network connectivity lost" (1 node with DOWN state)
	// 3. "Scheduled maintenance" (1 node with DRAINING state)
	// 4. "Lost heartbeat" (1 node with DOWN and NOT_RESPONDING states)
	expectedReasons := 4
	if len(drainReasonData) != expectedReasons {
		t.Errorf("Expected %d reasons, got %d", expectedReasons, len(drainReasonData))
	}

	// Check specific groups
	foundLostHeartbeat := false
	foundHardwareFailure := false
	foundNetworkIssue := false
	foundScheduledMaintenance := false

	for _, data := range drainReasonData {
		switch data.Reason {
		case "Hardware failure - CPU overheating":
			foundHardwareFailure = true
			if data.NodeCount != 2 {
				t.Errorf("Expected 2 nodes for hardware failure, got %d", data.NodeCount)
			}
			if data.NodeList != "node[001-002]" {
				t.Errorf("Expected node list 'node[001-002]', got '%s'", data.NodeList)
			}
			if len(data.ScontrolState) != 1 || data.ScontrolState[0] != "DRAIN" {
				t.Errorf("Expected state [DRAIN], got %v", data.ScontrolState)
			}
			if data.ClusterID != "cluster1" {
				t.Errorf("Expected cluster_id 'cluster1', got '%s'", data.ClusterID)
			}
			// The oldest drain time should be from node002 (48 hours ago)
			expectedOldest := now.Add(-48 * time.Hour)
			if data.OldestDrainTime.Sub(expectedOldest) > time.Minute {
				t.Errorf("Expected oldest drain time around %v, got %v", expectedOldest, data.OldestDrainTime)
			}

		case "Network connectivity lost":
			foundNetworkIssue = true
			if data.NodeCount != 1 {
				t.Errorf("Expected 1 node for network issue, got %d", data.NodeCount)
			}
			if data.NodeList != "node003" {
				t.Errorf("Expected node list 'node003', got '%s'", data.NodeList)
			}
			if len(data.ScontrolState) != 1 || data.ScontrolState[0] != "DOWN" {
				t.Errorf("Expected state [DOWN], got %v", data.ScontrolState)
			}
			if data.ClusterID != "cluster1" {
				t.Errorf("Expected cluster_id 'cluster1', got '%s'", data.ClusterID)
			}

		case "Scheduled maintenance":
			foundScheduledMaintenance = true
			if data.NodeCount != 1 {
				t.Errorf("Expected 1 node for scheduled maintenance, got %d", data.NodeCount)
			}
			if data.NodeList != "node004" {
				t.Errorf("Expected node list 'node004', got '%s'", data.NodeList)
			}
			if len(data.ScontrolState) != 1 || data.ScontrolState[0] != "DRAIN" {
				t.Errorf("Expected state [DRAIN], got %v", data.ScontrolState)
			}
			if data.ClusterID != "cluster1" {
				t.Errorf("Expected cluster_id 'cluster1', got '%s'", data.ClusterID)
			}
		case "Lost heartbeat":
			foundLostHeartbeat = true
			if data.NodeCount != 1 {
				t.Errorf("Expected 1 node for lost heartbeat, got %d", data.NodeCount)
			}
			if data.NodeList != "downnotresp001" {
				t.Errorf("Expected node list 'downnotresp001', got '%s'", data.NodeList)
			}
			if data.ClusterID != "cluster1" {
				t.Errorf("Expected cluster_id 'cluster1', got '%s'", data.ClusterID)
			}
		}
	}

	if !foundHardwareFailure {
		t.Error("Did not find expected hardware failure reason")
	}
	if !foundNetworkIssue {
		t.Error("Did not find expected network connectivity reason")
	}
	if !foundScheduledMaintenance {
		t.Error("Did not find expected scheduled maintenance reason")
	}
	if !foundLostHeartbeat {
		t.Error("Did not find expected lost heartbeat reason")
	}
}

func TestSlurmUIDirectSQLScopesByTenant(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	syncWriter := &slurmSyncWriter{pool: pool}
	ui := &slurmUI{activities: &slurmActivities{pool: pool}}

	ctxA := tenantcontext.WithTenantUUIDInContext(ctx, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	ctxB := tenantcontext.WithTenantUUIDInContext(ctx, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")

	clusterID := "shared-cluster"
	now := time.Now()

	if err := syncWriter.setSlurmDB(ctxA, SlurmDBRowsContent{
		ClusterID: clusterID,
		NodeRows: []NodeRowContent{
			{
				ClusterID:       clusterID,
				NodeID:          "shared-node",
				ScontrolState:   []string{"DRAIN"},
				Reason:          "tenant-a-drain",
				ReasonChangedAt: now.Add(-2 * time.Hour),
				LastBusyAt:      now.Add(-2*time.Hour - time.Minute),
				Partitions:      []string{"tenant-a-partition"},
				Reservations:    []string{"shared-reservation"},
			},
			{
				ClusterID:       clusterID,
				NodeID:          "tenant-a-node",
				ScontrolState:   []string{"IDLE"},
				ReasonChangedAt: now.Add(-time.Hour),
				LastBusyAt:      now.Add(-time.Hour - time.Minute),
				Partitions:      []string{"tenant-a-partition"},
			},
		},
		ReservationRows: []ReservationRowContent{{
			ClusterID: clusterID,
			Name:      "shared-reservation",
			StartTime: now.Add(-time.Hour),
			EndTime:   now.Add(time.Hour),
		}},
		PartitionRows: []PartitionRowContent{{
			ClusterID: clusterID,
			Name:      "tenant-a-partition",
		}},
	}); err != nil {
		t.Fatalf("tenant A setSlurmDB failed: %v", err)
	}

	if err := syncWriter.setSlurmDB(ctxB, SlurmDBRowsContent{
		ClusterID: clusterID,
		NodeRows: []NodeRowContent{{
			ClusterID:       clusterID,
			NodeID:          "shared-node",
			ScontrolState:   []string{"DOWN"},
			Reason:          "tenant-b-down",
			ReasonChangedAt: now.Add(-3 * time.Hour),
			LastBusyAt:      now.Add(-3*time.Hour - time.Minute),
			Partitions:      []string{"tenant-b-partition"},
			Reservations:    []string{"shared-reservation"},
		}},
		ReservationRows: []ReservationRowContent{{
			ClusterID: clusterID,
			Name:      "shared-reservation",
			StartTime: now.Add(-time.Hour),
			EndTime:   now.Add(time.Hour),
		}},
		PartitionRows: []PartitionRowContent{{
			ClusterID: clusterID,
			Name:      "tenant-b-partition",
		}},
	}); err != nil {
		t.Fatalf("tenant B setSlurmDB failed: %v", err)
	}

	t.Run("drain reasons", func(t *testing.T) {
		drainReasonsA, err := ui.getDrainReasonData(ctxA)
		if err != nil {
			t.Fatalf("tenant A getDrainReasonData failed: %v", err)
		}
		if len(drainReasonsA) != 1 {
			t.Fatalf("expected 1 tenant A drain reason group, got %d: %#v", len(drainReasonsA), drainReasonsA)
		}
		if drainReasonsA[0].Reason != "tenant-a-drain" ||
			drainReasonsA[0].NodeCount != 1 ||
			drainReasonsA[0].NodeList != "shared-node" ||
			!stringSliceEqual(drainReasonsA[0].NodeIDs, []string{"shared-node"}) {
			t.Fatalf("unexpected tenant A drain reason group: %#v", drainReasonsA[0])
		}

		drainReasonsB, err := ui.getDrainReasonData(ctxB)
		if err != nil {
			t.Fatalf("tenant B getDrainReasonData failed: %v", err)
		}
		if len(drainReasonsB) != 1 {
			t.Fatalf("expected 1 tenant B drain reason group, got %d: %#v", len(drainReasonsB), drainReasonsB)
		}
		if drainReasonsB[0].Reason != "tenant-b-down" ||
			drainReasonsB[0].NodeCount != 1 ||
			drainReasonsB[0].NodeList != "shared-node" ||
			!stringSliceEqual(drainReasonsB[0].NodeIDs, []string{"shared-node"}) {
			t.Fatalf("unexpected tenant B drain reason group: %#v", drainReasonsB[0])
		}
	})
}

func TestSlurmUIDomainDataScopesByTenant(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	activities := &slurmActivities{pool: pool}
	provider := &slurmRacksTableProvider{activities: activities}
	ui := &slurmUI{activities: activities}

	ctxA := tenantcontext.WithTenantUUIDInContext(ctx, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	ctxB := tenantcontext.WithTenantUUIDInContext(ctx, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")

	const (
		clusterID = "shared-cluster"
		rackName  = "shared-rack"
	)
	_, err := pool.Exec(ctx, `
		INSERT INTO domains (tenant_uuid, cluster_id, name, state, metadata)
		VALUES
			('aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa', $1, $2, 'draining', '{"owner":"tenant-a"}'::jsonb),
			('bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb', $1, $2, 'healthy', '{"owner":"tenant-b"}'::jsonb)`,
		clusterID, rackName)
	if err != nil {
		t.Fatalf("seed domains: %v", err)
	}

	key := rackKey{clusterID: clusterID, rackName: rackName}
	gotA, err := provider.loadDomainData(ctxA, []rackKey{key})
	if err != nil {
		t.Fatalf("load tenant A domain data: %v", err)
	}
	if gotA[key].State != "draining" {
		t.Fatalf("tenant A state = %q, want draining", gotA[key].State)
	}
	assertDomainMetadataOwner(t, gotA[key].Metadata, "tenant-a")

	gotB, err := provider.loadDomainData(ctxB, []rackKey{key})
	if err != nil {
		t.Fatalf("load tenant B domain data: %v", err)
	}
	if gotB[key].State != "healthy" {
		t.Fatalf("tenant B state = %q, want healthy", gotB[key].State)
	}
	assertDomainMetadataOwner(t, gotB[key].Metadata, "tenant-b")

	req := httptest.NewRequest(http.MethodPost, "/slurm/racks/shared-cluster/shared-rack/metadata", strings.NewReader(`{"owner":"tenant-a-updated"}`))
	req = req.WithContext(ctxA)
	req.SetPathValue("cluster_id", clusterID)
	req.SetPathValue("rack_name", rackName)
	rec := httptest.NewRecorder()

	ui.handleUpdateRackMetadata(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("update rack metadata status = %d, body = %s", rec.Code, rec.Body.String())
	}

	assertDomainOwnerRow(t, ctx, pool, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", clusterID, rackName, "tenant-a-updated")
	assertDomainOwnerRow(t, ctx, pool, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", clusterID, rackName, "tenant-b")
}

func assertDomainMetadataOwner(t *testing.T, raw []byte, want string) {
	t.Helper()

	var got map[string]string
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode domain metadata: %v", err)
	}
	if got["owner"] != want {
		t.Fatalf("metadata owner = %q, want %q", got["owner"], want)
	}
}

func assertDomainOwnerRow(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tenantUUID, clusterID, rackName, want string) {
	t.Helper()

	var got string
	err := pool.QueryRow(ctx, `
		SELECT metadata->>'owner'
		FROM domains
		WHERE tenant_uuid = $1 AND cluster_id = $2 AND name = $3`,
		tenantUUID, clusterID, rackName).Scan(&got)
	if err != nil {
		t.Fatalf("query domain owner row: %v", err)
	}
	if got != want {
		t.Fatalf("domain owner = %q, want %q", got, want)
	}
}

// Helper to check if two string slices have the same elements (order-insensitive)
func stringSliceEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	m := make(map[string]int)
	for _, s := range a {
		m[s]++
	}
	for _, s := range b {
		if m[s] == 0 {
			return false
		}
		m[s]--
	}
	return true
}

func TestAggregateSmallDrainReasonSlices(t *testing.T) {
	now := time.Now().UTC()
	data := []SlurmDrainReasonData{
		{
			ClusterID:        "cluster-1",
			Reason:           "Power issue",
			ScontrolState:    []string{"DOWN"},
			NodeCount:        4,
			NodeIDs:          []string{"node011", "node012", "node013", "node014"},
			NodeList:         "node[011-014]",
			AverageDrainTime: "4h",
			OldestDrainTime:  now.Add(-4 * time.Hour),
			avgDrainSeconds:  4 * 60 * 60,
		},
		{
			ClusterID:        "cluster-1",
			Reason:           "NIC fault",
			ScontrolState:    []string{"DRAIN"},
			NodeCount:        1,
			NodeIDs:          []string{"node001"},
			NodeList:         "node001",
			AverageDrainTime: "2h",
			OldestDrainTime:  now.Add(-2 * time.Hour),
			avgDrainSeconds:  2 * 60 * 60,
		},
		{
			ClusterID:        "cluster-2",
			Reason:           "GPU reset",
			ScontrolState:    []string{"DOWN", "NOT_RESPONDING"},
			NodeCount:        1,
			NodeIDs:          []string{"node003"},
			NodeList:         "node003",
			AverageDrainTime: "8h",
			OldestDrainTime:  now.Add(-8 * time.Hour),
			avgDrainSeconds:  8 * 60 * 60,
		},
		{
			ClusterID:        "cluster-3",
			Reason:           "Unknown",
			ScontrolState:    []string{"DRAIN"},
			NodeCount:        1,
			NodeIDs:          []string{"node007"},
			NodeList:         "node007",
			AverageDrainTime: "1h",
			OldestDrainTime:  now.Add(-1 * time.Hour),
			avgDrainSeconds:  1 * 60 * 60,
		},
		{
			ClusterID:        "cluster-1",
			Reason:           "Storage issue",
			ScontrolState:    []string{"DOWN", "RESERVED"},
			NodeCount:        2,
			NodeIDs:          []string{"node020", "node021"},
			NodeList:         "node[020-021]",
			AverageDrainTime: "3h",
			OldestDrainTime:  now.Add(-3 * time.Hour),
			avgDrainSeconds:  3 * 60 * 60,
		},
	}

	grouped := aggregateSmallDrainReasonSlices(data, 1)
	if len(grouped) != 3 {
		t.Fatalf("expected 3 slices after aggregation, got %d", len(grouped))
	}

	var others *SlurmDrainReasonData
	for i := range grouped {
		if grouped[i].Reason == drainReasonOthersLabel {
			others = &grouped[i]
		}
	}
	if others == nil {
		t.Fatalf("expected %q slice to be present", drainReasonOthersLabel)
	}

	if others.NodeCount != 3 {
		t.Fatalf("expected Others node count to be 3, got %d", others.NodeCount)
	}
	if !stringSliceEqual(others.NodeIDs, []string{"node001", "node003", "node007"}) {
		t.Fatalf("unexpected Others node IDs: %v", others.NodeIDs)
	}
	if others.OldestDrainTime != now.Add(-8*time.Hour) {
		t.Fatalf("unexpected oldest drain time for Others: %v", others.OldestDrainTime)
	}
	if !stringSliceEqual(others.ScontrolState, []string{"DRAIN", "DOWN", "NOT_RESPONDING"}) {
		t.Fatalf("unexpected Others state tags: %v", others.ScontrolState)
	}
	if others.NodeList != "node[001,003,007]" {
		t.Fatalf("unexpected Others node list syntax: %q", others.NodeList)
	}
	if others.AverageDrainTime != "3h 40m" {
		t.Fatalf("unexpected Others average drain time: %q", others.AverageDrainTime)
	}
	if others.NodeListTruncated {
		t.Fatalf("expected Others node list to be untruncated")
	}
	if others.TotalNodeIDs != 3 {
		t.Fatalf("expected 3 total Others node IDs, got %d", others.TotalNodeIDs)
	}

	if grouped[0].Reason != "Power issue" || grouped[1].Reason != "Storage issue" {
		t.Fatalf("unexpected ordering for non-aggregated slices: %q, %q", grouped[0].Reason, grouped[1].Reason)
	}
}

func TestAggregateSmallDrainReasonSlices_CapsOthersNodeIDsForUI(t *testing.T) {
	now := time.Now().UTC()
	data := make([]SlurmDrainReasonData, 0, maxOthersNodeIDsForUI+1)
	for i := 1; i <= maxOthersNodeIDsForUI+1; i++ {
		nodeID := fmt.Sprintf("node%03d", i)
		data = append(data, SlurmDrainReasonData{
			ClusterID:       "cluster-1",
			Reason:          fmt.Sprintf("reason-%03d", i),
			ScontrolState:   []string{"DRAIN"},
			NodeCount:       1,
			NodeIDs:         []string{nodeID},
			NodeList:        nodeID,
			OldestDrainTime: now.Add(-time.Duration(i) * time.Minute),
			avgDrainSeconds: float64(i),
		})
	}

	grouped := aggregateSmallDrainReasonSlices(data, 1)
	if len(grouped) != 1 {
		t.Fatalf("expected only Others slice, got %d slices", len(grouped))
	}

	others := grouped[0]
	if others.Reason != drainReasonOthersLabel {
		t.Fatalf("expected reason %q, got %q", drainReasonOthersLabel, others.Reason)
	}
	if others.NodeCount != maxOthersNodeIDsForUI+1 {
		t.Fatalf("expected full aggregated count %d, got %d", maxOthersNodeIDsForUI+1, others.NodeCount)
	}
	if len(others.NodeIDs) != maxOthersNodeIDsForUI {
		t.Fatalf("expected capped NodeIDs length %d, got %d", maxOthersNodeIDsForUI, len(others.NodeIDs))
	}
	if others.NodeIDs[0] != "node001" || others.NodeIDs[len(others.NodeIDs)-1] != fmt.Sprintf("node%03d", maxOthersNodeIDsForUI) {
		t.Fatalf("unexpected capped NodeIDs range: first=%q last=%q", others.NodeIDs[0], others.NodeIDs[len(others.NodeIDs)-1])
	}
	if !others.NodeListTruncated {
		t.Fatalf("expected capped Others node list to be marked truncated")
	}
	if others.TotalNodeIDs != maxOthersNodeIDsForUI+1 {
		t.Fatalf("expected total NodeIDs %d, got %d", maxOthersNodeIDsForUI+1, others.TotalNodeIDs)
	}
}

// TestSlurmRacksTenantRackNamingConfig verifies rack grouping and the user-visible
// /slurm/racks handler use the selected tenant's ParsedConfig.
func TestSlurmRacksTenantRackNamingConfig(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	tenantA := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	tenantB := uuid.MustParse("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")
	now := time.Now()

	_, err := pool.Exec(ctx, `
		INSERT INTO slurm_nodes (tenant_uuid, cluster_id, node_id, scontrol_state, reason, stale, reason_changed_at, last_busy_at)
		VALUES
			($1, 'cluster1', 'nvl7201-T01', ARRAY['IDLE'], '', false, $3, $3),
			($2, 'cluster02', 'cluster02-gpu-00001', ARRAY['IDLE'], '', false, $3, $3)`,
		tenantA, tenantB, now)
	if err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	provider := &slurmRacksTableProvider{activities: &slurmActivities{pool: pool}}
	ctxA := contextWithRackNamingConfig(ctx, tenantA, defaultRackNamingConfig())
	ctxB := contextWithRackNamingConfig(ctx, tenantB, RackNamingConfig{
		NodeIDPattern:       "(cluster02-gpu)-(\\d+)",
		RackNameMatchGroup:  1,
		NodeIndexMatchGroup: 2,
		NodesPerRack:        18,
	})

	resultA, err := provider.GetData(ctxA, htmlutil.TableRequest{Page: 1, PageSize: 10})
	if err != nil {
		t.Fatalf("tenant A GetData: %v", err)
	}
	if resultA.TotalItems != 1 {
		t.Fatalf("tenant A TotalItems = %d, want 1", resultA.TotalItems)
	}
	rowA, ok := resultA.Rows[0].(map[string]any)
	if !ok {
		t.Fatalf("tenant A row type = %T", resultA.Rows[0])
	}
	if rowA["rack_name"] != "nvl7201" {
		t.Fatalf("tenant A rack_name = %v, want nvl7201", rowA["rack_name"])
	}

	resultB, err := provider.GetData(ctxB, htmlutil.TableRequest{Page: 1, PageSize: 10})
	if err != nil {
		t.Fatalf("tenant B GetData: %v", err)
	}
	if resultB.TotalItems != 1 {
		t.Fatalf("tenant B TotalItems = %d, want 1", resultB.TotalItems)
	}
	rowB, ok := resultB.Rows[0].(map[string]any)
	if !ok {
		t.Fatalf("tenant B row type = %T", resultB.Rows[0])
	}
	if rowB["rack_name"] != "cluster02-gpu" {
		t.Fatalf("tenant B rack_name = %v, want cluster02-gpu", rowB["rack_name"])
	}

	ui := newSlurmUI(&slurmActivities{pool: pool})
	req := httptest.NewRequest(http.MethodGet, "/slurm/racks", nil)
	req = req.WithContext(ctxB)
	rec := httptest.NewRecorder()

	ui.slurmRacksEndpoint(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	if strings.Contains(body, "Configuration Required") {
		t.Fatalf("expected tenant rack config to pass endpoint gate, got configuration error")
	}
	if !strings.Contains(body, "cluster02-gpu") {
		t.Fatalf("expected rendered racks page to contain tenant rack name, body did not contain it")
	}
}

// TestSlurmRacksTableProvider_GetData tests the slurmRacksTableProvider.GetData method
func TestSlurmRacksTableProvider_GetData(t *testing.T) {
	ctx := contextWithRackNamingConfig(context.Background(), tenant.DefaultTenantUUID, defaultRackNamingConfig())
	pool := dbtest.NewMaestroTestDB(t)

	// Create test nodes following nvl72 naming pattern with zero-padded indices
	// Rack 01: nvl7201-T01, nvl7201-T02, nvl7201-T03
	// Rack 02: nvl7202-T01, nvl7202-T02
	now := time.Now()
	testNodes := []testNode{
		{
			ClusterID:       "cluster1",
			NodeID:          "nvl7201-T01",
			ScontrolState:   []string{"IDLE"},
			Reason:          "",
			Stale:           false,
			ReasonChangedAt: now,
			LastBusyAt:      now,
			Partitions:      []string{"compute"},
			Reservations:    []testReservation{},
		},
		{
			ClusterID:       "cluster1",
			NodeID:          "nvl7201-T02",
			ScontrolState:   []string{"ALLOCATED"},
			Reason:          "",
			Stale:           false,
			ReasonChangedAt: now,
			LastBusyAt:      now,
			Partitions:      []string{"compute"},
			Reservations:    []testReservation{},
		},
		{
			ClusterID:       "cluster1",
			NodeID:          "nvl7201-T03",
			ScontrolState:   []string{"DOWN"},
			Reason:          "Hardware failure",
			Stale:           false,
			ReasonChangedAt: now,
			LastBusyAt:      now,
			Partitions:      []string{"compute"},
			Reservations:    []testReservation{},
		},
		{
			ClusterID:       "cluster1",
			NodeID:          "nvl7202-T01",
			ScontrolState:   []string{"MIXED"},
			Reason:          "",
			Stale:           false,
			ReasonChangedAt: now,
			LastBusyAt:      now,
			Partitions:      []string{"compute"},
			Reservations:    []testReservation{},
		},
		{
			ClusterID:       "cluster1",
			NodeID:          "nvl7202-T02",
			ScontrolState:   []string{"ERROR"},
			Reason:          "Job failed",
			Stale:           false,
			ReasonChangedAt: now,
			LastBusyAt:      now,
			Partitions:      []string{"compute"},
			Reservations:    []testReservation{},
		},
	}

	insertTestData(t, pool, testNodes)

	// Create the provider
	sa := &slurmActivities{pool: pool}
	provider := &slurmRacksTableProvider{activities: sa}

	// Test getting data
	result, err := provider.GetData(ctx, htmlutil.TableRequest{
		Page:     1,
		PageSize: 10,
		Filters:  map[string]string{"cluster_id": "cluster1"},
	})
	if err != nil {
		t.Fatalf("GetData() error = %v", err)
	}

	// We should have 2 rows (one per rack)
	if len(result.Rows) != 2 {
		t.Fatalf("Expected 2 rows, got %d", len(result.Rows))
	}

	if result.TotalItems != 2 {
		t.Errorf("Expected TotalItems = 2, got %d", result.TotalItems)
	}

	// Check first rack (rack-01)
	row1, ok := result.Rows[0].(map[string]any)
	if !ok {
		t.Fatalf("Expected row to be map[string]any, got %T", result.Rows[0])
	}

	if row1["cluster_id"] != "cluster1" {
		t.Errorf("Expected cluster_id 'cluster1', got %v", row1["cluster_id"])
	}

	if row1["rack_name"] != "nvl7201" {
		t.Errorf("Expected rack_name 'nvl7201', got %v", row1["rack_name"])
	}

	// Check rack_nodes array
	rackNodes1, ok := row1["rack_nodes"].([]Node)
	if !ok {
		t.Fatalf("Expected rack_nodes to be []Node, got %T", row1["rack_nodes"])
	}
	if len(rackNodes1) != 18 {
		t.Fatalf("Expected 18 nodes in rack_nodes, got %d", len(rackNodes1))
	}

	// Check node at index 0 (nvl7201-T01)
	if rackNodes1[0].NodeID != "nvl7201-T01" {
		t.Errorf("Expected node[0] NodeID 'nvl7201-T01', got %v", rackNodes1[0].NodeID)
	}
	if len(rackNodes1[0].ScontrolState) != 1 || rackNodes1[0].ScontrolState[0] != "IDLE" {
		t.Errorf("Expected node[0] State ['IDLE'], got %v", rackNodes1[0].ScontrolState)
	}
	if len(rackNodes1[0].Partitions) != 1 || rackNodes1[0].Partitions[0] != "compute" {
		t.Errorf("Expected node[0] Partitions ['compute'], got %v", rackNodes1[0].Partitions)
	}

	// Check node at index 1 (nvl7201-T02)
	if rackNodes1[1].NodeID != "nvl7201-T02" {
		t.Errorf("Expected node[1] NodeID 'nvl7201-T02', got %v", rackNodes1[1].NodeID)
	}
	if len(rackNodes1[1].ScontrolState) != 1 || rackNodes1[1].ScontrolState[0] != "ALLOCATED" {
		t.Errorf("Expected node[1] State ['ALLOCATED'], got %v", rackNodes1[1].ScontrolState)
	}

	// Check node at index 2 (nvl7201-T03)
	if rackNodes1[2].NodeID != "nvl7201-T03" {
		t.Errorf("Expected node[2] NodeID 'nvl7201-T03', got %v", rackNodes1[2].NodeID)
	}
	if len(rackNodes1[2].ScontrolState) != 1 || rackNodes1[2].ScontrolState[0] != "DOWN" {
		t.Errorf("Expected node[2] State ['DOWN'], got %v", rackNodes1[2].ScontrolState)
	}

	// Check node at index 3 should be empty (no node at T04)
	if rackNodes1[3].NodeID != "" {
		t.Errorf("Expected node[3] to be empty, got NodeID %v", rackNodes1[3].NodeID)
	}

	// Check rack_reservations
	rackReservations1, ok := row1["rack_reservations"].(map[string][]string)
	if !ok {
		t.Fatalf("Expected rack_reservations to be map[string][]string, got %T", row1["rack_reservations"])
	}
	// All nodes have no reservations, so "no reservation" count should be 3 real nodes
	if len(rackReservations1[""]) != 3 {
		t.Errorf("Expected 3 nodes without reservations, got %d", len(rackReservations1[""]))
	}

	// Check second rack (rack-02)
	row2, ok := result.Rows[1].(map[string]any)
	if !ok {
		t.Fatalf("Expected row to be map[string]any, got %T", result.Rows[1])
	}

	if row2["cluster_id"] != "cluster1" {
		t.Errorf("Expected cluster_id 'cluster1', got %v", row2["cluster_id"])
	}

	if row2["rack_name"] != "nvl7202" {
		t.Errorf("Expected rack_name 'nvl7202', got %v", row2["rack_name"])
	}

	// Check rack_nodes for second rack
	rackNodes2, ok := row2["rack_nodes"].([]Node)
	if !ok {
		t.Fatalf("Expected rack_nodes to be []Node, got %T", row2["rack_nodes"])
	}
	if len(rackNodes2) != 18 {
		t.Fatalf("Expected 18 nodes in rack_nodes, got %d", len(rackNodes2))
	}

	// Check node at index 0 (nvl7202-T01)
	if rackNodes2[0].NodeID != "nvl7202-T01" {
		t.Errorf("Expected node[0] NodeID 'nvl7202-T01', got %v", rackNodes2[0].NodeID)
	}
	if len(rackNodes2[0].ScontrolState) != 1 || rackNodes2[0].ScontrolState[0] != "MIXED" {
		t.Errorf("Expected node[0] State ['MIXED'], got %v", rackNodes2[0].ScontrolState)
	}

	// Check node at index 1 (nvl7202-T02)
	if rackNodes2[1].NodeID != "nvl7202-T02" {
		t.Errorf("Expected node[1] NodeID 'nvl7202-T02', got %v", rackNodes2[1].NodeID)
	}
	if len(rackNodes2[1].ScontrolState) != 1 || rackNodes2[1].ScontrolState[0] != "ERROR" {
		t.Errorf("Expected node[1] State ['ERROR'], got %v", rackNodes2[1].ScontrolState)
	}

	t.Logf("Test passed! Got %d rows", len(result.Rows))
}

func TestSlurmRacksTableProvider_MultiCluster(t *testing.T) {
	ctx := contextWithRackNamingConfig(context.Background(), tenant.DefaultTenantUUID, defaultRackNamingConfig())
	pool := dbtest.NewMaestroTestDB(t)

	// Create test nodes with same rack names in different clusters
	// Cluster1: nvl7201-T01, nvl7201-T02
	// Cluster2: nvl7201-T01, nvl7201-T02 (same rack name but different cluster)
	now := time.Now()
	testNodes := []testNode{
		{
			ClusterID:       "cluster1",
			NodeID:          "nvl7201-T01",
			ScontrolState:   []string{"IDLE"},
			Reason:          "",
			Stale:           false,
			ReasonChangedAt: now,
			LastBusyAt:      now,
			Partitions:      []string{"compute"},
			Reservations:    []testReservation{},
		},
		{
			ClusterID:       "cluster1",
			NodeID:          "nvl7201-T02",
			ScontrolState:   []string{"ALLOCATED"},
			Reason:          "",
			Stale:           false,
			ReasonChangedAt: now,
			LastBusyAt:      now,
			Partitions:      []string{"compute"},
			Reservations:    []testReservation{},
		},
		{
			ClusterID:       "cluster2",
			NodeID:          "nvl7201-T01",
			ScontrolState:   []string{"DOWN"},
			Reason:          "Hardware failure",
			Stale:           false,
			ReasonChangedAt: now,
			LastBusyAt:      now,
			Partitions:      []string{"gpu"},
			Reservations:    []testReservation{},
		},
		{
			ClusterID:       "cluster2",
			NodeID:          "nvl7201-T02",
			ScontrolState:   []string{"MIXED"},
			Reason:          "",
			Stale:           false,
			ReasonChangedAt: now,
			LastBusyAt:      now,
			Partitions:      []string{"gpu"},
			Reservations:    []testReservation{},
		},
	}

	insertTestData(t, pool, testNodes)

	// Create the provider
	sa := &slurmActivities{pool: pool}
	provider := &slurmRacksTableProvider{activities: sa}

	// Test getting data without cluster filter - should get both clusters
	result, err := provider.GetData(ctx, htmlutil.TableRequest{
		Page:     1,
		PageSize: 10,
		Filters:  map[string]string{},
	})
	if err != nil {
		t.Fatalf("GetData() error = %v", err)
	}

	// We should have 2 rows (one rack per cluster with same name)
	if len(result.Rows) != 2 {
		t.Fatalf("Expected 2 rows, got %d", len(result.Rows))
	}

	if result.TotalItems != 2 {
		t.Errorf("Expected TotalItems = 2, got %d", result.TotalItems)
	}

	// Rows should be sorted by cluster_id first, then rack_name
	// So: cluster1/nvl7201, cluster2/nvl7201
	row1, ok := result.Rows[0].(map[string]any)
	if !ok {
		t.Fatalf("Expected row to be map[string]any, got %T", result.Rows[0])
	}

	if row1["cluster_id"] != "cluster1" {
		t.Errorf("Expected first row cluster_id 'cluster1', got %v", row1["cluster_id"])
	}
	if row1["rack_name"] != "nvl7201" {
		t.Errorf("Expected first row rack_name 'nvl7201', got %v", row1["rack_name"])
	}

	row2, ok := result.Rows[1].(map[string]any)
	if !ok {
		t.Fatalf("Expected row to be map[string]any, got %T", result.Rows[1])
	}

	if row2["cluster_id"] != "cluster2" {
		t.Errorf("Expected second row cluster_id 'cluster2', got %v", row2["cluster_id"])
	}
	if row2["rack_name"] != "nvl7201" {
		t.Errorf("Expected second row rack_name 'nvl7201', got %v", row2["rack_name"])
	}

	// Verify nodes in cluster1 rack using rack_nodes array
	rackNodes1, ok := row1["rack_nodes"].([]Node)
	if !ok {
		t.Fatalf("Expected rack_nodes to be []Node, got %T", row1["rack_nodes"])
	}
	if rackNodes1[0].ClusterID != "cluster1" {
		t.Errorf("Expected node in cluster1, got %v", rackNodes1[0].ClusterID)
	}
	if len(rackNodes1[0].ScontrolState) != 1 || rackNodes1[0].ScontrolState[0] != "IDLE" {
		t.Errorf("Expected node[0] State ['IDLE'], got %v", rackNodes1[0].ScontrolState)
	}

	// Verify nodes in cluster2 rack using rack_nodes array
	rackNodes2, ok := row2["rack_nodes"].([]Node)
	if !ok {
		t.Fatalf("Expected rack_nodes to be []Node, got %T", row2["rack_nodes"])
	}
	if rackNodes2[0].ClusterID != "cluster2" {
		t.Errorf("Expected node in cluster2, got %v", rackNodes2[0].ClusterID)
	}
	if len(rackNodes2[0].ScontrolState) != 1 || rackNodes2[0].ScontrolState[0] != "DOWN" {
		t.Errorf("Expected node[0] State ['DOWN'], got %v", rackNodes2[0].ScontrolState)
	}

	// Test filtering by cluster_id
	resultFiltered, err := provider.GetData(ctx, htmlutil.TableRequest{
		Page:     1,
		PageSize: 10,
		Filters:  map[string]string{"cluster_id": "cluster2"},
	})
	if err != nil {
		t.Fatalf("GetData() with filter error = %v", err)
	}

	// Should only get cluster2's rack
	if len(resultFiltered.Rows) != 1 {
		t.Fatalf("Expected 1 row with cluster filter, got %d", len(resultFiltered.Rows))
	}

	rowFiltered, ok := resultFiltered.Rows[0].(map[string]any)
	if !ok {
		t.Fatalf("Expected row to be map[string]any, got %T", resultFiltered.Rows[0])
	}

	if rowFiltered["cluster_id"] != "cluster2" {
		t.Errorf("Expected filtered row cluster_id 'cluster2', got %v", rowFiltered["cluster_id"])
	}

	t.Logf("Multi-cluster test passed! Got %d rows without filter, %d with filter", len(result.Rows), len(resultFiltered.Rows))
}

// TestGetMostImportantState tests the getMostImportantState function
func TestGetMostImportantState(t *testing.T) {
	tests := []struct {
		name     string
		states   []string
		expected string
	}{
		{
			name:     "empty states",
			states:   []string{},
			expected: "",
		},
		{
			name:     "single state - DOWN",
			states:   []string{"DOWN"},
			expected: "DOWN",
		},
		{
			name:     "single state - IDLE",
			states:   []string{"IDLE"},
			expected: "IDLE",
		},
		{
			name:     "MAINTENANCE has highest priority",
			states:   []string{"IDLE", "ALLOCATED", "MAINTENANCE"},
			expected: "MAINTENANCE",
		},
		{
			name:     "DOWN over DRAIN",
			states:   []string{"DRAIN", "DOWN"},
			expected: "DOWN",
		},
		{
			name:     "DOWN over ERROR",
			states:   []string{"ERROR", "DOWN"},
			expected: "DOWN",
		},
		{
			name:     "DRAIN over ERROR",
			states:   []string{"ERROR", "DRAIN"},
			expected: "DRAIN",
		},
		{
			name:     "ERROR over UNKNOWN",
			states:   []string{"UNKNOWN", "ERROR"},
			expected: "ERROR",
		},
		{
			name:     "UNKNOWN over MIXED",
			states:   []string{"MIXED", "UNKNOWN"},
			expected: "UNKNOWN",
		},
		{
			name:     "MIXED over ALLOCATED",
			states:   []string{"ALLOCATED", "MIXED"},
			expected: "MIXED",
		},
		{
			name:     "ALLOCATED over PLANNED",
			states:   []string{"PLANNED", "ALLOCATED"},
			expected: "ALLOCATED",
		},
		{
			name:     "PLANNED over IDLE",
			states:   []string{"IDLE", "PLANNED"},
			expected: "PLANNED",
		},
		{
			name:     "IDLE over FUTURE",
			states:   []string{"FUTURE", "IDLE"},
			expected: "IDLE",
		},
		{
			name:     "complex combination - DOWN wins",
			states:   []string{"IDLE", "ALLOCATED", "DOWN", "MIXED"},
			expected: "DOWN",
		},
		{
			name:     "complex combination - MAINTENANCE wins",
			states:   []string{"DOWN", "ERROR", "MAINTENANCE", "UNKNOWN"},
			expected: "MAINTENANCE",
		},
		{
			name:     "with state flags - DOWN with NOT_RESPONDING",
			states:   []string{"DOWN", "NOT_RESPONDING"},
			expected: "DOWN",
		},
		{
			name:     "with state flags - IDLE with DRAIN",
			states:   []string{"IDLE", "DRAIN", "RESERVED"},
			expected: "DRAIN",
		},
		{
			name:     "all operational states",
			states:   []string{"ALLOCATED", "IDLE", "FUTURE", "PLANNED"},
			expected: "ALLOCATED",
		},
		{
			name:     "all problem states",
			states:   []string{"DOWN", "ERROR", "UNKNOWN", "DRAIN"},
			expected: "DOWN",
		},
		{
			name:     "case insensitive - lowercase",
			states:   []string{"down", "idle"},
			expected: "DOWN",
		},
		{
			name:     "mixed with state flags",
			states:   []string{"MIXED", "COMPLETING", "RESERVED"},
			expected: "MIXED",
		},
		{
			name:     "only state flags - no primary state",
			states:   []string{"COMPLETING", "RESERVED", "NOT_RESPONDING"},
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := getMostImportantState(tt.states)
			if result != tt.expected {
				t.Errorf("getMostImportantState(%v) = %q, want %q", tt.states, result, tt.expected)
			}
		})
	}
}

func TestGetDrainReasonData_DownAndReservedCases(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)

	now := time.Now()
	testData := []testNode{
		{
			ClusterID:       "cluster1",
			NodeID:          "down001",
			ScontrolState:   []string{"DOWN"},
			Reason:          "Disk failure",
			Stale:           false,
			ReasonChangedAt: now.Add(-5 * time.Hour),
			LastBusyAt:      now.Add(-5*time.Hour - time.Minute),
			Partitions:      []string{"compute"},
			Reservations:    []testReservation{},
		},
		{
			ClusterID:       "cluster1",
			NodeID:          "downres001",
			ScontrolState:   []string{"DOWN", "RESERVED"},
			Reason:          "Power issue",
			Stale:           false,
			ReasonChangedAt: now.Add(-3 * time.Hour),
			LastBusyAt:      now.Add(-3*time.Hour - time.Minute),
			Partitions:      []string{"compute"},
			Reservations: []testReservation{
				{
					ClusterID: "cluster1",
					Name:      "maintenance",
					StartTime: now.Add(-4 * time.Hour),
					EndTime:   now.Add(2 * time.Hour),
				},
			},
		},
		{
			ClusterID:       "cluster1",
			NodeID:          "drain001",
			ScontrolState:   []string{"DRAIN"},
			Reason:          "Network issue",
			Stale:           false,
			ReasonChangedAt: now.Add(-2 * time.Hour),
			LastBusyAt:      now.Add(-2*time.Hour - time.Minute),
			Partitions:      []string{"gpu"},
			Reservations:    []testReservation{},
		},
		{
			ClusterID:       "cluster1",
			NodeID:          "drainres001",
			ScontrolState:   []string{"DRAIN", "RESERVED"},
			Reason:          "Scheduled upgrade",
			Stale:           false,
			ReasonChangedAt: now.Add(-1 * time.Hour),
			LastBusyAt:      now.Add(-1*time.Hour - time.Minute),
			Partitions:      []string{"gpu"},
			Reservations: []testReservation{
				{
					ClusterID: "cluster1",
					Name:      "maintenance",
					StartTime: now.Add(-2 * time.Hour),
					EndTime:   now.Add(3 * time.Hour),
				},
			},
		},
		{
			ClusterID:       "cluster1",
			NodeID:          "downnotresp001",
			ScontrolState:   []string{"DOWN", "NOT_RESPONDING"},
			Reason:          "Lost heartbeat",
			Stale:           false,
			ReasonChangedAt: now.Add(-4 * time.Hour),
			LastBusyAt:      now.Add(-4*time.Hour - time.Minute),
			Partitions:      []string{"compute"},
			Reservations:    []testReservation{},
		},
	}

	insertTestData(t, pool, testData)

	sa := &slurmActivities{pool: pool}
	ui := &slurmUI{activities: sa}

	drainReasonData, err := ui.getDrainReasonData(ctx)
	if err != nil {
		t.Fatalf("getDrainReasonData() error = %v", err)
	}

	// We expect 5 groups, one for each unique (reason, scontrol_state) pair
	expectedGroups := map[string]struct{}{
		"Disk failure|[DOWN]":                  {},
		"Power issue|[DOWN RESERVED]":          {},
		"Network issue|[DRAIN]":                {},
		"Scheduled upgrade|[DRAIN RESERVED]":   {},
		"Lost heartbeat|[DOWN NOT_RESPONDING]": {},
	}

	foundGroups := map[string]bool{}
	for _, data := range drainReasonData {
		key := fmt.Sprintf("%s|%v", data.Reason, data.ScontrolState)
		foundGroups[key] = true
		// Optionally, check node count and node list
		if data.Reason == "Disk failure" && !stringSliceEqual(data.ScontrolState, []string{"DOWN"}) {
			t.Errorf("Expected state [DOWN] for Disk failure, got %v", data.ScontrolState)
		}
		if data.Reason == "Power issue" && !stringSliceEqual(data.ScontrolState, []string{"DOWN", "RESERVED"}) {
			t.Errorf("Expected state [DOWN RESERVED] for Power issue, got %v", data.ScontrolState)
		}
		if data.Reason == "Network issue" && !stringSliceEqual(data.ScontrolState, []string{"DRAIN"}) {
			t.Errorf("Expected state [DRAIN] for Network issue, got %v", data.ScontrolState)
		}
		if data.Reason == "Scheduled upgrade" && !stringSliceEqual(data.ScontrolState, []string{"DRAIN", "RESERVED"}) {
			t.Errorf("Expected state [DRAIN RESERVED] for Scheduled upgrade, got %v", data.ScontrolState)
		}
		if data.Reason == "Lost heartbeat" && !stringSliceEqual(data.ScontrolState, []string{"DOWN", "NOT_RESPONDING"}) {
			t.Errorf("Expected state [DOWN NOT_RESPONDING] for Lost heartbeat, got %v", data.ScontrolState)
		}
	}

	for key := range expectedGroups {
		if !foundGroups[key] {
			t.Errorf("Expected group %s not found in drain reason summary", key)
		}
	}
}

func TestSlurmNodesCSVExport(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	testData := generateTestData()
	insertTestData(t, pool, testData)

	ui := newSlurmUI(&slurmActivities{pool: pool})
	mux := http.NewServeMux()
	authorizer := authz.NewAllowAllAuthorizer()
	authMux := authz.NewAuthorizedMux(router.WithRouteTags(mux), authorizer)
	ui.registerAuthorizedRoutes(authMux)
	server := httptest.NewServer(authz.WithAuthorizer(authorizer, mux))
	defer server.Close()

	resp, err := server.Client().Get(server.URL + "/slurm/nodes?format=csv")
	if err != nil {
		t.Fatalf("failed to get CSV: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected status %d, got %d", http.StatusOK, resp.StatusCode)
	}
	if !strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Errorf("expected CSV Content-Type, got %s", resp.Header.Get("Content-Type"))
	}
}

// TestSlurmNodeTableProvider_SlurmSyntaxFilter tests the SLURM node list syntax filter
// (e.g., "node-[001-003]" expands to match node-001, node-002, node-003)
func TestSlurmNodeTableProvider_SlurmSyntaxFilter(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	testData := generateTestData()
	insertTestData(t, pool, testData)

	// Create the real provider with slurmActivities
	activities := &slurmActivities{pool: pool}
	provider := &slurmNodeTableProvider{activities: activities}

	tests := []struct {
		name         string
		filter       string
		wantNodeIDs  []string
		wantMinCount int
	}{
		{
			name:         "slurm syntax range filter",
			filter:       "node-[001-003]",
			wantNodeIDs:  []string{"node-001", "node-002", "node-003"},
			wantMinCount: 3,
		},
		{
			name:         "slurm syntax single node",
			filter:       "node-[001]",
			wantNodeIDs:  []string{"node-001"},
			wantMinCount: 1,
		},
		{
			name:         "slurm syntax with comma-separated values",
			filter:       "node-[001,003,005]",
			wantNodeIDs:  []string{"node-001", "node-003", "node-005"},
			wantMinCount: 3,
		},
		{
			name:         "slurm syntax with range and individual",
			filter:       "node-[001-002,004]",
			wantNodeIDs:  []string{"node-001", "node-002", "node-004"},
			wantMinCount: 3,
		},
		{
			name:         "comma-separated node IDs (legacy)",
			filter:       "node-001,node-002",
			wantNodeIDs:  []string{"node-001", "node-002"},
			wantMinCount: 2,
		},
		{
			name:         "partial match (no brackets or commas)",
			filter:       "node-00",
			wantNodeIDs:  nil, // partial match, returns all nodes starting with node-00
			wantMinCount: 5,   // node-001 through node-005
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := htmlutil.TableRequest{
				Page:     1,
				PageSize: 100,
				Filters: map[string]string{
					"node_id_text": tt.filter,
				},
			}

			result, err := provider.GetData(ctx, req)
			if err != nil {
				t.Fatalf("GetData() error = %v", err)
			}

			if len(result.Rows) < tt.wantMinCount {
				t.Errorf("Expected at least %d rows, got %d", tt.wantMinCount, len(result.Rows))
			}

			// If specific node IDs are expected, verify they're all present
			if tt.wantNodeIDs != nil {
				foundNodeIDs := make(map[string]bool)
				for _, row := range result.Rows {
					if dataMap, ok := row.(map[string]any); ok {
						if nodeID, ok := dataMap["node_id"].(string); ok {
							foundNodeIDs[nodeID] = true
						}
					}
				}

				for _, wantID := range tt.wantNodeIDs {
					if !foundNodeIDs[wantID] {
						t.Errorf("Expected node %s in results, but not found", wantID)
					}
				}
			}
		})
	}
}

func TestSlurmNodeTableProvider_RegexFilter(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	insertTestData(t, pool, generateTestData())

	activities := &slurmActivities{pool: pool}
	provider := &slurmNodeTableProvider{activities: activities}

	getNodeIDs := func(t *testing.T, filters map[string]string) []string {
		t.Helper()
		result, err := provider.GetData(ctx, htmlutil.TableRequest{Page: 1, PageSize: 100, Filters: filters})
		if err != nil {
			t.Fatalf("GetData() error = %v", err)
		}
		var ids []string
		for _, row := range result.Rows {
			if m, ok := row.(map[string]any); ok {
				if id, ok := m["node_id"].(string); ok {
					ids = append(ids, id)
				}
			}
		}
		return ids
	}

	t.Run("partial match on reason", func(t *testing.T) {
		// "maintenance" should match both "Scheduled maintenance" and "maintenance-*" reservation nodes
		ids := getNodeIDs(t, map[string]string{"reason": "maintenance"})
		if len(ids) == 0 {
			t.Fatal("expected at least one result")
		}
		for _, id := range ids {
			// node-004 has reason "Scheduled maintenance"
			if id != "node-004" {
				t.Errorf("unexpected node %s in results", id)
			}
		}
	})

	t.Run("anchored prefix on cluster_id", func(t *testing.T) {
		// ^cluster1$ should only match cluster1, not cluster2
		ids := getNodeIDs(t, map[string]string{"cluster_id": "^cluster1$"})
		if len(ids) == 0 {
			t.Fatal("expected cluster1 nodes")
		}
		// cluster1 has node-001..005 and downnotresp001 (6 nodes), cluster2 has 3
		if len(ids) != 6 {
			t.Errorf("expected 6 cluster1 nodes, got %d: %v", len(ids), ids)
		}
	})

	t.Run("alternation on reason", func(t *testing.T) {
		// matches "Hardware failure" OR "OS update"
		ids := getNodeIDs(t, map[string]string{"reason": "Hardware failure|OS update"})
		if len(ids) != 2 {
			t.Errorf("expected 2 nodes, got %d: %v", len(ids), ids)
		}
	})

	t.Run("invalid regex returns error", func(t *testing.T) {
		_, err := provider.GetData(ctx, htmlutil.TableRequest{
			Page: 1, PageSize: 10,
			Filters: map[string]string{"reason": "[invalid"},
		})
		if err == nil {
			t.Fatal("expected error for invalid regex, got nil")
		}
	})

	t.Run("reservation regex include", func(t *testing.T) {
		ids := getNodeIDs(t, map[string]string{"reservations_text": "^maintenance-"})
		want := map[string]bool{"node-001": true, "node-004": true}
		if len(ids) != len(want) {
			t.Fatalf("expected %d nodes, got %d: %v", len(want), len(ids), ids)
		}
		for _, id := range ids {
			if !want[id] {
				t.Errorf("unexpected node %s", id)
			}
		}
	})

	t.Run("reservation regex exclude", func(t *testing.T) {
		ids := getNodeIDs(t, map[string]string{"reservations_text": "!^maintenance-"})
		for _, id := range ids {
			if id == "node-001" || id == "node-004" {
				t.Errorf("excluded reservation filter still returned %s", id)
			}
		}
		if len(ids) == 0 {
			t.Fatal("expected non-maintenance nodes to remain")
		}
	})

	t.Run("invalid reservation regex returns error", func(t *testing.T) {
		_, err := provider.GetData(ctx, htmlutil.TableRequest{
			Page: 1, PageSize: 10,
			Filters: map[string]string{"reservations_text": "!("},
		})
		if err == nil {
			t.Fatal("expected error for invalid reservation regex, got nil")
		}
	})
}

func TestValidateReservationRegexFilter(t *testing.T) {
	tests := []struct {
		name    string
		filter  string
		wantErr bool
	}{
		{name: "empty", filter: ""},
		{name: "plain pattern", filter: "maint"},
		{name: "alternation", filter: "foo|bar"},
		{name: "exclude prefix", filter: "!maint"},
		{name: "exclude only bang", filter: "!"},
		{name: "invalid include", filter: "[", wantErr: true},
		{name: "invalid exclude", filter: "!(", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateReservationRegexFilter(tt.filter)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateReservationRegexFilter(%q) error = %v, wantErr %v", tt.filter, err, tt.wantErr)
			}
		})
	}
}

// TestSlurmRacksTableProvider_LargeNodeCount tests that pagination works correctly
// when there are more nodes than the internal page size (4096).
// This is a regression test for a bug where the pagination loop exited prematurely.
//
// The same pagination pattern is used in:
//   - slurm_ui.go: slurmRacksTableProvider.GetData() - tested here
//   - slurm.go: get_nodes Starlark function iterator
//   - noderegistry.go: list_nodes Starlark function iterator
func TestSlurmRacksTableProvider_LargeNodeCount(t *testing.T) {
	ctx := contextWithRackNamingConfig(context.Background(), tenant.DefaultTenantUUID, defaultRackNamingConfig())
	pool := dbtest.NewMaestroTestDB(t)

	// Create 5000 nodes (278 racks) - more than the internal page size of 4096
	nodeCount := 5000
	nodesPerRack := 18
	expectedRacks := (nodeCount + nodesPerRack - 1) / nodesPerRack // Round up

	_, err := PrepopulateDB(ctx, pool, nodeCount, 3, 3, true, false, false)
	if err != nil {
		t.Fatalf("Failed to prepopulate DB: %v", err)
	}

	// Create the provider
	// Note: PrepopulateDB uses "cluster01" as the cluster ID
	sa := &slurmActivities{pool: pool}
	provider := &slurmRacksTableProvider{activities: sa}

	// Request all racks (use a large page size to get all in one request)
	result, err := provider.GetData(ctx, htmlutil.TableRequest{
		Page:     1,
		PageSize: 500,
		Filters:  map[string]string{},
	})
	if err != nil {
		t.Fatalf("GetData() error = %v", err)
	}

	// Verify we got all racks, not just the first ~227 (4096/18)
	// This would fail before the fix due to premature pagination exit
	if result.TotalItems != expectedRacks {
		t.Errorf("Expected TotalItems = %d, got %d (pagination may have stopped early)", expectedRacks, result.TotalItems)
	}

	t.Logf("Successfully fetched all %d racks from %d nodes", result.TotalItems, nodeCount)
}

func TestSlurmNodeReasonEscapesMarkup(t *testing.T) {
	for _, reason := range []string{`<img src=x onerror=alert(1)>`, `Maintenance & "repair"`, ""} {
		got := string(formatSlurmNodeReason(reason))
		if strings.ContainsAny(got, "<>\"") {
			t.Errorf("reason rendered as active markup: %q", got)
		}
		if html.UnescapeString(got) != reason {
			t.Errorf("reason did not round trip: %q", got)
		}
	}
	if got := formatSlurmNodeReason(nil); got != "" {
		t.Errorf("nil reason = %q", got)
	}
}
