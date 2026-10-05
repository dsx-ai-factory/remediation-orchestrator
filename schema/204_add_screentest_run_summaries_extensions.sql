-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Run-level extensions passthrough for 2.0.x results. The schema's top-level
-- `extensions` object is an open extension point for producer-specific
-- metadata (e.g. structured inventory documents) that fits none of the
-- existing vocabularies (tests / failures / metrics / artifacts). The parser
-- carries it through opaquely, without interpreting it, and it lands here
-- unmodified. NULL means the payload carried no extensions — always the case
-- for 1.0.x results, which have no extensions concept.

ALTER TABLE screentest_run_summaries
    ADD COLUMN extensions JSONB;

---- create above / drop below ----

ALTER TABLE screentest_run_summaries DROP COLUMN extensions;
