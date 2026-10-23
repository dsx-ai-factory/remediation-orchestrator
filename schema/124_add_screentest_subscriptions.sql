-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

CREATE TABLE screentest_subscriptions (
    user_email CITEXT NOT NULL,
    run_id TEXT NOT NULL REFERENCES screentest_runs(run_id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_email, run_id)
);

CREATE INDEX idx_screentest_subscriptions_run_id ON screentest_subscriptions(run_id);

---- create above / drop below ----

DROP TABLE screentest_subscriptions;
