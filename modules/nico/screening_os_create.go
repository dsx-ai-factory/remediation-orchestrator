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
	"os"
	"strings"

	"github.com/google/uuid"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

// OperatingSystemCreateRequest sends no type field because NICo infers the
// Image type from imageUrl and imageSha being present; sending one would
// only add a way for the two to disagree.
type OperatingSystemCreateRequest struct {
	Name        string   `json:"name"`
	SiteIDs     []string `json:"siteIds"`
	ImageURL    string   `json:"imageUrl"`
	ImageSha    string   `json:"imageSha"`
	RootFsLabel string   `json:"rootFsLabel"`
	UserData    string   `json:"userData"`
	// AllowOverride is sent explicitly even when false: a screening instance
	// must boot with exactly the trust material the definition carries, so
	// instance creation may never substitute its own user data.
	AllowOverride  bool   `json:"allowOverride"`
	ImageAuthType  string `json:"imageAuthType,omitempty"`
	ImageAuthToken string `json:"imageAuthToken,omitempty"`
}

// String renders the request for logs and errors with the image credential
// redacted, so a %v on the struct can never put the token into Temporal
// history. The value receiver is deliberate: fmt only finds a pointer
// receiver String on addressable values, so a plain struct passed to a log
// call would print the raw token.
func (r OperatingSystemCreateRequest) String() string {
	token := ""
	if r.ImageAuthToken != "" {
		token = "[redacted]"
	}
	return fmt.Sprintf("%+v", struct {
		Name, ImageURL, ImageSha, RootFsLabel, ImageAuthType, ImageAuthToken string
		SiteIDs                                                              []string
		UserDataBytes                                                        int
		AllowOverride                                                        bool
	}{r.Name, r.ImageURL, r.ImageSha, r.RootFsLabel, r.ImageAuthType, token, r.SiteIDs, len(r.UserData), r.AllowOverride})
}

// Validate verifies the fields NICo validates synchronously, so a bad request
// fails here with a field name instead of as a 400 whose body names nothing.
func (r *OperatingSystemCreateRequest) Validate() error {
	if strings.TrimSpace(r.Name) == "" {
		return errors.New("name is required")
	}
	if len(r.SiteIDs) != 1 {
		return fmt.Errorf("siteIds must contain exactly one site, got %d", len(r.SiteIDs))
	}
	if _, err := uuid.Parse(r.SiteIDs[0]); err != nil {
		return fmt.Errorf("siteIds[0] must be a UUID: %w", err)
	}
	if r.ImageURL == "" || r.ImageSha == "" || r.RootFsLabel == "" {
		return errors.New("imageUrl, imageSha and rootFsLabel are required for an image-based operating system")
	}
	if r.UserData == "" {
		return errors.New("userData is required")
	}
	if len(r.UserData) > maxScreeningUserDataBytes {
		return fmt.Errorf("userData is %d bytes, over the %d byte limit", len(r.UserData), maxScreeningUserDataBytes)
	}
	if (r.ImageAuthType == "") != (r.ImageAuthToken == "") {
		return errors.New("imageAuthType and imageAuthToken must be set together")
	}
	return nil
}

// createdOperatingSystem is the slice of NICo's create response the activity
// reports back. It is unexported so nothing can depend on it in the meantime.
//
// TODO: replace the return type of CreateOperatingSystem with *OperatingSystem
// once the full projection lands with the list activity, the way CreateVPC
// returns *VPC, and delete this type.
type createdOperatingSystem struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status,omitempty"`
}

// CreateOperatingSystem lets a 409 surface as *conflictError rather than a
// generic failure because names are unique per tenant, so the conflict means
// the definition already exists and the caller should list instead.
func (c *client) CreateOperatingSystem(ctx context.Context, request OperatingSystemCreateRequest) (*createdOperatingSystem, error) {
	if err := request.Validate(); err != nil {
		return nil, fmt.Errorf("validate create operating system request: %w", err)
	}
	var created createdOperatingSystem
	if err := c.doJSON(ctx, http.MethodPost, "nico/operating-system", nil, request, &created, http.StatusCreated); err != nil {
		return nil, err
	}
	return &created, nil
}

// CreateScreeningOperatingSystemArgs names the data hall to register the
// image in (empty selects the sole configured hall, like every routed
// binding) and carries the one thing config cannot supply, the SSH CA public
// key, which a separate activity reads from Vault so this one stays a single
// NICo call. SiteID overrides the hall's configured site_id.
type CreateScreeningOperatingSystemArgs struct {
	DataHall    string `json:"data_hall"`
	SiteID      string `json:"site_id,omitempty"`
	CAPublicKey string `json:"ca_public_key"`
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
}

// createScreeningOperatingSystemActivity is one step of the module's own
// screening operating system reconciler; user scripts never call it, so the
// module registers the image from config without exposing the detail. It is a
// single POST: no listing before and no polling after, so the
// workflow that composes list, create and wait owns the ordering and the
// timeouts. The name is derived from the configured image, which
// is what makes a repeated POST safe: a retry after an ambiguous failure lands
// on the same name and comes back as a conflict, so the default retry policy
// is kept where create_vpc has to disable it.
func (a *activities) createScreeningOperatingSystemActivity(ctx context.Context, args CreateScreeningOperatingSystemArgs) (*CreateScreeningOperatingSystemResult, error) {
	if !a.screeningImage.configured() {
		return nil, temporal.NewNonRetryableApplicationError(
			"screening_image.image_url and image_sha are not configured for the nico module",
			nicoAPIErrorType, nil,
		)
	}
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	siteID := args.SiteID
	if siteID == "" {
		siteID = entry.siteID
	}
	if siteID == "" {
		// An operating system is registered against exactly one site, and a
		// hall without a site ID would leave NICo to pick one.
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("data hall %q has no site_id configured and none was given", entry.cluster),
			nicoAPIErrorType, nil,
		)
	}
	nicoClient, err := entry.Client()
	if err != nil {
		return nil, err
	}

	// Config problems cannot be fixed by retrying, so they end the activity;
	// a credential file that cannot be read right now can, so that one keeps
	// the default retry policy.
	request, err := a.screeningImage.makeOperatingSystemRequest(siteID, args.CAPublicKey)
	if err != nil {
		return nil, nonRetryableNICoError(err)
	}
	token, err := a.screeningImage.readImageAuthToken()
	if err != nil {
		return nil, err
	}
	if token != "" {
		request.ImageAuthType = a.screeningImage.ImageAuthType
		request.ImageAuthToken = token
	}
	if err = request.Validate(); err != nil {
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
	}, nil
}

// makeOperatingSystemRequest leaves the image credential to the caller:
// everything it derives comes from config, so its errors are permanent until
// the config changes, while reading the credential can fail transiently and
// deserves a retry.
func (c ScreeningImageConfig) makeOperatingSystemRequest(siteID, caPublicKey string) (OperatingSystemCreateRequest, error) {
	name, err := c.osName()
	if err != nil {
		return OperatingSystemCreateRequest{}, err
	}
	userData, err := renderScreeningUserData(caPublicKey)
	if err != nil {
		return OperatingSystemCreateRequest{}, err
	}
	return OperatingSystemCreateRequest{
		Name:          name,
		SiteIDs:       []string{siteID},
		ImageURL:      c.ImageURL,
		ImageSha:      c.ImageSha,
		RootFsLabel:   c.rootFsLabel(),
		UserData:      userData,
		AllowOverride: false,
	}, nil
}

// readImageAuthToken re-reads the file on every call, like the SSA client
// secret, so a rotated token is used without a restart. A read failure is
// returned as is because a secret volume that is momentarily unavailable is
// worth a retry; an empty file is a config mistake and is not.
func (c ScreeningImageConfig) readImageAuthToken() (string, error) {
	if c.ImageAuthTokenPath == "" {
		return "", nil
	}
	raw, err := os.ReadFile(c.ImageAuthTokenPath)
	if err != nil {
		return "", fmt.Errorf("read screening image auth token at %s: %w", c.ImageAuthTokenPath, err)
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return "", nonRetryableNICoError(fmt.Errorf("screening image auth token at %s is empty", c.ImageAuthTokenPath))
	}
	return token, nil
}

func (m *Module) registerScreeningOperatingSystemActivities(w worker.Worker, moduleName string) {
	m.createScreeningOSActFn = temporalutil.RegisterActivity(
		w, moduleName, "create_screening_operating_system",
		m.activities.createScreeningOperatingSystemActivity, temporalutil.DefaultFastTimeout,
	)
}
