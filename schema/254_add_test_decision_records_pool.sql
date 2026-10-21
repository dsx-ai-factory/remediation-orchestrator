-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- The pool a record's tests ran on, a Slurm cluster or a Kubernetes node pool, which
-- producers name in the record's location.pool. The key is optional, so a record may lack
-- it and the columns are nullable. Ingest keeps only non-empty strings there; records kept
-- before this change take the same from their documents.
ALTER TABLE test_decision_records ADD COLUMN pool_name TEXT, ADD COLUMN pool_type TEXT;
UPDATE test_decision_records
SET pool_name = document->'location'->'pool'->>'name'
WHERE jsonb_typeof(document->'location'->'pool'->'name') = 'string'
    AND document->'location'->'pool'->>'name' <> '';
UPDATE test_decision_records
SET pool_type = document->'location'->'pool'->>'type'
WHERE jsonb_typeof(document->'location'->'pool'->'type') = 'string'
    AND document->'location'->'pool'->>'type' <> '';

---- create above / drop below ----

ALTER TABLE test_decision_records DROP COLUMN pool_type, DROP COLUMN pool_name;
