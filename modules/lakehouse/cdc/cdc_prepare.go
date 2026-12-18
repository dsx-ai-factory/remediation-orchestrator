// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

// cdc_prepare.go — the deployment-scoped source-footprint workflows.
//
// The footprint a CDC deployment needs on the source (REPLICA IDENTITY changes
// + the publication) is deliberately split OUT of the cdc-manager into two
// one-shot, operator-triggered workflows so the changes are deliberate,
// observable, and exactly reversible:
//
//   cdc-prepare-source — record prior state, set REPLICA IDENTITY FULL on the
//     minimal set (no-PK tables ∪ cdc_rif_full_tables), create the explicit
//     table-list publication, verify. Run it days before starting the manager
//     in a real environment and watch WAL rate / lock waits in between.
//   cdc-clean-source   — the exact inverse: drop the publication and restore
//     each table's ORIGINAL replica identity from the prior-state artifact
//     (not a blanket DEFAULT).
//
// Runbook order: clean-source (baseline reset, no-op on a virgin env) →
// prepare-source → observe → /cdc/start. The manager itself only VERIFIES the
// footprint (verifySourcePrepared) and fails closed pointing here.
//
// Why RIF is minimal now (the Debezium posture): PostgreSQL only *requires*
// replica identity on published tables without a PK (UPDATE/DELETE on the
// source fail otherwise — which is also why RIF must precede the publication
// below). Unchanged-TOAST columns on ordinary PK tables are handled with a
// sentinel placeholder + view-level resolution (see cdc_decode.go /
// ensureView), not with fleet-wide REPLICA IDENTITY FULL — full identity logs
// the entire detoasted old row into WAL on every UPDATE, which on the prod
// cluster was measured at ~11 GB/day.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/workflow"
)

const (
	CDCPrepareSourceWorkflowName = "lakehouse/cdc_prepare_source"
	CDCCleanSourceWorkflowName   = "lakehouse/cdc_clean_source"
	cdcPrepareSourceWorkflowID   = "cdc-prepare-source"
	cdcCleanSourceWorkflowID     = "cdc-clean-source"
	cdcPriorStateFile            = "cdc_source_prior_state.json"
	cdcAlterLockTimeout          = "2s" // per-table ALTER lock budget
	cdcAlterRetries              = 5
)

// cdcPriorIdentity is one table's replica identity before prepare-source
// touched it: relreplident ('d' default | 'n' nothing | 'f' full | 'i' index)
// plus the index name when 'i'.
type cdcPriorIdentity struct {
	Replident string `json:"replident"`
	Index     string `json:"index,omitempty"`
}

// cdcSourcePriorState is the artifact clean-source restores from. Entries are
// recorded once, before the first mutation of that table — re-running
// prepare-source never overwrites them with already-mutated state.
type cdcSourcePriorState struct {
	SavedAt string                      `json:"saved_at"`
	Tables  map[string]cdcPriorIdentity `json:"tables"`
	// SystemID binds the artifact to one PostgreSQL cluster
	// (pg_control_system().system_identifier): restoring another source's
	// artifact would ALTER tables that source never had recorded. Empty in
	// legacy artifacts written before the binding existed.
	SystemID string `json:"system_id,omitempty"`
}

// readPriorState / writePriorState persist the artifact on the CDC state
// store (durability — an atomic PUT on the S3 store — is the
// store's contract; losing the artifact silently would turn clean-source's
// exact restore into a blanket revert).
func (c *cdcController) readPriorState(ctx context.Context) (*cdcSourcePriorState, error) {
	cs, err := c.store(ctx)
	if err != nil {
		return nil, err
	}
	data, err := cs.readState(ctx, cdcPriorStateFile)
	if err != nil || data == nil {
		return nil, err
	}
	var st cdcSourcePriorState
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("corrupt prior-state artifact %s in %s: %w", cdcPriorStateFile, cs.where(), err)
	}
	return &st, nil
}

func (c *cdcController) writePriorState(ctx context.Context, st *cdcSourcePriorState) error {
	cs, err := c.store(ctx)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return cs.writeState(ctx, cdcPriorStateFile, data)
}

// currentIdentity reads a table's replica identity and, when it is USING
// INDEX, the index name.
func currentIdentity(ctx context.Context, pool *pgxpool.Pool, table string) (cdcPriorIdentity, error) {
	var id cdcPriorIdentity
	err := pool.QueryRow(ctx, `
		SELECT c.relreplident::text, COALESCE(i.relname, '')
		FROM pg_class c
		LEFT JOIN pg_index x ON x.indrelid = c.oid AND x.indisreplident
		LEFT JOIN pg_class i ON i.oid = x.indexrelid
		WHERE c.oid = ('public.' || $1)::regclass`, table).Scan(&id.Replident, &id.Index)
	if err != nil {
		return id, fmt.Errorf("read replica identity of %s: %w", table, err)
	}
	return id, nil
}

// alterWithLockRetry runs one ALTER TABLE inside its own transaction with a
// short lock_timeout, retrying with backoff. Per-table short transactions —
// never one transaction across many tables — so a long-running query on one
// table can only stall that table's ALTER, not pile up ACCESS EXCLUSIVE locks
// across already-altered tables.
func alterWithLockRetry(ctx context.Context, pool *pgxpool.Pool, stmt string) error {
	var lastErr error
	for attempt := 1; attempt <= cdcAlterRetries; attempt++ {
		tx, err := pool.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, fmt.Sprintf("SET LOCAL lock_timeout = '%s'", cdcAlterLockTimeout)); err == nil {
			_, err = tx.Exec(ctx, stmt)
		}
		if err == nil {
			if err = tx.Commit(ctx); err == nil {
				return nil
			}
		} else {
			_ = tx.Rollback(ctx)
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt) * time.Second):
		}
	}
	return fmt.Errorf("%s: gave up after %d lock-timeout attempts: %w", stmt, cdcAlterRetries, lastErr)
}

// guardNoActiveRun refuses footprint changes while a run exists: a manifest or
// a slot that can still stream means a pipeline is bootstrapped/streaming, and
// swapping the publication or identities under it would corrupt the stream.
// POST /lakehouse/cdc/stop (full teardown) first. A slot invalidated to
// wal_status=lost streams nothing and is treated as absent.
func (c *cdcController) guardNoActiveRun(ctx context.Context) error {
	m, err := c.manifest(ctx)
	if err != nil {
		return fmt.Errorf("read manifest: %w", err)
	}
	if m != nil {
		return fmt.Errorf("a run manifest exists in the CDC state store — POST /lakehouse/cdc/stop (full teardown) before changing the source footprint")
	}
	obs, err := slotObservation(ctx, c.pool, c.mc.CDCSlotName)
	if err != nil {
		return err
	}
	if obs.exists && obs.walStatus == "lost" {
		// PostgreSQL invalidated the slot (a failover or a node cycle removed its
		// WAL): it can never stream again, so it is a remnant, not a run, and
		// must not block the footprint change; the next bootstrap or repair
		// drops it when it creates its own slot.
		c.logger.Warn("prepare-source: the replication slot exists but is lost; treating it as absent",
			slog.String("slot", c.mc.CDCSlotName))
		return nil
	}
	if obs.exists {
		return fmt.Errorf("replication slot %q exists — POST /lakehouse/cdc/stop (full teardown) before changing the source footprint", c.mc.CDCSlotName)
	}
	return nil
}

// rifTargets computes the minimal REPLICA IDENTITY FULL set: tables whose
// dedup key is not a primary key (PostgreSQL rejects UPDATE/DELETE on
// published tables without a replica identity) plus explicit
// cdc_rif_full_tables overrides (e.g. a table whose TOAST-resolving view
// proves too slow).
func (c *cdcController) rifTargets(ctx context.Context, tables []string) ([]string, error) {
	inScope := make(map[string]bool, len(tables))
	targets := make([]string, 0, 8)
	for _, t := range tables {
		inScope[t] = true
		_, _, needsRIF, err := resolveTableKey(ctx, c.pool, t)
		if err != nil {
			return nil, err
		}
		if needsRIF {
			targets = append(targets, t)
		}
	}
	for _, t := range c.mc.CDCRIFFullTables {
		if !inScope[t] {
			return nil, fmt.Errorf("cdc_rif_full_tables entry %q is not an in-scope table", t)
		}
		if !slices.Contains(targets, t) {
			targets = append(targets, t)
		}
	}
	return targets, nil
}

// prepareSource applies the source footprint: prior-state artifact first, then
// RIF on the minimal set, then the explicit-list publication (RIF strictly
// before publication — publishing a no-PK table without replica identity makes
// UPDATE/DELETE fail on the source itself), then verification.
func (c *cdcController) prepareSource(ctx context.Context) error {
	srcPool, err := c.srcQueryPool(ctx)
	if err != nil {
		return err
	}
	defer srcPool.Close()
	c.pool = srcPool

	if err = c.guardNoActiveRun(ctx); err != nil {
		return err
	}
	tables, err := c.resolveTableList(ctx)
	if err != nil {
		return err
	}
	targets, err := c.rifTargets(ctx, tables)
	if err != nil {
		return err
	}

	// Record prior state BEFORE any mutation; never overwrite an existing entry.
	st, err := c.readPriorState(ctx)
	if err != nil {
		return err
	}
	var systemID string
	if err = c.pool.QueryRow(ctx, "SELECT system_identifier::text FROM pg_control_system()").Scan(&systemID); err != nil {
		return fmt.Errorf("read system identifier: %w", err)
	}
	changedArtifact := false
	if st == nil {
		// ALWAYS persist an artifact, even when this run records zero changes
		// (review thread 6646e5): a missing artifact must never be ambiguous
		// between "first deploy, nothing recorded" and "state lost" — the
		// distinction is what lets clean-source fail closed instead of
		// guessing.
		st = &cdcSourcePriorState{Tables: map[string]cdcPriorIdentity{}, SystemID: systemID}
		changedArtifact = true
	}
	switch st.SystemID {
	case systemID:
	case "": // legacy artifact predating source binding — adopt in place
		st.SystemID = systemID
		changedArtifact = true
	default:
		return fmt.Errorf("prior-state artifact belongs to source cluster %s but this source is %s — refusing to mix per-source state", st.SystemID, systemID)
	}
	for _, t := range targets {
		if _, recorded := st.Tables[t]; recorded {
			continue
		}
		id, ierr := currentIdentity(ctx, c.pool, t)
		if ierr != nil {
			return ierr
		}
		st.Tables[t] = id
		changedArtifact = true
	}
	if changedArtifact {
		st.SavedAt = time.Now().UTC().Format(time.RFC3339)
		if err = c.writePriorState(ctx, st); err != nil {
			return fmt.Errorf("write prior-state artifact: %w", err)
		}
	}

	for _, t := range targets {
		id, ierr := currentIdentity(ctx, c.pool, t)
		if ierr != nil {
			return ierr
		}
		if id.Replident == "f" {
			continue
		}
		if err = alterWithLockRetry(ctx, c.pool,
			fmt.Sprintf("ALTER TABLE public.%s REPLICA IDENTITY FULL", t)); err != nil {
			return err
		}
		c.logger.Info("prepare-source: set REPLICA IDENTITY FULL",
			slog.String("table", t), slog.String("prior", id.Replident))
	}

	// Explicit table list ALWAYS (FOR ALL TABLES needs superuser and silently
	// auto-includes future tables; explicit-list scope changes go through a
	// prepare-source re-run instead). Drop+recreate is safe here: the guard
	// above proved no slot/stream exists.
	if _, err = c.pool.Exec(ctx, fmt.Sprintf("DROP PUBLICATION IF EXISTS %s", c.mc.CDCPublicationName)); err != nil {
		return fmt.Errorf("drop publication: %w", err)
	}
	qualified := make([]string, len(tables))
	for i, t := range tables {
		qualified[i] = "public." + t
	}
	if _, err = c.pool.Exec(ctx, fmt.Sprintf("CREATE PUBLICATION %s FOR TABLE %s",
		c.mc.CDCPublicationName, strings.Join(qualified, ", "))); err != nil {
		return fmt.Errorf("create publication: %w", err)
	}

	if err = c.verifySourcePrepared(ctx, tables); err != nil {
		return fmt.Errorf("post-prepare verification failed: %w", err)
	}
	c.logger.Info("prepare-source: source footprint ready",
		slog.Int("published_tables", len(tables)), slog.Any("rif_full", targets))
	return nil
}

// cleanSource is the exact inverse: drop the publication and restore each
// table's original replica identity from the artifact. Without an artifact
// (pre-artifact deployments) it falls back to reverting every FULL public
// table to DEFAULT, with a warning.
func (c *cdcController) cleanSource(ctx context.Context) error {
	srcPool, err := c.srcQueryPool(ctx)
	if err != nil {
		return err
	}
	defer srcPool.Close()
	c.pool = srcPool

	if err = c.guardNoActiveRun(ctx); err != nil {
		return err
	}

	if _, err = c.pool.Exec(ctx, fmt.Sprintf("DROP PUBLICATION IF EXISTS %s", c.mc.CDCPublicationName)); err != nil {
		return fmt.Errorf("drop publication: %w", err)
	}
	c.logger.Info("clean-source: dropped publication", slog.String("publication", c.mc.CDCPublicationName))

	st, err := c.readPriorState(ctx)
	if err != nil {
		return err
	}
	if st == nil {
		// Fail closed (review thread 6646e5). The old blanket fallback
		// reverted EVERY FULL table to DEFAULT — but prepare-source now
		// persists an artifact on every run (including an empty one), so a
		// missing artifact means either prepare-source never ran here (there
		// is nothing to restore) or per-source state was lost (guessing
		// would ALTER tables CDC never recorded, e.g. someone else's logical
		// replication setup).
		return fmt.Errorf("clean-source: no prior-state artifact — refusing blanket replica-identity changes; if replica identities need manual restoration, ALTER the specific tables directly")
	}
	if st.SystemID != "" {
		var systemID string
		if err = c.pool.QueryRow(ctx, "SELECT system_identifier::text FROM pg_control_system()").Scan(&systemID); err != nil {
			return fmt.Errorf("read system identifier: %w", err)
		}
		if st.SystemID != systemID {
			return fmt.Errorf("clean-source: prior-state artifact belongs to source cluster %s but this source is %s — refusing to restore another source's state", st.SystemID, systemID)
		}
	} else {
		c.logger.Warn("clean-source: legacy prior-state artifact without source binding — proceeding (recorded tables only)")
	}

	for t, prior := range st.Tables {
		cur, ierr := currentIdentity(ctx, c.pool, t)
		if ierr != nil {
			// Only a genuinely dropped table may be skipped — its identity is
			// moot. Every OTHER error (transient connection blip, lock timeout)
			// must fail the restore: skipping would fall through to the
			// artifact deletion below and destroy the only record of the
			// table's prior identity, leaving it stuck at FULL forever.
			var pgErr *pgconn.PgError
			if errors.As(ierr, &pgErr) && pgErr.Code == "42P01" { // undefined_table
				c.logger.Warn("clean-source: table no longer exists; nothing to restore", slog.String("table", t))
				continue
			}
			return fmt.Errorf("clean-source: read current replica identity of %s (artifact kept; retry): %w", t, ierr)
		}
		if cur.Replident == prior.Replident {
			continue
		}
		var stmt string
		switch prior.Replident {
		case "d":
			stmt = fmt.Sprintf("ALTER TABLE public.%s REPLICA IDENTITY DEFAULT", t)
		case "n":
			stmt = fmt.Sprintf("ALTER TABLE public.%s REPLICA IDENTITY NOTHING", t)
		case "i":
			if prior.Index == "" {
				return fmt.Errorf("artifact says %s used REPLICA IDENTITY USING INDEX but records no index name", t)
			}
			stmt = fmt.Sprintf("ALTER TABLE public.%s REPLICA IDENTITY USING INDEX %s", t, prior.Index)
		case "f":
			stmt = fmt.Sprintf("ALTER TABLE public.%s REPLICA IDENTITY FULL", t)
		default:
			return fmt.Errorf("artifact has unknown replident %q for %s", prior.Replident, t)
		}
		if err = alterWithLockRetry(ctx, c.pool, stmt); err != nil {
			return err
		}
		c.logger.Info("clean-source: restored replica identity",
			slog.String("table", t), slog.String("restored_to", prior.Replident))
	}
	if cs, cerr := c.store(ctx); cerr != nil {
		return cerr
	} else if err = cs.deleteState(ctx, cdcPriorStateFile); err != nil {
		return fmt.Errorf("remove prior-state artifact: %w", err)
	}
	c.logger.Info("clean-source: source footprint removed", slog.Int("tables_restored", len(st.Tables)))
	return nil
}

// verifySourcePrepared is the manager's read-only gate (and prepare-source's
// self-check): the publication must exist and cover every in-scope table, and
// every table that requires replica identity must have FULL. Fails closed
// pointing at prepare-source.
func (c *cdcController) verifySourcePrepared(ctx context.Context, tables []string) error {
	var pubExists bool
	if err := c.pool.QueryRow(ctx,
		"SELECT EXISTS (SELECT 1 FROM pg_publication WHERE pubname=$1)", c.mc.CDCPublicationName).Scan(&pubExists); err != nil {
		return fmt.Errorf("check publication: %w", err)
	}
	if !pubExists {
		return fmt.Errorf("publication %q does not exist — run POST /lakehouse/cdc/prepare-source first", c.mc.CDCPublicationName)
	}
	pubTables := map[string]bool{}
	rows, err := c.pool.Query(ctx,
		"SELECT tablename FROM pg_publication_tables WHERE pubname=$1", c.mc.CDCPublicationName)
	if err != nil {
		return fmt.Errorf("list publication tables: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		if serr := rows.Scan(&t); serr != nil {
			return serr
		}
		pubTables[t] = true
	}
	if rerr := rows.Err(); rerr != nil {
		return rerr
	}
	var missing []string
	for _, t := range tables {
		if !pubTables[t] {
			missing = append(missing, t)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("publication %q is missing %d in-scope table(s) (e.g. %v) — re-run POST /lakehouse/cdc/prepare-source", c.mc.CDCPublicationName, len(missing), head(missing, 5))
	}
	// Exact equality, not subset (review thread 2decac88): EXTRA members are
	// as dangerous as missing ones — an out-of-scope table still reaches the
	// shared decoder, where its TRUNCATE fail-closes the whole stream and its
	// unsupported changes can stop all selected replication.
	inScope := make(map[string]bool, len(tables))
	for _, t := range tables {
		inScope[t] = true
	}
	var extra []string
	for t := range pubTables {
		if !inScope[t] {
			extra = append(extra, t)
		}
	}
	if len(extra) > 0 {
		slices.Sort(extra)
		return fmt.Errorf("publication %q contains %d table(s) outside the configured scope (e.g. %v) — a scope shrink requires re-running POST /lakehouse/cdc/prepare-source", c.mc.CDCPublicationName, len(extra), head(extra, 5))
	}
	targets, err := c.rifTargets(ctx, tables)
	if err != nil {
		return err
	}
	for _, t := range targets {
		id, ierr := currentIdentity(ctx, c.pool, t)
		if ierr != nil {
			return ierr
		}
		if id.Replident != "f" {
			return fmt.Errorf("table %s requires REPLICA IDENTITY FULL but has %q — run POST /lakehouse/cdc/prepare-source", t, id.Replident)
		}
	}
	return nil
}

func head(s []string, n int) []string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// --- workflows + activities ---------------------------------------------------

func (mod *Service) cdcPrepareSourceWorkflow(ctx workflow.Context) error {
	if _, err := mod.cdcPrepareSourceFn(ctx, cdcNoArgs{}).Get(ctx); err != nil {
		return fmt.Errorf("cdc prepare-source: %w", err)
	}
	return nil
}

func (mod *Service) cdcCleanSourceWorkflow(ctx workflow.Context) error {
	if _, err := mod.cdcCleanSourceFn(ctx, cdcNoArgs{}).Get(ctx); err != nil {
		return fmt.Errorf("cdc clean-source: %w", err)
	}
	return nil
}

func (mod *Service) cdcPrepareSourceActivity(ctx context.Context, _ cdcNoArgs) (*cdcNoResult, error) {
	stop := startActivityHeartbeat(ctx)
	defer stop()
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	if err := ctrl.prepareSource(ctx); err != nil {
		return nil, err
	}
	return &cdcNoResult{}, nil
}

func (mod *Service) cdcCleanSourceActivity(ctx context.Context, _ cdcNoArgs) (*cdcNoResult, error) {
	stop := startActivityHeartbeat(ctx)
	defer stop()
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	if err := ctrl.cleanSource(ctx); err != nil {
		return nil, err
	}
	return &cdcNoResult{}, nil
}
