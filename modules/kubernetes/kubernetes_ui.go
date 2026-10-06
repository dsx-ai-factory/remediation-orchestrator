// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package kubernetes

import (
	"context"
	"embed"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/htmlutil"
)

//go:embed templates/*
var templateFS embed.FS

type kubernetesUI struct {
	activities     *Activities
	domainLabelKey string
}

func newKubernetesUI(activities *Activities, domainLabelKey string) *kubernetesUI {
	return &kubernetesUI{
		activities:     activities,
		domainLabelKey: domainLabelKey,
	}
}

func (m *Module) RegisterAuthorizedRoutes(mux *authz.AuthorizedMux) {
	ui := newKubernetesUI(m.acts, m.config.DomainLabelKey)
	ui.registerRoutes(mux)
}

func (ui *kubernetesUI) registerRoutes(mux *authz.AuthorizedMux) {
	mux.HandleFunc("GET /kubernetes/nodes", rbac.ScopeNodeView, ui.kubernetesOverviewEndpoint)
	mux.HandleFunc("GET /kubernetes/domains", rbac.ScopeNodeView, ui.kubernetesDomainsEndpoint)
}

// formatTaint renders a taint as "key:effect" so badges with the same key
// but different effects (e.g. NoSchedule vs NoExecute) remain distinguishable.
func formatTaint(t *Taint) string {
	if t == nil {
		return ""
	}
	if t.Effect == "" {
		return t.Key
	}
	return t.Key + ":" + t.Effect
}

// kubernetesNodeTableProvider implements htmlutil.DataProvider
type kubernetesNodeTableProvider struct {
	activities *Activities
}

// GetData fetches and filters node data based on the provided request
func (p *kubernetesNodeTableProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	allNodes, err := p.activities.getNodesFromDB(ctx)
	if err != nil {
		return htmlutil.TableData{}, fmt.Errorf("failed to get nodes from DB: %w", err)
	}

	// Apply filters
	filteredNodes := allNodes
	if clusterFilter, ok := req.Filters["cluster"]; ok && clusterFilter != "" {
		var filtered []*Node
		for _, node := range filteredNodes {
			if strings.Contains(strings.ToLower(node.Cluster), strings.ToLower(clusterFilter)) {
				filtered = append(filtered, node)
			}
		}
		filteredNodes = filtered
	}
	if nodeFilter, ok := req.Filters["name"]; ok && nodeFilter != "" {
		var filtered []*Node
		for _, node := range filteredNodes {
			if strings.Contains(strings.ToLower(node.Name), strings.ToLower(nodeFilter)) {
				filtered = append(filtered, node)
			}
		}
		filteredNodes = filtered
	}

	// Format the data for the table
	rows := make([]any, len(filteredNodes))
	for i, node := range filteredNodes {
		taintsStr := ""
		if len(node.Taints) > 0 {
			var taintKeys []string
			for _, t := range node.Taints {
				taintKeys = append(taintKeys, formatTaint(t))
			}
			taintsStr = strings.Join(taintKeys, ", ")
		}

		status := "Ready"
		if node.Unschedulable {
			status = "Cordoned"
		}

		rowData := map[string]any{
			"cluster":      node.Cluster,
			"name":         node.Name,
			"provider_id":  node.ProviderID,
			"boot_id":      node.BootID,
			"ready_status": node.ReadyStatus,
			"status":       status,
			"taints":       taintsStr,
			"updated_at":   node.UpdatedAt,
		}
		rows[i] = rowData
	}

	// Simple pagination
	total := len(rows)
	start := (req.Page - 1) * req.PageSize
	end := start + req.PageSize
	if start > total {
		start = total
	}
	if end > total {
		end = total
	}

	return htmlutil.TableData{
		TotalItems: total,
		Rows:       rows[start:end],
	}, nil
}

// createKubernetesNodeTable creates and configures the kubernetes node table
func (ui *kubernetesUI) createKubernetesNodeTable() (*htmlutil.Table, error) {
	k8sNodeProvider := &kubernetesNodeTableProvider{activities: ui.activities}

	// Create field formatters for custom rendering
	fieldFormatters := map[string]htmlutil.FieldFormatter{
		"ready_status": func(value any) template.HTML {
			val, ok := value.(string)
			if !ok || val == "" {
				return ""
			}

			color := "gray-slate"
			switch val {
			case "True":
				color = "green-grass"
			case "False":
				color = "red-cardinal"
			case "Unknown":
				color = "yellow-amber"
			}
			return template.HTML(fmt.Sprintf(`<nve-badge color="%s">%s</nve-badge>`, color, template.HTMLEscapeString(val)))
		},
		"status": func(value any) template.HTML {
			val, ok := value.(string)
			if !ok {
				return ""
			}
			if val == "Cordoned" {
				return template.HTML(`<nve-badge color="orange-tangerine">Cordoned</nve-badge>`)
			}
			return template.HTML(`<nve-badge color="green-grass">Ready</nve-badge>`)
		},
		"taints": func(value any) template.HTML {
			val, ok := value.(string)
			if !ok || val == "" {
				return ""
			}

			taints := strings.Split(val, ", ")
			var tags []string
			for _, taint := range taints {
				tags = append(tags, fmt.Sprintf(`<nve-badge color="purple-plum">%s</nve-badge>`, template.HTMLEscapeString(taint)))
			}
			return template.HTML(strings.Join(tags, " "))
		},
		"updated_at": func(value any) template.HTML {
			t, ok := value.(time.Time)
			if !ok {
				return ""
			}
			return htmlutil.RenderTime(t)
		},
	}

	// Create our table
	table, err := htmlutil.NewTable(
		htmlutil.TableOptions{
			ID:              "kubernetes-nodes",
			BasePath:        "/kubernetes/nodes",
			PageSizes:       []int{25, 50, 100, 250},
			FieldFormatters: fieldFormatters,
			Columns: []htmlutil.Column{
				{
					ID:         "cluster",
					Header:     "Cluster",
					Field:      "cluster",
					Width:      "500px",
					Sortable:   false,
					Filterable: true,
				},
				{
					ID:         "name",
					Header:     "Node Name",
					Field:      "name",
					Width:      "300px",
					Sortable:   false,
					Filterable: true,
				},
				{
					ID:                                   "provider_id",
					Header:                               "Provider ID",
					Field:                                "provider_id",
					Width:                                "360px",
					Sortable:                             false,
					ShowCopyButtonWithFullContentTooltip: true,
				},
				{
					ID:                                   "boot_id",
					Header:                               "Boot ID",
					Field:                                "boot_id",
					Width:                                "280px",
					Sortable:                             false,
					ShowCopyButtonWithFullContentTooltip: true,
				},
				{
					ID:       "ready_status",
					Header:   "Ready Status",
					Field:    "ready_status",
					Width:    "120px",
					Sortable: false,
				},
				{
					ID:       "status",
					Header:   "Status",
					Field:    "status",
					Width:    "100px",
					Sortable: false,
				},
				{
					ID:     "updated_at",
					Header: "Last Updated",
					Field:  "updated_at",
					Width:  htmlutil.TimestampColumnWidth,
				},
				{
					ID:       "taints",
					Header:   "Taints",
					Field:    "taints",
					Sortable: false,
				},
			},
			DefaultSort: &htmlutil.SortOption{
				Column:    "name",
				Direction: htmlutil.SortAsc,
			},
		},
		k8sNodeProvider,
	)

	return table, err
}

func (ui *kubernetesUI) kubernetesOverviewEndpoint(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Create kubernetes node table
	nodesTable, err := ui.createKubernetesNodeTable()
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to create node table: %v", err), http.StatusInternalServerError)
		return
	}

	nodes, err := ui.activities.getNodesFromDB(ctx)
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to get nodes: %v", err), http.StatusInternalServerError)
		return
	}

	var totalNodes, cordonedNodes, taintedNodes int
	totalNodes = len(nodes)
	for _, node := range nodes {
		if node.Unschedulable {
			cordonedNodes++
		}
		if len(node.Taints) > 0 {
			taintedNodes++
		}
	}

	// Render the table within the overview page
	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/kubernetes_overview.html", htmlutil.MapPage{
			"Table":         tableHTML,
			"Title":         "Kubernetes Overview",
			"TotalNodes":    totalNodes,
			"CordonedNodes": cordonedNodes,
			"TaintedNodes":  taintedNodes,
			"LastUpdated":   time.Now(),
		})
	}

	// Use the table's handler
	handler := nodesTable.CreateHandler(pageRenderer)
	handler(w, r)
}

// kubernetesDomainsTableProvider implements htmlutil.DataProvider for the domains view.
type kubernetesDomainsTableProvider struct {
	activities *Activities
}

func (p *kubernetesDomainsTableProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	allNodes, err := p.activities.getNodesFromDB(ctx)
	if err != nil {
		return htmlutil.TableData{}, fmt.Errorf("failed to get nodes from DB: %w", err)
	}

	type domainInfo struct {
		Cluster       string
		DomainLabel   string
		Nodes         []*Node
		TaintedCount  int
		CordonedCount int
	}

	domains := make(map[string]*domainInfo)
	for _, node := range allNodes {
		if node.DomainLabel == "" {
			continue
		}
		key := node.Cluster + "/" + node.DomainLabel
		d, ok := domains[key]
		if !ok {
			d = &domainInfo{Cluster: node.Cluster, DomainLabel: node.DomainLabel}
			domains[key] = d
		}
		d.Nodes = append(d.Nodes, node)
		if node.Unschedulable {
			d.CordonedCount++
		} else if hasTaints(node.Taints) {
			d.TaintedCount++
		}
	}

	// Apply filters
	rows := make([]any, 0, len(domains))
	domainFilter := ""
	if f, ok := req.Filters["domain"]; ok {
		domainFilter = strings.ToLower(f)
	}
	clusterFilter := ""
	if f, ok := req.Filters["cluster"]; ok {
		clusterFilter = strings.ToLower(f)
	}

	for _, d := range domains {
		if domainFilter != "" && !strings.Contains(strings.ToLower(d.DomainLabel), domainFilter) {
			continue
		}
		if clusterFilter != "" && !strings.Contains(strings.ToLower(d.Cluster), clusterFilter) {
			continue
		}
		rows = append(rows, map[string]any{
			"cluster":        d.Cluster,
			"domain":         d.DomainLabel,
			"domain_nodes":   d.Nodes,
			"node_count":     len(d.Nodes),
			"tainted_count":  d.TaintedCount,
			"cordoned_count": d.CordonedCount,
			"healthy_count":  len(d.Nodes) - d.TaintedCount - d.CordonedCount,
		})
	}

	total := len(rows)
	start := (req.Page - 1) * req.PageSize
	end := start + req.PageSize
	if start > total {
		start = total
	}
	if end > total {
		end = total
	}

	return htmlutil.TableData{
		TotalItems: total,
		Rows:       rows[start:end],
	}, nil
}

func (ui *kubernetesUI) createKubernetesDomainsTable() (*htmlutil.Table, error) {
	provider := &kubernetesDomainsTableProvider{activities: ui.activities}
	fieldFormatters := map[string]htmlutil.FieldFormatter{
		"domain_nodes": func(value any) template.HTML {
			nodes, ok := value.([]*Node)
			if !ok || len(nodes) == 0 {
				return template.HTML(`<span style="color: var(--nve-sys-text-muted-color)">—</span>`)
			}

			var buf strings.Builder
			buf.WriteString(`<rack-heatmap>`)
			for _, node := range nodes {
				state := "idle"
				if node.Unschedulable {
					state = "drained"
				} else if hasTaints(node.Taints) {
					state = "mixed"
				}
				var taintKeys []string
				for _, t := range node.Taints {
					taintKeys = append(taintKeys, formatTaint(t))
				}
				taintsStr := strings.Join(taintKeys, ", ")
				tooltip := fmt.Sprintf(`<div nve-layout="column gap:xs"><span nve-text="body sm medium">%s</span>`,
					template.HTMLEscapeString(node.Name))
				if taintsStr != "" {
					tooltip += fmt.Sprintf(`<span nve-text="body sm">Taints: %s</span>`, template.HTMLEscapeString(taintsStr))
				}
				if node.Unschedulable {
					tooltip += `<span nve-text="body sm">Cordoned</span>`
				}
				tooltip += `</div>`
				tooltipID := "domain-node-tt-" + template.HTMLEscapeString(node.Name)
				buf.WriteString(fmt.Sprintf(
					`<rack-node id="%s" node-id="%s" state="%s" style="display:none">%s</rack-node>`,
					tooltipID,
					template.HTMLEscapeString(node.Name),
					state,
					tooltip,
				))
			}
			buf.WriteString(`</rack-heatmap>`)
			return template.HTML(buf.String())
		},
	}

	return htmlutil.NewTable(
		htmlutil.TableOptions{
			ID:              "kubernetes-domains",
			BasePath:        "/kubernetes/domains",
			PageSizes:       []int{25, 50, 100},
			FieldFormatters: fieldFormatters,
			Columns: []htmlutil.Column{
				{ID: "cluster", Header: "Cluster", Field: "cluster", Width: "300px", Filterable: true},
				{ID: "domain", Header: "Domain", Field: "domain", Width: "400px", Filterable: true},
				{ID: "domain_nodes", Header: "Heatmap", Field: "domain_nodes", Width: "360px"},
				{ID: "node_count", Header: "Nodes", Field: "node_count", Width: "80px"},
				{ID: "healthy_count", Header: "Healthy", Field: "healthy_count", Width: "80px"},
				{ID: "tainted_count", Header: "Tainted", Field: "tainted_count", Width: "80px"},
				{ID: "cordoned_count", Header: "Cordoned", Field: "cordoned_count", Width: "100px"},
			},
			DefaultSort: &htmlutil.SortOption{Column: "domain", Direction: htmlutil.SortAsc},
		},
		provider,
	)
}

func (ui *kubernetesUI) kubernetesDomainsEndpoint(w http.ResponseWriter, r *http.Request) {
	if ui.domainLabelKey == "" {
		htmlutil.RenderTemplate(r.Context(), templateFS, "templates/kubernetes_domains.html", w, htmlutil.MapPage{
			"Title":        "Kubernetes Domains",
			"ConfigError":  true,
			"ErrorMessage": "domain_label_key is not configured in [modules.kubernetes]. Set it to a node label that identifies NVSwitch domain membership (e.g. nvidia.com/gpu.clique).",
		})
		return
	}

	ctx := r.Context()
	domainsTable, err := ui.createKubernetesDomainsTable()
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to create domains table: %v", err), http.StatusInternalServerError)
		return
	}

	nodes, err := ui.activities.getNodesFromDB(ctx)
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to get nodes: %v", err), http.StatusInternalServerError)
		return
	}

	domainSet := make(map[string]bool)
	var totalGPUNodes int
	for _, node := range nodes {
		if node.DomainLabel != "" {
			domainSet[node.DomainLabel] = true
			totalGPUNodes++
		}
	}

	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/kubernetes_domains.html", htmlutil.MapPage{
			"Table":        tableHTML,
			"Title":        "Kubernetes Domains",
			"TotalDomains": len(domainSet),
			"TotalNodes":   totalGPUNodes,
			"DomainLabel":  ui.domainLabelKey,
			"LastUpdated":  time.Now(),
		})
	}

	handler := domainsTable.CreateHandler(pageRenderer)
	handler(w, r)
}
