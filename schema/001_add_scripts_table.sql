-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

create extension if not exists pgcrypto;

create table scripts(
  id uuid primary key default gen_random_uuid(),

  created_at timestamptz not null default now(),

  name text not null,
  contents text not null,
  contents_sha256 text not null generated always as (encode(sha256(contents::bytea), 'hex')) stored,
  unique (name, contents_sha256)
);

---- create above / drop below ----

drop extension pgcrypto;
drop table scripts;
