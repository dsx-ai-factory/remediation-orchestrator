-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

alter table node_history
rename column node_id to hostname;

---- create above / drop below ----

alter table node_history
rename column hostname to node_id;
