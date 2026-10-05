// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package ocisr

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/oracle/oci-go-sdk/v65/cims"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

type OciServiceRequest struct {
	Key              string                    `json:"sr_key"`                 // oss-allow: private-surface (grandfathered)
	TenantUUID       uuid.UUID                 `json:"tenant_uuid,omitempty"`  // oss-allow: private-surface (grandfathered)
	Title            string                    `json:"title"`                  // oss-allow: private-surface (grandfathered)
	ProblemType      cims.ProblemTypeEnum      `json:"problem_type"`           // oss-allow: private-surface (grandfathered)
	LifecycleState   cims.LifecycleStateEnum   `json:"lifecycle_state"`        // oss-allow: private-surface (grandfathered)
	LifecycleDetails cims.LifecycleDetailsEnum `json:"lifecycle_details"`      // oss-allow: private-surface (grandfathered)
	TimeCreated      time.Time                 `json:"time_created,omitempty"` // oss-allow: private-surface (grandfathered)
	TimeUpdated      time.Time                 `json:"time_updated,omitempty"` // oss-allow: private-surface (grandfathered)
}

type Store interface {
	Create(ctx context.Context, srKey, title string, problemType cims.ProblemTypeEnum, lifecycleState cims.LifecycleStateEnum, lifecycleDetails cims.LifecycleDetailsEnum, timeCreated time.Time, timeUpdated time.Time) error
	Get(ctx context.Context, srKey string) (*OciServiceRequest, error)
	Update(ctx context.Context, srKey string, lifecycleState cims.LifecycleStateEnum, lifecycleDetails cims.LifecycleDetailsEnum, timeUpdated time.Time) error
}

type store struct {
	pool *pgxpool.Pool
}

func NewStore(pool *pgxpool.Pool) (Store, error) {
	return &store{
		pool: pool,
	}, nil
}

func (s *store) Create(
	ctx context.Context,
	srKey, title string,
	problemType cims.ProblemTypeEnum,
	lifecycleState cims.LifecycleStateEnum,
	lifecycleDetails cims.LifecycleDetailsEnum,
	timeCreated time.Time,
	timeUpdated time.Time,
) error {
	if srKey == "" {
		return fmt.Errorf("srKey is required")
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	res, err := s.pool.Exec(
		ctx,
		"INSERT INTO oci_sr (tenant_uuid, sr_key, title, problem_type, lifecycle_state, lifecycle_details, created_at, updated_at) VALUES (@tenant_uuid, @sr_key, @title, @problem_type, @lifecycle_state, @lifecycle_details, @created_at, @updated_at);",
		pgx.NamedArgs{
			"tenant_uuid":       tenantUUID,
			"sr_key":            srKey,
			"title":             title,
			"problem_type":      problemType,
			"lifecycle_state":   lifecycleState,
			"lifecycle_details": lifecycleDetails,
			"created_at":        timeCreated,
			"updated_at":        timeUpdated,
		},
	)
	if err != nil {
		return err
	}

	if res.RowsAffected() == 0 {
		return fmt.Errorf("failed to create oci_sr in db")
	}
	return nil
}

func (s *store) Get(ctx context.Context, srKey string) (*OciServiceRequest, error) {
	if srKey == "" {
		return nil, fmt.Errorf("srKey is required")
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	row := s.pool.QueryRow(
		ctx,
		"SELECT tenant_uuid, sr_key, title, problem_type, lifecycle_state, lifecycle_details, created_at, updated_at FROM oci_sr WHERE tenant_uuid=@tenant_uuid AND sr_key=@sr_key;",
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"sr_key":      srKey,
		},
	)

	var sr OciServiceRequest
	if err := row.Scan(&sr.TenantUUID, &sr.Key, &sr.Title, &sr.ProblemType, &sr.LifecycleState, &sr.LifecycleDetails, &sr.TimeCreated, &sr.TimeUpdated); err != nil {
		return nil, err
	}

	return &sr, nil
}

func (s *store) Update(
	ctx context.Context,
	srKey string,
	lifecycleState cims.LifecycleStateEnum,
	lifecycleDetails cims.LifecycleDetailsEnum,
	timeUpdated time.Time,
) error {
	if srKey == "" {
		return fmt.Errorf("srKey is required")
	}
	if timeUpdated.IsZero() {
		return fmt.Errorf("timeUpdated is required")
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	res, err := s.pool.Exec(
		ctx,
		"UPDATE oci_sr SET lifecycle_state=@lifecycle_state, lifecycle_details=@lifecycle_details, updated_at=@updated_at WHERE tenant_uuid=@tenant_uuid AND sr_key=@sr_key;",
		pgx.NamedArgs{
			"tenant_uuid":       tenantUUID,
			"sr_key":            srKey,
			"lifecycle_state":   lifecycleState,
			"lifecycle_details": lifecycleDetails,
			"updated_at":        timeUpdated,
		},
	)
	if err != nil {
		return err
	}

	if res.RowsAffected() == 0 {
		return fmt.Errorf("number of rows affected was 0 when updating oci_sr in db")
	}
	return nil
}
