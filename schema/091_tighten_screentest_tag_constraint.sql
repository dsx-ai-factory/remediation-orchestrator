-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Tighten the screentest_tags value check constraint to match the
-- application-level regex: only letters, numbers, _ . - with an optional
-- single key:value colon separator.  Use NOT VALID so existing rows that
-- may contain now-disallowed characters (e.g. "=") are left untouched;
-- only new inserts/updates are validated.
ALTER TABLE screentest_tags DROP CONSTRAINT screentest_tags_value_check;
ALTER TABLE screentest_tags ADD CONSTRAINT screentest_tags_value_check
  CHECK (
    length(value) <= 128
    AND value ~ '^[A-Za-z0-9_.-]+(:[A-Za-z0-9_.-]+)?$'
    AND value !~ '(^\.+$|^\.+:|:\.+$)'
  ) NOT VALID;

---- create above / drop below ----

-- Restore the original, more permissive constraint.
ALTER TABLE screentest_tags DROP CONSTRAINT screentest_tags_value_check;
ALTER TABLE screentest_tags ADD CONSTRAINT screentest_tags_value_check
  CHECK (value ~ '^[a-zA-Z0-9_.=:-]+$');
