-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

---- tern: disable-tx ----

-- Every identifier a fitness decision names a unit by, as TARGET_ID_TYPE:target_id: the
-- subject's and each member's, nested members included. It lets the decisions a unit took
-- part in be found the way its records and dispatch messages are, while subject_identifiers
-- still finds the decisions about the unit itself. It is NULL on a decision kept before
-- this column was added.
ALTER TABLE fitness_decision_records ADD COLUMN IF NOT EXISTS target_identifiers TEXT[];

-- A failed concurrent build leaves an invalid same-name index that IF NOT EXISTS would
-- accept, so it is dropped first to make retries converge.
DROP INDEX CONCURRENTLY IF EXISTS idx_fitness_decision_records_target_identifiers;

CREATE INDEX CONCURRENTLY idx_fitness_decision_records_target_identifiers
    ON fitness_decision_records USING GIN (tenant_uuid, target_identifiers);

---- create above / drop below ----

---- tern: disable-tx ----

DROP INDEX CONCURRENTLY IF EXISTS idx_fitness_decision_records_target_identifiers;

ALTER TABLE fitness_decision_records DROP COLUMN IF EXISTS target_identifiers;
