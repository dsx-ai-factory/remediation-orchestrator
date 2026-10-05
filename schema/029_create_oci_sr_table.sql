-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Create oci_sr table to track all OCI Service Requests (SR) we have created

CREATE TABLE IF NOT EXISTS oci_sr (
    sr_key TEXT NOT NULL,
    title TEXT NULL,
    problem_type TEXT NOT NULL,
    lifecycle_state TEXT NOT NULL,
    lifecycle_details TEXT NOT NULL,
    created_at TIMESTAMPTZ NULL,
    updated_at TIMESTAMPTZ NULL,
    PRIMARY KEY (sr_key)
);

---- create above / drop below ----

DROP TABLE IF EXISTS oci_sr;
