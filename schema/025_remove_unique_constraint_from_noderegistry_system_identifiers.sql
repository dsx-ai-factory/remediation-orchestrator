-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

alter table datacenter_node_identifiers drop constraint datacenter_node_identifiers_system_name_system_node_id_key;

---- create above / drop below ----

alter table datacenter_node_identifiers add constraint datacenter_node_identifiers_system_name_system_node_id_key unique (system_name, system_node_id);
