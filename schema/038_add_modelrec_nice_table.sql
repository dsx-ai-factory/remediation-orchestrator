-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

CREATE TABLE model_recommendations (
    id SERIAL PRIMARY KEY,
    filepath varchar(255) NOT NULL,
    prompt TEXT NOT NULL,
    model_name varchar(255) NOT NULL,
    llm_summary TEXT NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE DEFAULT NOW()
);

---- create above / drop below ----

DROP TABLE IF EXISTS model_recommendations;
