-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Up migration: Create immutable helper and update the generation expression

-- Function to compute SHA256 hash of text after converting to UTF8
create or replace function immutable_sha256_hex(text_input text)
returns text as $$
begin
    return encode(sha256(convert_to(text_input, 'UTF8')), 'hex');
end;
$$ language plpgsql immutable;

-- Drop the old column definition
alter table scripts
drop column contents_sha256;

-- Add the column back using the immutable function
alter table scripts
add column contents_sha256 text not null generated always as (immutable_sha256_hex(contents)) stored;


---- create above / drop below ----


-- Down migration: Revert the generation expression and drop the helper function

-- Drop the column definition using the helper function
alter table scripts
drop column contents_sha256;

-- Add the column back using the original bytea cast expression
alter table scripts
add column contents_sha256 text not null generated always as (encode(sha256(contents::bytea), 'hex')) stored;

-- Drop the helper function
drop function if exists immutable_sha256_hex(text);
