-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add new tenant lifecycle statuses for the onboarding workflow
alter type tenant_status add value if not exists 'creating';
alter type tenant_status add value if not exists 'in_progress';
alter type tenant_status add value if not exists 'registered';
alter type tenant_status add value if not exists 'error_create';
alter type tenant_status add value if not exists 'error_fatal';
alter type tenant_status add value if not exists 'conn_in_progress';
alter type tenant_status add value if not exists 'conn_configured';
alter type tenant_status add value if not exists 'conn_error';
alter type tenant_status add value if not exists 'activate_ready';
alter type tenant_status add value if not exists 'activated';
alter type tenant_status add value if not exists 'user_cancelled';
alter type tenant_status add value if not exists 'deleted';
