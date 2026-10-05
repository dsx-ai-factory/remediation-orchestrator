// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package main

import (
	"context"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/staticfiles"
)

// NodeHistoryEntry represents a single entry in the node history
type NodeHistoryEntry struct {
	ID         uuid.UUID
	NodeID     string
	NodeState  string
	CreatedAt  time.Time
	WorkflowID string
	RunID      string
	Tags       map[string]string
}

// nodeHistoryTableProvider implements htmlutil.DataProvider
type nodeHistoryTableProvider struct {
	data []NodeHistoryEntry
}

// GetData fetches and filters data based on the provided request
func (p *nodeHistoryTableProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	results := p.data

	time.Sleep(1 * time.Second)

	// Apply filtering
	if len(req.Filters) > 0 {
		filtered := []NodeHistoryEntry{}
		for _, item := range results {
			matches := true

			// Filter by node name
			if nodeFilter, ok := req.Filters["node_name"]; ok && nodeFilter != "" {
				if !strings.Contains(strings.ToLower(item.NodeID), strings.ToLower(nodeFilter)) {
					matches = false
				}
			}

			// Filter by status
			if statusFilter, ok := req.Filters["status"]; ok && statusFilter != "" {
				if !strings.Contains(strings.ToLower(item.NodeState), strings.ToLower(statusFilter)) {
					matches = false
				}
			}

			// Filter by ID
			if idFilter, ok := req.Filters["id"]; ok && idFilter != "" {
				if !strings.Contains(item.ID.String(), idFilter) {
					matches = false
				}
			}

			// Filter by message
			if msgFilter, ok := req.Filters["message"]; ok && msgFilter != "" {
				if !strings.Contains(strings.ToLower(item.NodeState), strings.ToLower(msgFilter)) {
					matches = false
				}
			}

			if matches {
				filtered = append(filtered, item)
			}
		}
		results = filtered
	}

	// Apply sorting
	if req.SortColumn != "" {
		switch req.SortColumn {
		case "id":
			sort.Slice(results, func(i, j int) bool {
				if req.SortDir == htmlutil.SortDesc {
					return results[i].ID.String() > results[j].ID.String()
				}
				return results[i].ID.String() < results[j].ID.String()
			})
		case "node_name":
			sort.Slice(results, func(i, j int) bool {
				if req.SortDir == htmlutil.SortDesc {
					return results[i].NodeID > results[j].NodeID
				}
				return results[i].NodeID < results[j].NodeID
			})
		case "status":
			sort.Slice(results, func(i, j int) bool {
				if req.SortDir == htmlutil.SortDesc {
					return results[i].NodeState > results[j].NodeState
				}
				return results[i].NodeState < results[j].NodeState
			})
		case "timestamp":
			sort.Slice(results, func(i, j int) bool {
				if req.SortDir == htmlutil.SortDesc {
					return results[i].CreatedAt.After(results[j].CreatedAt)
				}
				return results[i].CreatedAt.Before(results[j].CreatedAt)
			})
		}
	}

	// Apply pagination
	totalItems := len(results)
	startIndex := (req.Page - 1) * req.PageSize
	endIndex := startIndex + req.PageSize
	if endIndex > totalItems {
		endIndex = totalItems
	}

	// Check bounds
	if startIndex >= totalItems {
		startIndex = 0
		endIndex = 0
	}

	// Paginated results
	var paginatedResults []NodeHistoryEntry
	if startIndex < totalItems {
		paginatedResults = results[startIndex:endIndex]
	}

	// Format the data for the table
	rows := make([]any, len(paginatedResults))
	for i, entry := range paginatedResults {
		// The TableData expects rows to be a []any where each item is a map[string]any
		rowData := map[string]any{
			"id":        entry.ID.String(),
			"node_name": entry.NodeID,
			"status":    entry.NodeState,
			"timestamp": entry.CreatedAt.Format("2006-01-02 15:04:05"),
			"message":   entry.NodeState, // Using NodeState as a message for now
		}
		rows[i] = rowData
	}

	return htmlutil.TableData{
		TotalItems: totalItems,
		Rows:       rows,
	}, nil
}

// createNodeHistoryTable creates and configures the node history table
func createNodeHistoryTable(data []NodeHistoryEntry) (*htmlutil.Table, error) {
	// Create our data provider
	nodeHistoryProvider := &nodeHistoryTableProvider{data: data}

	// Create our table
	table, err := htmlutil.NewTable(
		htmlutil.TableOptions{
			ID:        "node-history",
			BasePath:  "/",
			PageSizes: []int{5, 10, 25, 50},
			Columns: []htmlutil.Column{
				{
					ID:         "id",
					Header:     "ID",
					Field:      "id",
					Sortable:   true,
					Filterable: true,
				},
				{
					ID:         "node_name",
					Header:     "Node Name",
					Field:      "node_name",
					Sortable:   true,
					Filterable: true,
				},
				{
					ID:         "status",
					Header:     "Status",
					Field:      "status",
					Sortable:   true,
					Filterable: true,
				},
				{
					ID:         "timestamp",
					Header:     "Time",
					Field:      "timestamp",
					Sortable:   true,
					Filterable: false,
					Width:      htmlutil.TimestampColumnWidth,
				},
				{
					ID:         "message",
					Header:     "Message",
					Field:      "message",
					Sortable:   false,
					Filterable: true,
				},
			},
			DefaultSort: &htmlutil.SortOption{
				Column:    "timestamp",
				Direction: htmlutil.SortDesc,
			},
		},
		nodeHistoryProvider,
	)

	return table, err
}

// generateMockData creates sample node history data
func generateMockData(count int) []NodeHistoryEntry {
	states := []string{"ALLOCATED", "IDLE", "DOWN", "RESERVED"}
	nodes := []string{"node-001", "node-002", "node-003", "node-004", "node-005"}

	data := make([]NodeHistoryEntry, count)
	baseTime := time.Now().Add(-24 * time.Hour)

	for i := 0; i < count; i++ {
		data[i] = NodeHistoryEntry{
			ID:         uuid.New(),
			NodeID:     nodes[i%len(nodes)],
			NodeState:  states[i%len(states)],
			CreatedAt:  baseTime.Add(time.Duration(i) * 15 * time.Minute),
			WorkflowID: fmt.Sprintf("workflow-%d", i%10),
			Tags: map[string]string{
				"region": fmt.Sprintf("region-%d", i%3),
				"zone":   fmt.Sprintf("zone-%d", i%5),
			},
		}
	}

	return data
}

func main() {
	// Generate mock data
	mockData := generateMockData(100)

	// Create the table
	nodeHistoryTable, err := createNodeHistoryTable(mockData)
	if err != nil {
		log.Fatalf("Failed to create table: %v", err)
	}

	// Create a renderer function that will wrap the table HTML in a full page
	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		page := fmt.Sprintf(`
		<!DOCTYPE html>
		<html>
		<head>
			<title>Node History Table Example</title>
			<meta charset="UTF-8">
			<meta name="viewport" content="width=device-width, initial-scale=1.0">
			<script src="/static/bundle.min.js"></script>
			<link rel="stylesheet" href="/static/tailwind.css">
		</head>
		<body class="bg-gray-50 dark:bg-gray-900 text-gray-900 dark:text-gray-100">
			<div class="container mx-auto p-density-lg">
				<h1 class="text-2xl font-bold mb-density-lg">Node History Example</h1>
				<div>%s</div>
			</div>
		</body>
		</html>
		`, tableHTML)

		return []byte(page), nil
	}

	// Set up HTTP handlers
	http.HandleFunc("/", nodeHistoryTable.CreateHandler(pageRenderer))

	// Add handler for CSS
	http.HandleFunc("/static/{file}", staticfiles.Serve)

	// Start server
	fmt.Println("Starting server at http://localhost:8080")
	if err := http.ListenAndServe(":8080", nil); err != nil {
		log.Fatal(err)
	}
}
