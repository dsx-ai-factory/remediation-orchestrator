// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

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
	// metricConfiguredModuleSkippedTotal counts the modules a tenant build
	// skipped as not configured although the tenant's config has their table.
	// The HTTP mux build reports once per config version, so its series stay
	// flat. Query for any series, since increase() reads a flat one as zero.
	metricConfiguredModuleSkippedTotal = "maestro_configured_module_skipped_total"

	// skippedModuleWarnInterval spaces the warning for one tenant's module.
	// The schedule sync finds the same skip on every run, and an hour keeps it
	// in the logs without repeating it each run. The counter counts every one.
	skippedModuleWarnInterval = time.Hour

	skipSourceHTTPMux      = "http_mux"
	skipSourceScheduleSync = "schedule_sync"

	// skipKindNotConfigured is a skip nobody decided on, such as a missing
	// dependency or setting. It is the kind the warning is for.
	skipKindNotConfigured = "not_configured"
	// skipKindSingleTenantOnly is a module tenant runtimes skip by design,
	// because it runs only under the single-tenant loader.
	skipKindSingleTenantOnly = "single_tenant_only"
)

// skippedModule is a module whose table a tenant's config has but which
// LoadAll skipped because it read as not configured, for example because a
// dependency it needs is not configured.
type skippedModule struct {
	name   string
	reason error
}

func skipKind(reason error) string {
	if errors.Is(reason, modules.ErrSingleTenantOnly) {
		return skipKindSingleTenantOnly
	}
	return skipKindNotConfigured
}

// configuredButSkipped returns, sorted by name, the modules with a table in
// parsed that the loader did not build. LoadAll skips such a module without an
// error, so this is the only trace that a tenant lost it. A table with no spec
// belongs to an extension and is left out.
func configuredButSkipped(l *modules.Loader, parsed *ParsedTOMLConfig, loaded []modules.ModuleFeatures) []skippedModule {
	built := make(map[string]bool, len(loaded))
	for _, features := range loaded {
		built[features.Name] = true
	}
	var skipped []skippedModule
	for _, name := range slices.Sorted(maps.Keys(parsed.modules)) {
		if built[name] || !l.Has(name) {
			continue
		}
		// The loader caches the skip, so this returns the error it skipped on.
		_, err := l.LoadByName(name)
		skipped = append(skipped, skippedModule{name: name, reason: err})
	}
	return skipped
}

type skipWarningKey struct{ tenant, module, source string }

// skipReporter logs and counts the configured modules a tenant build skipped.
// It counts every report, labelled by kind, and warns only about
// not_configured skips, rate limited per tenant, module and source. A
// single-tenant-only skip is by design, so it is counted and not warned about.
type skipReporter struct {
	logger     *slog.Logger
	counter    metric.Int64Counter
	now        func() time.Time
	mu         sync.Mutex
	lastWarned map[skipWarningKey]time.Time
}

func newSkipReporter(logger *slog.Logger, meter metric.Meter) *skipReporter {
	counter, err := meter.Int64Counter(
		metricConfiguredModuleSkippedTotal,
		metric.WithDescription("Modules a tenant build skipped as not configured although the tenant's config has their table."),
	)
	if err != nil {
		logger.Warn("failed to register the skipped configured module counter", "error", err)
	}
	return &skipReporter{logger: logger, counter: counter, now: time.Now, lastWarned: map[skipWarningKey]time.Time{}}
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
		if kind == skipKindNotConfigured && r.shouldWarn(skipWarningKey{tenant: metricTenant, module: s.name, source: source}) {
			r.logger.Warn("configured module skipped for tenant", "tenant", metricTenant, "module", s.name, "source", source, "reason", s.reason)
		}
	}
}

func (r *skipReporter) shouldWarn(key skipWarningKey) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if last, ok := r.lastWarned[key]; ok && now.Sub(last) < skippedModuleWarnInterval {
		return false
	}
	r.lastWarned[key] = now
	return true
}
