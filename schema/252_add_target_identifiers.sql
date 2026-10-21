-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Every identifier a kept document names a target by, as TARGET_ID_TYPE:target_id, so the
-- runs that concern a unit can be found without reading each document. A record names
-- the targets of its results, nested results included; a dispatch message lists only the
-- targets of its invocations, because they ask for the tests a run's records answer, so a
-- COMMAND's targets are not listed. Only identifiers
-- the document itself wrote are listed, never ones inferred from elsewhere. NULL on a row
-- kept before ingest read them.
ALTER TABLE test_decision_records ADD COLUMN target_identifiers TEXT[];

ALTER TABLE test_dispatch_messages ADD COLUMN target_identifiers TEXT[];

---- create above / drop below ----

ALTER TABLE test_dispatch_messages DROP COLUMN IF EXISTS target_identifiers;

ALTER TABLE test_decision_records DROP COLUMN IF EXISTS target_identifiers;
