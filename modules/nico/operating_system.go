// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

// OperatingSystem is the projection of a NICo operating system definition; the
// full /v2/org/<org>/nico/operating-system response has more fields than we
// model here. ImageSha is included so callers can tell whether an existing
// definition still points at the intended image (imageUrl and imageSha are
// immutable after creation). UserData is included because a stale certificate
// authority public key inside it is the one reason an instance boots healthy
// yet refuses every login, and no other field exposes that. It holds no
// secret: the screening body only appends the authority's public key, and
// the signing key never leaves Vault.
type OperatingSystem struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Type          string `json:"type,omitempty"`
	ImageURL      string `json:"imageUrl,omitempty"`
	ImageSha      string `json:"imageSha,omitempty"`
	RootFsLabel   string `json:"rootFsLabel,omitempty"`
	UserData      string `json:"userData,omitempty"`
	AllowOverride bool   `json:"allowOverride,omitempty"`
	IsActive      bool   `json:"isActive"`
	Status        string `json:"status,omitempty"`
	// SiteSyncStatus is the siteAssociations status for the queried site
	// (Synced, Syncing, Error, Deleting), flattened so callers can gate on
	// sync state without walking nested site objects. Empty when the response
	// carries no association.
	SiteSyncStatus string `json:"siteSyncStatus,omitempty"`
	// SiteAssociations carries every site the definition is synced to. NICo
	// currently enforces exactly one site per definition, but the API models a
	// list; keeping it preserves the projection's shape if that rule relaxes.
	SiteAssociations []OperatingSystemSiteAssociation `json:"siteAssociations,omitempty"`
	// DataHall is stamped after retrieval to identify the source hall when
	// several halls are listed in one call.
	DataHall string `json:"dataHall,omitempty"`
}

// Attrs makes OperatingSystem readable in Starlark and the REPL, so scripts
// can match definitions on o.name, o.image_sha, and o.is_active directly.
func (o *OperatingSystem) Attrs() scriptrt.StarDict {
	associations := make([]interface{}, len(o.SiteAssociations))
	for i := range o.SiteAssociations {
		associations[i] = &o.SiteAssociations[i]
	}
	return scriptrt.StarDict{
		"id":                scriptrt.MakeStarValue("Operating system definition UUID", o.ID),
		"name":              scriptrt.MakeStarValue("Operating system name", o.Name),
		"type":              scriptrt.MakeStarValue("Definition type as the REST API reports it (Image or iPXE)", o.Type),
		"image_url":         scriptrt.MakeStarValue("URL the site downloads the image from", o.ImageURL),
		"image_sha":         scriptrt.MakeStarValue("SHA hash of the image file", o.ImageSha),
		"root_fs_label":     scriptrt.MakeStarValue("Root filesystem label inside the image", o.RootFsLabel),
		"user_data":         scriptrt.MakeStarValue("Cloud-init user data stored on the definition (instance creation may override it)", o.UserData),
		"allow_override":    scriptrt.MakeStarValue("Whether instance creation may replace user data", o.AllowOverride),
		"is_active":         scriptrt.MakeStarValue("Whether the definition is active", o.IsActive),
		"status":            scriptrt.MakeStarValue("Lifecycle status (Pending, Syncing, Ready, ...)", o.Status),
		"site_sync_status":  scriptrt.MakeStarValue("Sync status on the queried site (Synced, Syncing, Error, Deleting)", o.SiteSyncStatus),
		"site_associations": scriptrt.MakeStarValue("Every site the definition is synced to", associations),
		"data_hall":         scriptrt.MakeStarValue("Source data hall label", o.DataHall),
	}
}

// ListOperatingSystemsArgs carries the routed connection name; the binding
// resolves it via routeDataHall before the activity runs.
type ListOperatingSystemsArgs struct {
	DataHall string `json:"data_hall,omitempty"`
	SiteID   string `json:"site_id,omitempty"`
	// Type filters the listing to one definition type (Image, iPXE or
	// TemplatedIpxe). Empty sends no filter and lists every type, which is
	// what the NICo API does when the parameter is omitted.
	Type string `json:"type,omitempty"`
}

type ListOperatingSystemsResult struct {
	Success          bool               `json:"success"`
	Error            string             `json:"error,omitempty"`
	Cluster          string             `json:"cluster,omitempty"`
	OperatingSystems []*OperatingSystem `json:"operating_systems,omitempty"`
	Count            int                `json:"count"`
}

// Attrs makes ListOperatingSystemsResult readable in Starlark and the REPL.
func (r *ListOperatingSystemsResult) Attrs() scriptrt.StarDict {
	systems := make([]interface{}, len(r.OperatingSystems))
	for i, o := range r.OperatingSystems {
		systems[i] = o
	}
	return scriptrt.StarDict{
		"success":           scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":             scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster":           scriptrt.MakeStarValue("Source data hall label", r.Cluster),
		"operating_systems": scriptrt.MakeStarValue("Operating system definitions returned by NICo (each carries its source in .data_hall)", systems),
		"count":             scriptrt.MakeStarValue("len(operating_systems)", r.Count),
	}
}

// OperatingSystemSiteAssociation keeps only the fields callers act on, so the
// response's embedded site objects stay out of Temporal payloads and Starlark.
type OperatingSystemSiteAssociation struct {
	SiteID string `json:"siteId"`
	Status string `json:"status,omitempty"`
}

func (a *OperatingSystemSiteAssociation) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"site_id": scriptrt.MakeStarValue("Site UUID the definition is synced to", a.SiteID),
		"status":  scriptrt.MakeStarValue("Sync status on that site (Synced, Syncing, Error, Deleting)", a.Status),
	}
}

// operatingSystemWire exists so the response's deeply nested site objects
// never reach callers or Temporal payloads: the projection keeps only each
// association's site ID and status.
type operatingSystemWire struct {
	OperatingSystem
	SiteAssociations []struct {
		Status string `json:"status"`
		Site   struct {
			ID string `json:"id"`
		} `json:"site"`
	} `json:"siteAssociations"`
}

// project reduces the wire associations and flattens onto SiteSyncStatus the
// one status that provably belongs to the queried site: the association
// matching siteID, or the sole association when only one exists (NICo permits
// exactly one per definition). With several associations and no match the
// field stays empty rather than reporting another site's state; callers can
// still inspect SiteAssociations.
func (w *operatingSystemWire) project(siteID string) *OperatingSystem {
	projected := w.OperatingSystem
	for _, association := range w.SiteAssociations {
		projected.SiteAssociations = append(projected.SiteAssociations, OperatingSystemSiteAssociation{
			SiteID: association.Site.ID,
			Status: association.Status,
		})
		if association.Site.ID == siteID {
			projected.SiteSyncStatus = association.Status
		}
	}
	if siteID != "" && projected.SiteSyncStatus == "" && len(w.SiteAssociations) == 1 {
		projected.SiteSyncStatus = w.SiteAssociations[0].Status
	}
	return &projected
}

// ListOperatingSystemsOfType lists the definitions visible to the tenant via
// GET /v2/org/<org>/nico/operating-system, paging through pageSize=100
// results until a short page signals the end. osType and siteID are the
// caller's optional NICo filters, forwarded only when supplied; the
// connection's configured site is never substituted. The endpoint has no
// exact-name filter (its query parameter is a fuzzy match), so name matching
// stays with the caller.
func (c *client) ListOperatingSystemsOfType(ctx context.Context, osType, siteID string) ([]*OperatingSystem, error) {
	// maxPages guards against an endpoint that ignores pageNumber: without it
	// the loop would accumulate the same page until the activity times out and
	// every retry repeated the mistake.
	const maxPages = 100
	var definitions []*OperatingSystem
	for page := 1; page <= maxPages; page++ {
		query := url.Values{
			"pageSize":   {strconv.Itoa(defaultPageSize)},
			"pageNumber": {strconv.Itoa(page)},
		}
		if osType != "" {
			query.Set("type", osType)
		}
		if siteID != "" {
			query.Set("siteId", siteID)
		}
		var rows []*operatingSystemWire
		if err := c.doJSON(ctx, http.MethodGet, "nico/operating-system", query, nil, &rows, http.StatusOK); err != nil {
			return nil, err
		}
		for _, row := range rows {
			definitions = append(definitions, row.project(siteID))
		}
		if len(rows) < defaultPageSize {
			return definitions, nil
		}
	}
	return nil, fmt.Errorf("nico/operating-system listing did not terminate after %d pages; the endpoint may be ignoring pageNumber", maxPages)
}

// listOperatingSystemsActivity backs the nico.list_operating_systems Starlark
// binding and the screening reconciler: it lists the definitions, of one type
// when asked, from exactly one routed connection, the same contract as
// list_machines.
func (a *activities) listOperatingSystemsActivity(ctx context.Context, args ListOperatingSystemsArgs) (*ListOperatingSystemsResult, error) {
	log := activity.GetLogger(ctx)
	if err := validateOperatingSystemType(args.Type); err != nil {
		return nil, nonRetryableNICoError(err)
	}
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	client, err := entry.Client()
	if err != nil {
		return nil, err
	}
	systems, err := client.ListOperatingSystemsOfType(ctx, args.Type, args.SiteID)
	if err != nil {
		log.Info("nico.list_operating_systems: error", "cluster", entry.cluster, "error", err.Error())
		return &ListOperatingSystemsResult{
			Success: false,
			Error:   err.Error(),
			Cluster: entry.cluster,
		}, classifyNICoActivityError(err)
	}
	for _, definition := range systems {
		definition.DataHall = entry.cluster
	}
	log.Info("nico.list_operating_systems: ok", "cluster", entry.cluster, "count", len(systems))
	return &ListOperatingSystemsResult{
		Success:          true,
		Cluster:          entry.cluster,
		OperatingSystems: systems,
		Count:            len(systems),
	}, nil
}

func (m *Module) registerOperatingSystemActivities(w worker.Worker, moduleName string) {
	m.listOperatingSystemsActFn = temporalutil.RegisterActivity(
		w, moduleName, "list_operating_systems",
		m.activities.listOperatingSystemsActivity, temporalutil.DefaultFastTimeout,
	)
}

func operatingSystemStarTypes() []scriptrt.StarType {
	return []scriptrt.StarType{
		scriptrt.MakeStarType("A NICo operating system definition", &OperatingSystem{}),
		scriptrt.MakeStarType("One site a NICo operating system definition is synced to", &OperatingSystemSiteAssociation{}),
		scriptrt.MakeStarType("Result of nico.list_operating_systems()", &ListOperatingSystemsResult{}),
	}
}

// validateOperatingSystemType accepts the three types the REST API filters
// by, or empty for no filter. NICo answers an unknown type with a 400 whose
// body names nothing, so the mistake is named here instead.
func validateOperatingSystemType(osType string) error {
	switch osType {
	case "", OperatingSystemTypeImage, OperatingSystemTypeIPXE, OperatingSystemTypeTemplatedIPXE:
		return nil
	}
	return fmt.Errorf("list operating systems: type %q must be empty, %s, %s or %s", osType, OperatingSystemTypeImage, OperatingSystemTypeIPXE, OperatingSystemTypeTemplatedIPXE)
}

func (m *Module) addOperatingSystemBindings(dict scriptrt.StarDict) {
	dict["list_operating_systems"] = scriptrt.MakeStarFn(
		"List operating system definitions from one data hall, every type unless type names one (Image, iPXE or TemplatedIpxe). "+
			"The API has no exact-name filter, so callers match on "+
			".name (and .image_sha/.is_active) themselves. Example: "+
			"r = nico.list_operating_systems(\"dh1\"); "+
			"ids = [o.id for o in r.operating_systems if o.name == \"screening\" and o.is_active]",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "site_id", Doc: "Optional NICo site UUID forwarded as the siteId filter; also selects which association lands in .site_sync_status.", Optional: true, Default: ""},
			{Name: "type", Doc: "Optional filter: Image, iPXE or TemplatedIpxe. Empty lists every type.", Optional: true, Default: ""},
		},
		[]scriptrt.Return{
			{Name: "result", Doc: "ListOperatingSystemsResult with .success, .cluster, .operating_systems, .count."},
		},
		func(ctx workflow.Context, dataHall, siteID, osType string) (*ListOperatingSystemsResult, error) {
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.listOperatingSystemsActFn(ctx, ListOperatingSystemsArgs{DataHall: dataHall, SiteID: siteID, Type: osType}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("list_operating_systems activity failed: %w", err)
			}
			return result, nil
		},
	)
}
