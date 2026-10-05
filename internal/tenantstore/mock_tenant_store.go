// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package tenantstore

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"
)

// MockTenantStore is an in-memory implementation of TenantStore for testing.
type MockTenantStore struct {
	Tenants map[uuid.UUID]*Tenant
	Configs map[uuid.UUID]*TenantConfig
}

// NewMockTenantStore returns a ready-to-use MockTenantStore.
func NewMockTenantStore() *MockTenantStore {
	return &MockTenantStore{
		Tenants: make(map[uuid.UUID]*Tenant),
		Configs: make(map[uuid.UUID]*TenantConfig),
	}
}

func (m *MockTenantStore) Create(ctx context.Context, tenant *Tenant) (*Tenant, error) {
	if tenant.UUID == uuid.Nil {
		tenant.UUID = uuid.New()
	}
	if tenant.OnboardingSelectedModules == nil {
		tenant.OnboardingSelectedModules = []string{}
	}
	m.Tenants[tenant.UUID] = tenant
	return tenant, nil
}

func (m *MockTenantStore) GetByUUID(ctx context.Context, tenantUUID uuid.UUID) (*Tenant, error) {
	tenant, ok := m.Tenants[tenantUUID]
	if !ok {
		return nil, ErrTenantNotFound
	}
	return tenant, nil
}

func (m *MockTenantStore) GetByID(ctx context.Context, id string) (*Tenant, error) {
	for _, t := range m.Tenants {
		if t.ID != nil && *t.ID == id {
			return t, nil
		}
	}
	return nil, ErrTenantNotFound
}

func (m *MockTenantStore) List(ctx context.Context, filter *TenantFilter) ([]*Tenant, error) {
	var result []*Tenant
	for _, t := range m.Tenants {
		if filter != nil {
			if filter.Status != nil && t.Status != *filter.Status {
				continue
			}
			if filter.UpdatedAtOrAfter != nil && t.UpdatedAt.Before(*filter.UpdatedAtOrAfter) {
				continue
			}
		}
		result = append(result, t)
	}
	return result, nil
}

// DeleteStaleByStatus mirrors PgxTenantStore.DeleteStaleByStatus over the
// in-memory map. UpdatedAt is the activity clock; CreateConfig bumps it, so
// no separate config-recency check is needed here either.
func (m *MockTenantStore) DeleteStaleByStatus(ctx context.Context, status TenantStatus, olderThan time.Duration) ([]uuid.UUID, error) {
	cutoff := time.Now().Add(-olderThan)
	var deleted []uuid.UUID
	for u, t := range m.Tenants {
		if t.IsDeleted() || t.Status != status || !t.UpdatedAt.Before(cutoff) {
			continue
		}
		delete(m.Tenants, u)
		deleted = append(deleted, u)
	}
	return deleted, nil
}

func (m *MockTenantStore) Update(ctx context.Context, tenant *Tenant) error {
	if _, ok := m.Tenants[tenant.UUID]; !ok {
		return ErrTenantNotFound
	}
	m.Tenants[tenant.UUID] = tenant
	return nil
}

func (m *MockTenantStore) UpdateIfStatus(ctx context.Context, tenant *Tenant, expectedStatus TenantStatus) error {
	existing, ok := m.Tenants[tenant.UUID]
	if !ok {
		return ErrTenantNotFound
	}
	if existing.Status != expectedStatus {
		return ErrTenantStatusChanged
	}
	configChanged := !optionalStringsEqual(existing.ClusterName, tenant.ClusterName) ||
		!optionalStringsEqual(existing.CSP, tenant.CSP) ||
		!slices.Equal(existing.OnboardingSelectedModules, tenant.OnboardingSelectedModules)
	m.Tenants[tenant.UUID] = tenant
	if configChanged {
		if config, ok := m.Configs[tenant.UUID]; ok && isFinalizableConfigStatus(config.ValidationStatus) {
			config.ValidationStatus = ConfigValidationPending
			config.ValidationError = nil
			config.ValidatedAt = nil
		}
	}
	return nil
}

func (m *MockTenantStore) UpdateStatus(ctx context.Context, tenantUUID uuid.UUID, status TenantStatus) error {
	tenant, ok := m.Tenants[tenantUUID]
	if !ok {
		return ErrTenantNotFound
	}
	tenant.Status = status
	return nil
}

func (m *MockTenantStore) Delete(ctx context.Context, tenantUUID uuid.UUID) error {
	if _, ok := m.Tenants[tenantUUID]; !ok {
		return ErrTenantNotFound
	}
	delete(m.Tenants, tenantUUID)
	return nil
}

func (m *MockTenantStore) DeleteIfStatus(ctx context.Context, tenantUUID uuid.UUID, expectedStatus TenantStatus) error {
	existing, ok := m.Tenants[tenantUUID]
	if !ok {
		return ErrTenantNotFound
	}
	if existing.Status != expectedStatus {
		return ErrTenantStatusChanged
	}
	delete(m.Tenants, tenantUUID)
	return nil
}

func (m *MockTenantStore) CreateConfig(ctx context.Context, tenantUUID uuid.UUID, configTOML, createdBy string, changeReason *string) (*TenantConfig, error) {
	// Mirror PgxTenantStore.CreateConfig: every save marks tenant activity,
	// which is the clock DeleteStaleByStatus keys on.
	if t, ok := m.Tenants[tenantUUID]; ok {
		t.UpdatedAt = time.Now()
	}
	config := &TenantConfig{
		ID:               int64(len(m.Configs) + 1),
		TenantUUID:       tenantUUID,
		ConfigTOML:       configTOML,
		ConfigSHA:        computeConfigSHA(configTOML),
		Version:          1,
		CreatedBy:        &createdBy,
		ChangeReason:     changeReason,
		ValidationStatus: ConfigValidationPending,
	}
	m.Configs[tenantUUID] = config
	return config, nil
}

func (m *MockTenantStore) CreateConfigIfStatus(ctx context.Context, tenantUUID uuid.UUID, configTOML, createdBy string, changeReason *string, expectedStatus TenantStatus) (*TenantConfig, error) {
	tenant, ok := m.Tenants[tenantUUID]
	if !ok || tenant.IsDeleted() {
		return nil, ErrTenantNotFound
	}
	if tenant.Status != expectedStatus {
		return nil, ErrTenantStatusChanged
	}
	return m.CreateConfig(ctx, tenantUUID, configTOML, createdBy, changeReason)
}

func (m *MockTenantStore) GetActiveConfig(ctx context.Context, tenantUUID uuid.UUID) (*TenantConfig, error) {
	config, ok := m.Configs[tenantUUID]
	if !ok {
		return nil, ErrConfigNotFound
	}
	return config, nil
}

func (m *MockTenantStore) GetConfigByID(ctx context.Context, tenantUUID uuid.UUID, configID int64) (*TenantConfig, error) {
	config, ok := m.Configs[tenantUUID]
	if !ok || config.ID != configID {
		return nil, ErrConfigNotFound
	}
	return config, nil
}

func (m *MockTenantStore) ListConfigs(ctx context.Context, tenantUUID uuid.UUID) ([]*TenantConfig, error) {
	config, ok := m.Configs[tenantUUID]
	if !ok {
		return nil, nil
	}
	return []*TenantConfig{config}, nil
}

func (m *MockTenantStore) SetActiveConfig(ctx context.Context, tenantUUID uuid.UUID, configID int64) error {
	tenant, ok := m.Tenants[tenantUUID]
	if !ok {
		return ErrTenantNotFound
	}
	config, ok := m.Configs[tenantUUID]
	if !ok || config.ID != configID {
		return ErrConfigNotFound
	}
	if tenant.Status == TenantStatusConfiguring && !isFinalizableConfigStatus(config.ValidationStatus) {
		return ErrConfigNotFinalizable
	}
	tenant.ActiveConfigID = &configID
	tenant.Status = TenantStatusActive
	config.ValidationStatus = ConfigValidationActive
	return nil
}

func (m *MockTenantStore) FinalizeLatestConfig(ctx context.Context, tenantUUID uuid.UUID) (*TenantConfig, error) {
	tenant, ok := m.Tenants[tenantUUID]
	if !ok || tenant.IsDeleted() {
		return nil, ErrTenantNotFound
	}
	if tenant.Status != TenantStatusConfiguring {
		return nil, ErrTenantStatusChanged
	}
	config, ok := m.Configs[tenantUUID]
	if !ok {
		return nil, ErrConfigNotFound
	}
	switch config.ValidationStatus {
	case ConfigValidationValidated, ConfigValidationActive, ConfigValidationPassed:
	default:
		return nil, ErrConfigNotFinalizable
	}
	tenant.ActiveConfigID = &config.ID
	tenant.Status = TenantStatusActive
	config.ValidationStatus = ConfigValidationActive
	return config, nil
}

func (m *MockTenantStore) FinalizeConfigEdit(ctx context.Context, updated *Tenant, expectedActiveConfigID, configID int64, changeReason *string) (*TenantConfig, error) {
	tenant, ok := m.Tenants[updated.UUID]
	if !ok || tenant.IsDeleted() {
		return nil, ErrTenantNotFound
	}
	if tenant.Status != TenantStatusActive {
		return nil, ErrTenantStatusChanged
	}
	if tenant.ActiveConfigID == nil || *tenant.ActiveConfigID != expectedActiveConfigID {
		return nil, ErrActiveConfigChanged
	}
	config, ok := m.Configs[updated.UUID]
	if !ok || config.ID != configID {
		return nil, ErrActiveConfigChanged
	}
	if !isFinalizableConfigStatus(config.ValidationStatus) {
		return nil, ErrConfigNotFinalizable
	}
	if err := validateConfigTenantMetadata(config.ConfigTOML, updated); err != nil {
		return nil, err
	}
	if config.ID != expectedActiveConfigID {
		config.ChangeReason = changeReason
	}
	updated.ActiveConfigID = &config.ID
	updated.Status = TenantStatusActive
	m.Tenants[updated.UUID] = updated
	config.ValidationStatus = ConfigValidationActive
	return config, nil
}

func (m *MockTenantStore) UpdateConfigValidation(ctx context.Context, configID int64, status ConfigValidationStatus, errorMsg *string) error {
	// Mirror PgxTenantStore.UpdateConfigValidation: validation writes mark
	// tenant activity, the clock DeleteStaleByStatus keys on.
	for tenantUUID, c := range m.Configs {
		if c.ID == configID {
			c.ValidationStatus = status
			c.ValidationError = errorMsg
			if status == ConfigValidationPassed || status == ConfigValidationValidated || status == ConfigValidationActive {
				now := time.Now()
				c.ValidatedAt = &now
			} else {
				c.ValidatedAt = nil
			}
			if t, ok := m.Tenants[tenantUUID]; ok {
				t.UpdatedAt = time.Now()
			}
			break
		}
	}
	return nil
}

func (m *MockTenantStore) ListStatusHistory(ctx context.Context, tenantUUID uuid.UUID) ([]*TenantStatusChange, error) {
	return nil, nil
}

func (m *MockTenantStore) UpsertDefaultTenant(ctx context.Context, tenantUUID uuid.UUID, tenantID string, configTOML string) error {
	tenant := &Tenant{
		UUID:   tenantUUID,
		ID:     &tenantID,
		Status: TenantStatusActive,
	}
	m.Tenants[tenantUUID] = tenant
	m.Configs[tenantUUID] = &TenantConfig{
		ID:               1,
		TenantUUID:       tenantUUID,
		ConfigTOML:       configTOML,
		ConfigSHA:        computeConfigSHA(configTOML),
		Version:          1,
		ValidationStatus: ConfigValidationActive,
	}
	return nil
}
