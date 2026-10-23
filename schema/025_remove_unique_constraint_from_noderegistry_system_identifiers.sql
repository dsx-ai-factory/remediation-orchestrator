-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

alter table datacenter_node_identifiers drop constraint datacenter_node_identifiers_system_name_system_node_id_key;

---- create above / drop below ----

alter table datacenter_node_identifiers add constraint datacenter_node_identifiers_system_name_system_node_id_key unique (system_name, system_node_id);
