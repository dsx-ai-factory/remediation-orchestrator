-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Ingest now refuses a record that does not match its schema, so no record is kept with
-- violations, and every record names a correlation_id and a framework. Records kept before
-- this change lose their violations. One kept without a correlation_id or a framework takes
-- the value from its document, or an empty string when the document has none; the document
-- still holds what the producer sent.
ALTER TABLE test_decision_records DROP COLUMN violations;
UPDATE test_decision_records
SET correlation_id = COALESCE(correlation_id, document->>'correlation_id', ''),
    framework_name = COALESCE(framework_name, ''),
    framework_version = COALESCE(framework_version, '')
WHERE correlation_id IS NULL OR framework_name IS NULL OR framework_version IS NULL;
ALTER TABLE test_decision_records
    ALTER COLUMN correlation_id SET NOT NULL,
    ALTER COLUMN framework_name SET NOT NULL,
    ALTER COLUMN framework_version SET NOT NULL;

---- create above / drop below ----

ALTER TABLE test_decision_records
    ALTER COLUMN correlation_id DROP NOT NULL,
    ALTER COLUMN framework_name DROP NOT NULL,
    ALTER COLUMN framework_version DROP NOT NULL;
ALTER TABLE test_decision_records ADD COLUMN violations JSONB NOT NULL DEFAULT '[]';
ALTER TABLE test_decision_records ALTER COLUMN violations DROP DEFAULT;
