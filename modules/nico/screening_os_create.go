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
	"errors"
	"fmt"
	"net/http"
	"strings"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

// OperatingSystemCreateRequest is the body for an iPXE definition. NICo
// infers the type from ipxeScript being present and refuses siteIds for it,
// since an iPXE definition is tenant wide and has no site sync, so the struct
// carries no site or image field at all: a present but empty siteIds is
// rejected as firmly as a populated one.
type OperatingSystemCreateRequest struct {
	Name string `json:"name"`
	// IPXEScript is the inline boot script. The REST API marks it deprecated
	// in favour of ipxeTemplateId, a template defined on the NICo side and
	// referenced with parameters and artifacts.
	// TODO: move to ipxeTemplateId once NICo confirms tenants can reference
	// templates in the data halls; the name derivation then hashes the
	// template id and parameters instead of the script.
	IPXEScript string `json:"ipxeScript"`
	UserData   string `json:"userData"`
	// AllowOverride is sent explicitly even when false: a screening instance
	// must boot with exactly the trust material the definition carries, so
	// instance creation may never substitute its own user data.
	AllowOverride bool `json:"allowOverride"`
}

// Validate verifies the fields NICo validates synchronously, so a bad request
// fails here with a field name instead of as a 400 whose body names nothing.
func (r *OperatingSystemCreateRequest) Validate() error {
	if strings.TrimSpace(r.Name) == "" {
		return errors.New("name is required")
	}
	if !strings.HasPrefix(r.IPXEScript, "#!ipxe\n") {
		return errors.New("ipxeScript must start with the #!ipxe line")
	}
	if r.UserData == "" {
		return errors.New("userData is required")
	}
	if len(r.UserData) > maxScreeningUserDataBytes {
		return fmt.Errorf("userData is %d bytes, over the %d byte limit", len(r.UserData), maxScreeningUserDataBytes)
	}
	return nil
}

// CreateOperatingSystem returns the created definition in the same projection
// the listing uses. A 409 surfaces as *conflictError rather than a generic
// failure because names are unique per tenant, so the conflict means the
// definition already exists and the caller should list instead.
func (c *client) CreateOperatingSystem(ctx context.Context, request OperatingSystemCreateRequest) (*OperatingSystem, error) {
	if err := request.Validate(); err != nil {
		return nil, fmt.Errorf("validate create operating system request: %w", err)
	}
	var created operatingSystemWire
	if err := c.doJSON(ctx, http.MethodPost, "nico/operating-system", nil, request, &created, http.StatusCreated); err != nil {
		return nil, err
	}
	return created.project(""), nil
}

// CreateScreeningOperatingSystemArgs names the data hall to register the
// definition in (empty selects the sole configured hall, like every routed
// binding) and carries what config cannot supply: the manifest the run
// fetched and the SSH CA public key. The activity renders the boot script and
// the cloud-config from them, so it stays a single NICo call.
type CreateScreeningOperatingSystemArgs struct {
	DataHall    string                 `json:"data_hall"`
	Manifest    ScreeningImageManifest `json:"manifest"`
	CAPublicKey string                 `json:"ca_public_key"`
}

// CreateScreeningOperatingSystemResult reports the definition and whether
// this call created it, the same shape as EnsureTenantOperationsVPCResult. A
// name that already exists is a success with Created false and no activity
// error: two replicas racing is expected, and the caller lists the hall and
// reuses that object.
type CreateScreeningOperatingSystemResult struct {
	Success           bool   `json:"success"`
	Error             string `json:"error,omitempty"`
	Cluster           string `json:"cluster,omitempty"`
	Created           bool   `json:"created"`
	OperatingSystemID string `json:"operating_system_id,omitempty"`
	Name              string `json:"name,omitempty"`
	Status            string `json:"status,omitempty"`
	IsActive          bool   `json:"is_active,omitempty"`
}

// createScreeningOperatingSystemActivity is one step of the module's own
// reconciler, so it has no Starlark binding. It is a single POST with no
// listing before or status check after; the workflow owns that order. The
// name is derived from the manifest and the rendered documents, so a retry
// after an ambiguous failure lands on the same name and comes back as a
// conflict, which is why the default retry policy is kept.
func (a *activities) createScreeningOperatingSystemActivity(ctx context.Context, args CreateScreeningOperatingSystemArgs) (*CreateScreeningOperatingSystemResult, error) {
	if !a.screeningImage.configured() {
		return nil, temporal.NewNonRetryableApplicationError(
			"screening_image.manifest_url is not configured for the nico module",
			nicoAPIErrorType, nil,
		)
	}
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	nicoClient, err := entry.Client()
	if err != nil {
		return nil, err
	}

	// Everything the body is built from arrived in the arguments or config,
	// so a failure here is permanent for this run and retrying cannot fix it.
	request, err := buildScreeningOperatingSystemRequest(a.screeningImage.osNamePrefix(), &args.Manifest, args.CAPublicKey)
	if err != nil {
		return nil, nonRetryableNICoError(fmt.Errorf("create operating system request for data hall %q: %w", entry.cluster, err))
	}

	log := activity.GetLogger(ctx)
	created, err := nicoClient.CreateOperatingSystem(ctx, request)
	if err != nil {
		if errors.As(err, new(*conflictError)) {
			log.Info("nico.create_screening_operating_system: exists", "data_hall", entry.cluster, "name", request.Name)
			return &CreateScreeningOperatingSystemResult{
				Success: true,
				Created: false,
				Cluster: entry.cluster,
				Name:    request.Name,
			}, nil
		}
		log.Info("nico.create_screening_operating_system: error", "data_hall", entry.cluster, "name", request.Name, "error", err.Error())
		return &CreateScreeningOperatingSystemResult{Success: false, Error: err.Error(), Cluster: entry.cluster, Name: request.Name}, classifyNICoActivityError(err)
	}
	log.Info("nico.create_screening_operating_system: ok", "data_hall", entry.cluster, "name", created.Name, "operating_system_id", created.ID, "status", created.Status)
	return &CreateScreeningOperatingSystemResult{
		Success:           true,
		Created:           true,
		Cluster:           entry.cluster,
		OperatingSystemID: created.ID,
		Name:              created.Name,
		Status:            created.Status,
		IsActive:          created.IsActive,
	}, nil
}

// buildScreeningOperatingSystemRequest renders the two documents the
// definition carries and names it after them, the same derivation the
// reconciler applies to its own arguments.
func buildScreeningOperatingSystemRequest(namePrefix string, manifest *ScreeningImageManifest, caPublicKey string) (OperatingSystemCreateRequest, error) {
	script, err := renderScreeningBootScript(manifest)
	if err != nil {
		return OperatingSystemCreateRequest{}, err
	}
	userData, err := renderScreeningUserData(caPublicKey)
	if err != nil {
		return OperatingSystemCreateRequest{}, err
	}
	request := OperatingSystemCreateRequest{
		Name:          screeningOSName(namePrefix, manifest.ISOSha256, script, userData),
		IPXEScript:    script,
		UserData:      userData,
		AllowOverride: false,
	}
	if err = request.Validate(); err != nil {
		return OperatingSystemCreateRequest{}, err
	}
	return request, nil
}

func (m *Module) registerScreeningOperatingSystemActivities(w worker.Worker, moduleName string) {
	m.createScreeningOSActFn = temporalutil.RegisterActivity(
		w, moduleName, "create_screening_operating_system",
		m.activities.createScreeningOperatingSystemActivity, screeningStepTimeout,
	)
}
