-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Open the phase vocabulary. These columns were typed on a closed enum, so adding a
-- phase name required a schema migration -- which makes a per-pipeline phase set
-- impossible. TEXT plus a non-empty CHECK keeps the vocabulary open rather than
-- unbounded: the enum made the empty string unrepresentable by construction and
-- nothing else does.
--
-- The enum type is deliberately not dropped: old rows and concurrently deploying
-- binaries still reference it, and the down-migration needs it. Dropping is a
-- follow-up once nothing references it.
--
-- Each column drops its default before the type change and re-sets it afterwards,
-- rather than relying on the default being re-parsed against the new type.

ALTER TABLE screentest_pipeline_node_transitions
    ALTER COLUMN phase DROP DEFAULT;
ALTER TABLE screentest_pipeline_node_transitions
    ALTER COLUMN phase TYPE TEXT USING phase::text;
ALTER TABLE screentest_pipeline_node_transitions
    ALTER COLUMN phase SET DEFAULT 'NONE';
ALTER TABLE screentest_pipeline_node_transitions
    ADD CONSTRAINT chk_screentest_pipeline_node_transitions_phase_not_empty
    CHECK (phase <> '');

ALTER TABLE screentest_pipeline_node_state
    ALTER COLUMN current_phase DROP DEFAULT;
ALTER TABLE screentest_pipeline_node_state
    ALTER COLUMN current_phase TYPE TEXT USING current_phase::text;
ALTER TABLE screentest_pipeline_node_state
    ALTER COLUMN current_phase SET DEFAULT 'NONE';
ALTER TABLE screentest_pipeline_node_state
    ADD CONSTRAINT chk_screentest_pipeline_node_state_current_phase_not_empty
    CHECK (current_phase <> '');

ALTER TABLE screentest_pipeline_node_state
    ALTER COLUMN next_step DROP DEFAULT;
ALTER TABLE screentest_pipeline_node_state
    ALTER COLUMN next_step TYPE TEXT USING next_step::text;
ALTER TABLE screentest_pipeline_node_state
    ALTER COLUMN next_step SET DEFAULT 'NONE';
ALTER TABLE screentest_pipeline_node_state
    ADD CONSTRAINT chk_screentest_pipeline_node_state_next_step_not_empty
    CHECK (next_step <> '');

ALTER TABLE screentest_pipeline_domain_threshold_overrides
    ALTER COLUMN phase TYPE TEXT USING phase::text;
ALTER TABLE screentest_pipeline_domain_threshold_overrides
    ADD CONSTRAINT chk_screentest_pipeline_domain_threshold_overrides_phase_not_empty
    CHECK (phase <> '');

---- create above / drop below ----

-- The reverse cast only succeeds while every stored value is still one of the enum's
-- five labels. Once a pipeline writes a phase name the enum never had, this migration
-- can no longer be rolled back and the rows must be reconciled first.

ALTER TABLE screentest_pipeline_domain_threshold_overrides
    DROP CONSTRAINT chk_screentest_pipeline_domain_threshold_overrides_phase_not_empty;
ALTER TABLE screentest_pipeline_domain_threshold_overrides
    ALTER COLUMN phase TYPE screentest_pipeline_phase_type
    USING phase::screentest_pipeline_phase_type;

ALTER TABLE screentest_pipeline_node_state
    DROP CONSTRAINT chk_screentest_pipeline_node_state_next_step_not_empty;
ALTER TABLE screentest_pipeline_node_state
    ALTER COLUMN next_step DROP DEFAULT;
ALTER TABLE screentest_pipeline_node_state
    ALTER COLUMN next_step TYPE screentest_pipeline_phase_type
    USING next_step::screentest_pipeline_phase_type;
ALTER TABLE screentest_pipeline_node_state
    ALTER COLUMN next_step SET DEFAULT 'NONE';

ALTER TABLE screentest_pipeline_node_state
    DROP CONSTRAINT chk_screentest_pipeline_node_state_current_phase_not_empty;
ALTER TABLE screentest_pipeline_node_state
    ALTER COLUMN current_phase DROP DEFAULT;
ALTER TABLE screentest_pipeline_node_state
    ALTER COLUMN current_phase TYPE screentest_pipeline_phase_type
    USING current_phase::screentest_pipeline_phase_type;
ALTER TABLE screentest_pipeline_node_state
    ALTER COLUMN current_phase SET DEFAULT 'NONE';

ALTER TABLE screentest_pipeline_node_transitions
    DROP CONSTRAINT chk_screentest_pipeline_node_transitions_phase_not_empty;
ALTER TABLE screentest_pipeline_node_transitions
    ALTER COLUMN phase DROP DEFAULT;
ALTER TABLE screentest_pipeline_node_transitions
    ALTER COLUMN phase TYPE screentest_pipeline_phase_type
    USING phase::screentest_pipeline_phase_type;
ALTER TABLE screentest_pipeline_node_transitions
    ALTER COLUMN phase SET DEFAULT 'NONE';
