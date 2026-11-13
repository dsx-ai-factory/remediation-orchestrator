// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// Activities holds the durable key-value store's database access.
type Activities struct {
	pool *pgxpool.Pool
}

// NewActivities creates a new activities instance.
func NewActivities(pool *pgxpool.Pool) *Activities {
	return &Activities{pool: pool}
}

// Get returns the value stored at (collection, key) for the request's tenant.
func (a *Activities) Get(ctx context.Context, args GetArgs) (*GetResult, error) {
	if err := validateKey(args.Collection, args.Key); err != nil {
		return nil, err
	}
	if a.pool == nil {
		return nil, fmt.Errorf("kv: database pool not configured")
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	var result GetResult
	var raw []byte
	err := a.pool.QueryRow(ctx,
		`SELECT value, updated_at FROM kv_stores WHERE tenant_uuid = @tenant_uuid AND collection = @collection AND key = @key`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "collection": args.Collection, "key": args.Key},
	).Scan(&raw, &result.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return &GetResult{Found: false}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("kv: get %s/%s: %w", args.Collection, args.Key, err)
	}
	if err := json.Unmarshal(raw, &result.Value); err != nil {
		return nil, fmt.Errorf("kv: get %s/%s: decode value: %w", args.Collection, args.Key, err)
	}
	result.Found = true
	return &result, nil
}

// Exists reports whether a value is stored at (collection, key) for the
// request's tenant.
func (a *Activities) Exists(ctx context.Context, args ExistsArgs) (*ExistsResult, error) {
	if err := validateKey(args.Collection, args.Key); err != nil {
		return nil, err
	}
	if a.pool == nil {
		return nil, fmt.Errorf("kv: database pool not configured")
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	var exists bool
	err := a.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM kv_stores WHERE tenant_uuid = @tenant_uuid AND collection = @collection AND key = @key)`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "collection": args.Collection, "key": args.Key},
	).Scan(&exists)
	if err != nil {
		return nil, fmt.Errorf("kv: exists %s/%s: %w", args.Collection, args.Key, err)
	}
	return &ExistsResult{Exists: exists}, nil
}

// Set upserts a value at (collection, key) for the request's tenant. Repeated
// calls with the same value are idempotent, and the last write wins.
func (a *Activities) Set(ctx context.Context, args SetArgs) (*OpResult, error) {
	if err := validateKey(args.Collection, args.Key); err != nil {
		return nil, err
	}
	if a.pool == nil {
		return nil, fmt.Errorf("kv: database pool not configured")
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	if !json.Valid(args.Value) {
		return nil, invalidArgumentError(fmt.Errorf("kv: value must be valid JSON"))
	}

	_, err := a.pool.Exec(ctx,
		`INSERT INTO kv_stores (tenant_uuid, collection, key, value, updated_at)
		 VALUES (@tenant_uuid, @collection, @key, @value::jsonb, now())
		 ON CONFLICT (tenant_uuid, collection, key)
		 DO UPDATE SET value = @value::jsonb, updated_at = now()`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "collection": args.Collection, "key": args.Key, "value": string(args.Value)},
	)
	if err != nil {
		return nil, fmt.Errorf("kv: set %s/%s: %w", args.Collection, args.Key, err)
	}
	return &OpResult{Success: true}, nil
}

// Delete removes the value at (collection, key). Deleting a missing key succeeds.
func (a *Activities) Delete(ctx context.Context, args DeleteArgs) (*OpResult, error) {
	if err := validateKey(args.Collection, args.Key); err != nil {
		return nil, err
	}
	if a.pool == nil {
		return nil, fmt.Errorf("kv: database pool not configured")
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	_, err := a.pool.Exec(ctx,
		`DELETE FROM kv_stores WHERE tenant_uuid = @tenant_uuid AND collection = @collection AND key = @key`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "collection": args.Collection, "key": args.Key},
	)
	if err != nil {
		return nil, fmt.Errorf("kv: delete %s/%s: %w", args.Collection, args.Key, err)
	}
	return &OpResult{Success: true}, nil
}

const (
	maxListLimit        = 1000
	maxListPayloadBytes = 1 << 20
)

// List returns one page of key/value pairs in a collection whose key starts
// with prefix, ordered by key. An empty prefix lists the whole collection. The
// page is capped by item count; when more rows remain, ListResult.NextCursor
// holds the key to resume from via ListArgs.After.
func (a *Activities) List(ctx context.Context, args ListArgs) (*ListResult, error) {
	if err := validateCollection(args.Collection); err != nil {
		return nil, err
	}
	if a.pool == nil {
		return nil, fmt.Errorf("kv: database pool not configured")
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	limit, err := normalizeListLimit(args.Limit)
	if err != nil {
		return nil, err
	}

	pattern := escapeLikePrefix(args.Prefix) + "%"
	namedArgs := pgx.NamedArgs{"tenant_uuid": tenantUUID, "collection": args.Collection, "pattern": pattern}
	query := `SELECT key, value, updated_at FROM kv_stores
		 WHERE tenant_uuid = @tenant_uuid AND collection = @collection AND key LIKE @pattern ESCAPE '\'`
	if args.After != "" {
		namedArgs["after"] = args.After
		query += ` AND key > @after`
	}
	// Fetch one extra row to detect whether another page follows.
	namedArgs["limit"] = limit + 1
	query += ` ORDER BY key LIMIT @limit`

	rows, err := a.pool.Query(ctx, query, namedArgs)
	if err != nil {
		return nil, fmt.Errorf("kv: list %s: %w", args.Collection, err)
	}
	// Value is jsonb, so scan it as raw bytes and JSON-decode into the any field.
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ListItem, error) {
		var item ListItem
		var raw []byte
		if scanErr := row.Scan(&item.Key, &raw, &item.UpdatedAt); scanErr != nil {
			return ListItem{}, scanErr
		}
		if decodeErr := json.Unmarshal(raw, &item.Value); decodeErr != nil {
			return ListItem{}, fmt.Errorf("decode value for key %s: %w", item.Key, decodeErr)
		}
		return item, nil
	})
	if err != nil {
		return nil, fmt.Errorf("kv: list %s: %w", args.Collection, err)
	}

	var nextCursor string
	if len(items) > limit {
		items = items[:limit]
		nextCursor = items[limit-1].Key
	}
	result := &ListResult{Items: items, Count: len(items), NextCursor: nextCursor}
	encoded, err := json.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("kv: list %s: encode result: %w", args.Collection, err)
	}
	if len(encoded) > maxListPayloadBytes {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("kv: list result is too large (%d bytes, max %d); use a smaller limit", len(encoded), maxListPayloadBytes),
			"ResultTooLarge",
			nil,
		)
	}
	return result, nil
}

func normalizeListLimit(limit int) (int, error) {
	if limit < 0 {
		return 0, invalidArgumentError(fmt.Errorf("kv: limit must not be negative"))
	}
	if limit == 0 || limit > maxListLimit {
		return maxListLimit, nil
	}
	return limit, nil
}

const (
	maxCollectionLen = 256
	maxKeyLen        = 512

	// reservedCollectionPrefix marks collections that other modules write with direct SQL
	// (for example OCI termination journals). Scripts must not read or write them through kv,
	// or they could overwrite records that carry audited recovery state.
	reservedCollectionPrefix = "_"
)

func validateCollection(collection string) error {
	if collection == "" {
		return invalidArgumentError(fmt.Errorf("kv: collection is required"))
	}
	if len(collection) > maxCollectionLen {
		return invalidArgumentError(fmt.Errorf("kv: collection is too long (%d bytes, max %d)", len(collection), maxCollectionLen))
	}
	if strings.HasPrefix(collection, reservedCollectionPrefix) {
		return invalidArgumentError(fmt.Errorf("kv: collection names starting with %q are reserved", reservedCollectionPrefix))
	}
	return nil
}

func validateKey(collection, key string) error {
	if err := validateCollection(collection); err != nil {
		return err
	}
	if key == "" {
		return invalidArgumentError(fmt.Errorf("kv: key is required"))
	}
	if len(key) > maxKeyLen {
		return invalidArgumentError(fmt.Errorf("kv: key is too long (%d bytes, max %d)", len(key), maxKeyLen))
	}
	return nil
}

func invalidArgumentError(err error) error {
	return temporal.NewNonRetryableApplicationError(err.Error(), "InvalidArgument", err)
}

// escapeLikePrefix escapes LIKE metacharacters so a prefix is matched literally.
func escapeLikePrefix(prefix string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix)
}
