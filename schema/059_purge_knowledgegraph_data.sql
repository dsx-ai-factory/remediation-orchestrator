-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- purge existing kg due to defect in property ordering
-- Truncate both tables together with CASCADE to handle foreign key constraint
TRUNCATE TABLE knowledgegraph_facts RESTART IDENTITY CASCADE;


---- create above / drop below ----


