-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

ALTER TABLE kubernetes_nodes
ADD COLUMN domain_label text NOT NULL DEFAULT '';

---- create above / drop below ----

ALTER TABLE kubernetes_nodes
DROP COLUMN IF EXISTS domain_label;
