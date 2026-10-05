-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- The tenant UUID participates in the foreign key so an active config cannot
-- belong to a different tenant. Adding the validated constraint intentionally
-- blocks migration when pre-existing cross-tenant references are present;
-- silently clearing or reassigning an active config would hide corruption.
alter table tenant_configs
    add constraint uq_tenant_configs_tenant_uuid_id
    unique (tenant_uuid, id);

alter table tenants
    drop constraint fk_tenants_active_config;

alter table tenants
    add constraint fk_tenants_active_config
    foreign key (uuid, active_config_id)
    references tenant_configs (tenant_uuid, id);

---- create above / drop below ----

alter table tenants
    drop constraint fk_tenants_active_config;

alter table tenants
    add constraint fk_tenants_active_config
    foreign key (active_config_id)
    references tenant_configs (id);

alter table tenant_configs
    drop constraint uq_tenant_configs_tenant_uuid_id;
