-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Records no longer supersede one another: a record_id is posted once, and nothing reads
-- supersession_record_ids. A record that names them still holds them in its document.
ALTER TABLE test_decision_records DROP COLUMN supersession_record_ids;

---- create above / drop below ----

ALTER TABLE test_decision_records ADD COLUMN supersession_record_ids TEXT[];
