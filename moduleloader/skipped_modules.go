// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)

const (
	// metricConfiguredModuleSkippedTotal counts the tables in a tenant's
	// config whose module the tenant build did not load, by kind. The HTTP mux
	// build reports once per config version, so its series stay flat. Query
	// for any series, since increase() reads a flat one as zero.
	metricConfiguredModuleSkippedTotal = "maestro_configured_module_skipped_total"

	// skippedModuleLogInterval spaces the error log for one tenant's module.
	// The schedule sync finds the same skip on every run, and an hour keeps it
	// in the logs without repeating it each run. The counter counts every one.
	skippedModuleLogInterval = time.Hour

	skipSourceHTTPMux      = "http_mux"
	skipSourceScheduleSync = "schedule_sync"

	// skipKindNotConfigured is a skip nobody decided on, such as a missing
	// dependency or setting.
	skipKindNotConfigured = "not_configured"
	// skipKindSingleTenantOnly is a module tenant runtimes skip by design,
	// because it runs only under the single-tenant loader. It is the one kind
	// that is counted and not logged.
	skipKindSingleTenantOnly = "single_tenant_only"
	// skipKindUnrecognized is a table no spec in the binary has: a typo, a
	// table left from a retired module, or a module whose package is not
	// linked into the binary.
	skipKindUnrecognized = "unrecognized"
)

// errUnrecognizedModuleTable is the reason reported for a table no spec has.
// The tenant loader holds every spec the binary has, extension specs included,
// so the fix is in the config or in the build.
var errUnrecognizedModuleTable = errors.New("no module in this binary has this name; check the table name, remove the table if its module was retired, or link the module's package")

// skippedModule is a table in a tenant's config whose module the build did
// not load: LoadAll skipped the module as not configured, or no spec has the
// table's name.
type skippedModule struct {
	name   string
	reason error
}

func skipKind(reason error) string {
	switch {
	case errors.Is(reason, errUnrecognizedModuleTable):
		return skipKindUnrecognized
	case errors.Is(reason, modules.ErrSingleTenantOnly):
		return skipKindSingleTenantOnly
	default:
		return skipKindNotConfigured
	}
}

// configuredButSkipped returns, sorted by name, the tables in parsed whose
// module the build did not load. LoadAll skips a module that reads as not
// configured without an error, and a table no spec has builds nothing, so
// this is the only trace that a tenant lost either.
func configuredButSkipped(l *modules.Loader, parsed *ParsedTOMLConfig, loaded []modules.ModuleFeatures) []skippedModule {
	built := make(map[string]bool, len(loaded))
	for _, features := range loaded {
		built[features.Name] = true
	}
	var skipped []skippedModule
	for _, name := range slices.Sorted(maps.Keys(parsed.modules)) {
		if built[name] {
			continue
		}
		reason := errUnrecognizedModuleTable
		if l.Has(name) {
			// The loader caches the skip, so this returns the error it skipped on.
			_, reason = l.LoadByName(name)
		}
		skipped = append(skipped, skippedModule{name: name, reason: reason})
	}
	return skipped
}

type skipLogKey struct{ tenant, module, source string }

// skipReporter logs and counts the configured modules a tenant build skipped.
// It counts every report, labelled by kind, and logs not_configured and
// unrecognized skips at Error, rate limited per tenant, module and source. A
// single-tenant-only skip is by design, so it is counted and not logged.
type skipReporter struct {
	logger     *slog.Logger
	counter    metric.Int64Counter
	now        func() time.Time
	mu         sync.Mutex
	lastLogged map[skipLogKey]time.Time
}

func newSkipReporter(logger *slog.Logger, meter metric.Meter) *skipReporter {
	counter, err := meter.Int64Counter(
		metricConfiguredModuleSkippedTotal,
		metric.WithDescription("Tables in a tenant's config whose module the tenant build did not load, by kind: not_configured, single_tenant_only or unrecognized."),
	)
	if err != nil {
		logger.Warn("failed to register the skipped configured module counter", "error", err)
	}
	return &skipReporter{logger: logger, counter: counter, now: time.Now, lastLogged: map[skipLogKey]time.Time{}}
}

// report records skipped for the tenant labelled metricTenant. source names
// the build that found the skips.
func (r *skipReporter) report(ctx context.Context, metricTenant, source string, skipped []skippedModule) {
	for _, s := range skipped {
		kind := skipKind(s.reason)
		r.counter.Add(ctx, 1, metric.WithAttributes(
			attribute.String("module", s.name),
			attribute.String("tenant", metricTenant),
			attribute.String("source", source),
			attribute.String("kind", kind),
		))
		if kind != skipKindSingleTenantOnly && r.shouldLog(skipLogKey{tenant: metricTenant, module: s.name, source: source}) {
			// slog writes the call site under "source" when AddSource is on, so the
			// build goes under skip_source.
			r.logger.Error("configured module skipped for tenant", "tenant", metricTenant, "module", s.name, "skip_source", source, "kind", kind, "error", s.reason)
		}
	}
}

func (r *skipReporter) shouldLog(key skipLogKey) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if last, ok := r.lastLogged[key]; ok && now.Sub(last) < skippedModuleLogInterval {
		return false
	}
	r.lastLogged[key] = now
	return true
}
