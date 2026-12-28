// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	httpmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/http"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/objectstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/sharedresultstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	historysdk "github.com/dsx-ai-factory/remediation-orchestrator/sdk/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

// TestParseConfig_RoundTrip proves the onboarding form payload (JSON keyed by
// each field's JSONPath) unmarshals onto the intended ModuleConfig fields. This
// guards against a form field naming a JSON path that no toml/json tag matches.
func TestParseConfig_RoundTrip(t *testing.T) {
	payload := json.RawMessage(`{
		"max_parallel_tests": 75,
		"max_parallel_tests_cap": 6000,
		"retry_attempts": 5,
		"node_lock_cleanup_interval": "15m",
		"sync_node_health_history_enabled": true,
		"claim_scoped_selection_enabled": true,
		"sync_node_health_history_interval": "45m",
		"sync_node_health_history_base_url": "http://maestro:8080",
		"min_samples_for_threshold": 100,
		"threshold_generation_cron": "0 2 * * *",
		"notification_slack_channel_v2": "#screentest-alerts",
		"notification_excluded_tags": ["no-notify"],
		"shared_result_store_publisher": {
			"publish_uri": "https://ingest.example.com/documents",
			"http_auth_profile": "shared_result_store",
			"format": "envelope"
		}
	}`)

	parsed, err := modules.ParseModuleInput(ModuleName, payload)
	if err != nil {
		t.Fatalf("ParseModuleInput: %v", err)
	}
	cfg, ok := parsed.(*ModuleConfig)
	if !ok {
		t.Fatalf("ParseModuleInput returned %T, want *ModuleConfig", parsed)
	}

	if cfg.MaxParallelTests != 75 {
		t.Errorf("MaxParallelTests = %d, want 75", cfg.MaxParallelTests)
	}
	if cfg.MaxParallelTestsCap != 6000 {
		t.Errorf("MaxParallelTestsCap = %d, want 6000", cfg.MaxParallelTestsCap)
	}
	if cfg.RetryAttempts == nil || *cfg.RetryAttempts != 5 {
		t.Errorf("RetryAttempts = %v, want 5", cfg.RetryAttempts)
	}
	if cfg.NodeLockCleanupInterval != 15*time.Minute {
		t.Errorf("NodeLockCleanupInterval = %s, want 15m", cfg.NodeLockCleanupInterval)
	}
	if !cfg.SyncNodeHealthHistoryEnabled {
		t.Error("SyncNodeHealthHistoryEnabled = false, want true")
	}
	if !cfg.ClaimScopedSelectionEnabled {
		t.Error("ClaimScopedSelectionEnabled = false, want true")
	}
	if cfg.SyncNodeHealthHistoryInterval != 45*time.Minute {
		t.Errorf("SyncNodeHealthHistoryInterval = %s, want 45m", cfg.SyncNodeHealthHistoryInterval)
	}
	if cfg.SyncNodeHealthHistoryBaseURL != "http://maestro:8080" {
		t.Errorf("SyncNodeHealthHistoryBaseURL = %q, want http://maestro:8080", cfg.SyncNodeHealthHistoryBaseURL)
	}
	if cfg.MinSamplesForThreshold != 100 {
		t.Errorf("MinSamplesForThreshold = %d, want 100", cfg.MinSamplesForThreshold)
	}
	if cfg.ThresholdGenerationCron != "0 2 * * *" {
		t.Errorf("ThresholdGenerationCron = %q, want 0 2 * * *", cfg.ThresholdGenerationCron)
	}
	if cfg.NotificationSlackChannelV2 != "#screentest-alerts" {
		t.Errorf("NotificationSlackChannelV2 = %q, want #screentest-alerts", cfg.NotificationSlackChannelV2)
	}
	if !slices.Equal(cfg.NotificationExcludedTags, []string{"no-notify"}) {
		t.Errorf("NotificationExcludedTags = %v, want [no-notify]", cfg.NotificationExcludedTags)
	}
	if cfg.SharedResultStorePublisher == nil || cfg.SharedResultStorePublisher.PublishURI != "https://ingest.example.com/documents" ||
		cfg.SharedResultStorePublisher.HTTPAuthProfile != "shared_result_store" || cfg.SharedResultStorePublisher.Format != "envelope" {
		t.Errorf("SharedResultStorePublisher = %+v, want publish URI, HTTP profile, and format from form", cfg.SharedResultStorePublisher)
	}
}

func TestParseConfig_PublisherAuthProfileIsOptional(t *testing.T) {
	payload := json.RawMessage(`{"shared_result_store_publisher":{"base_url":"https://ingest.example.com/documents"}}`)
	parsed, err := modules.ParseModuleInput(ModuleName, payload)
	if err != nil {
		t.Fatal(err)
	}
	cfg, ok := parsed.(*ModuleConfig)
	if !ok || cfg.SharedResultStorePublisher == nil {
		t.Fatalf("publisher configuration was lost: %T", parsed)
	}
	publisher := cfg.SharedResultStorePublisher
	if publisher.AuthProfile != "" || publisher.Format != "" || publisher.BaseURL != "https://ingest.example.com/documents" {
		t.Fatalf("anonymous publisher configuration changed: %+v", publisher)
	}
	if err := publisher.Validate(); err != nil {
		t.Fatalf("onboarding rejected an omitted auth profile: %v", err)
	}
}

func TestParseConfig_RejectsSplitObjectstorePublisher(t *testing.T) {
	parsed, err := modules.ParseModuleTOMLInput(ModuleName, `
[shared_result_store_publisher]
type = "objectstore"
objectstore_module = "objectstore_results"
key_prefix = "results/"
`)
	if err != nil {
		t.Fatalf("parse publisher TOML: %v", err)
	}
	cfg, ok := parsed.(*ModuleConfig)
	if !ok || cfg.SharedResultStorePublisher == nil {
		t.Fatalf("publisher configuration was lost: %T", parsed)
	}
	// The decoder ignores the split fields, leaving no URI or legacy HTTP URL.
	if err := cfg.SharedResultStorePublisher.Validate(); err == nil || !strings.Contains(err.Error(), "base_url") {
		t.Fatalf("expected validation to reject the missing publisher destination, got %v", err)
	}
}

func TestParseConfig_ObjectstorePublishers(t *testing.T) {
	for _, tc := range []struct {
		field, uri, backend, bucket string
	}{
		{"s3_objectstore_module", "s3://example-results/results/", "s3", "example-results"},
		{"gcs_objectstore_module", "gs://example-archive/results/", "gcs", "example-archive"},
	} {
		t.Run(tc.backend, func(t *testing.T) {
			const name = "objectstore_results"
			payload := json.RawMessage(`{"shared_result_store_publisher":{"publish_uri":"` + tc.uri + `","` + tc.field + `":"` + name + `"}}`)
			uiConfig, err := modules.ParseModuleInput(ModuleName, payload)
			if err != nil {
				t.Fatalf("parse publisher form: %v", err)
			}
			tomlConfig, err := modules.ParseModuleTOMLInput(ModuleName, "[shared_result_store_publisher]\npublish_uri = \""+tc.uri+"\"\n"+tc.field+" = \""+name+"\"\n")
			if err != nil {
				t.Fatalf("parse publisher TOML: %v", err)
			}
			want := objectstore.Destination{Backend: tc.backend, Bucket: tc.bucket}
			for _, parsed := range []modules.ModuleConfig{uiConfig, tomlConfig} {
				resolved, err := parsed.(*ModuleConfig).SharedResultStorePublisher.Resolve()
				if err != nil {
					t.Fatalf("resolve publisher: %v", err)
				}
				if resolved.ObjectstoreModule != name || resolved.KeyPrefix != "results/" ||
					resolved.ObjectstoreDestination == nil || *resolved.ObjectstoreDestination != want {
					t.Fatalf("unexpected publisher destination: %+v", resolved)
				}
			}
		})
	}
}

// TestParseConfig_EmptyAppliesRuntimeDefaults proves an empty onboarding payload
// (tenant clicks Create without overrides) yields the same config the runtime
// produces from empty TOML: applyRuntimeDefaults fills the documented defaults.
func TestParseConfig_EmptyAppliesRuntimeDefaults(t *testing.T) {
	parsed, err := modules.ParseModuleInput(ModuleName, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("ParseModuleInput: %v", err)
	}
	cfg := parsed.(*ModuleConfig)
	cfg.applyRuntimeDefaults()
	if cfg.SharedResultStorePublisher != nil {
		t.Error("empty onboarding payload must leave shared-store publishing disabled")
	}
	if cfg.MaxParallelTests != defaultMaxParallelTests {
		t.Errorf("MaxParallelTests = %d, want %d", cfg.MaxParallelTests, defaultMaxParallelTests)
	}
	if cfg.MaxParallelTestsCap != defaultMaxParallelTestsCap {
		t.Errorf("MaxParallelTestsCap = %d, want %d", cfg.MaxParallelTestsCap, defaultMaxParallelTestsCap)
	}
	// RetryAttempts defaults only when omitted (nil), so an empty submit must
	// yield the default. An explicit 0 is honored (TestParseConfig_ExplicitZeroRetries).
	if cfg.RetryAttempts == nil || *cfg.RetryAttempts != defaultRetryAttempts {
		t.Errorf("RetryAttempts = %v, want %d", cfg.RetryAttempts, defaultRetryAttempts)
	}
	if cfg.NodeLockCleanupInterval != defaultNodeLockCleanupInterval {
		t.Errorf("NodeLockCleanupInterval = %s, want %s", cfg.NodeLockCleanupInterval, defaultNodeLockCleanupInterval)
	}
	if cfg.SyncNodeHealthHistoryInterval != defaultSyncNodeHealthHistoryInterval {
		t.Errorf("SyncNodeHealthHistoryInterval = %s, want %s", cfg.SyncNodeHealthHistoryInterval, defaultSyncNodeHealthHistoryInterval)
	}
	if cfg.MinSamplesForThreshold != defaultMinSamplesForThreshold {
		t.Errorf("MinSamplesForThreshold = %d, want %d", cfg.MinSamplesForThreshold, defaultMinSamplesForThreshold)
	}
}

// TestParseConfig_ExplicitZeroRetries proves an operator can configure zero
// retries. RetryAttempts is a pointer, so an explicit retry_attempts = 0 is
// distinguishable from an omitted field and survives applyRuntimeDefaults as 0
// rather than being replaced by the default.
func TestParseConfig_ExplicitZeroRetries(t *testing.T) {
	parsed, err := modules.ParseModuleInput(ModuleName, json.RawMessage(`{"retry_attempts": 0}`))
	if err != nil {
		t.Fatalf("ParseModuleInput: %v", err)
	}
	cfg := parsed.(*ModuleConfig)
	cfg.applyRuntimeDefaults()
	if cfg.RetryAttempts == nil || *cfg.RetryAttempts != 0 {
		t.Errorf("RetryAttempts = %v, want an explicit 0", cfg.RetryAttempts)
	}
}

// TestConfigDescriptor_DefaultsMatchRuntime is the drift guard the ticket calls
// for: the default shown as a field's placeholder must equal the runtime default
// the module applies for an omitted field, so what the form hints equals what an
// empty submission produces.
func TestConfigDescriptor_DefaultsMatchRuntime(t *testing.T) {
	desc, ok := modules.GetModuleConfigDescriptor(ModuleName)
	if !ok {
		t.Fatal("screentest module not registered with a ConfigDescriptor")
	}

	fields := map[string]modules.FormField{}
	for _, g := range desc.FieldGroups {
		for _, row := range g.Rows {
			for _, f := range row.Fields {
				fields[f.JSONPath] = f
			}
		}
	}
	for _, path := range []string{
		"shared_result_store_publisher.publish_uri",
		"shared_result_store_publisher.http_auth_profile",
		"shared_result_store_publisher.s3_objectstore_module",
		"shared_result_store_publisher.gcs_objectstore_module",
		"shared_result_store_publisher.format",
	} {
		field, ok := fields[path]
		if !ok || field.Type != "text" || field.Required {
			t.Errorf("field %q = %+v, want optional text field for opt-in publishing", path, field)
		}
	}
	if field := fields["shared_result_store_publisher.format"]; field.Placeholder != "raw" {
		t.Errorf("publication format default=%q, want raw", field.Placeholder)
	}
	if _, exists := fields["shared_result_store_publisher.tenant"]; exists {
		t.Error("tenant must be configured in the destination URL, not as a separate form field")
	}

	wantInt := map[string]int{
		"max_parallel_tests":        defaultMaxParallelTests,
		"max_parallel_tests_cap":    defaultMaxParallelTestsCap,
		"retry_attempts":            defaultRetryAttempts,
		"min_samples_for_threshold": defaultMinSamplesForThreshold,
	}
	for path, want := range wantInt {
		f, ok := fields[path]
		if !ok {
			t.Errorf("descriptor missing field %q", path)
			continue
		}
		var got int
		if err := json.Unmarshal([]byte(f.Placeholder), &got); err != nil {
			t.Errorf("field %q placeholder %q not numeric: %v", path, f.Placeholder, err)
			continue
		}
		if got != want {
			t.Errorf("field %q placeholder = %d, want runtime default %d", path, got, want)
		}
	}

	wantDur := map[string]time.Duration{
		"node_lock_cleanup_interval":        defaultNodeLockCleanupInterval,
		"sync_node_health_history_interval": defaultSyncNodeHealthHistoryInterval,
	}
	for path, want := range wantDur {
		f, ok := fields[path]
		if !ok {
			t.Errorf("descriptor missing field %q", path)
			continue
		}
		got, err := time.ParseDuration(f.Placeholder)
		if err != nil {
			t.Errorf("field %q placeholder %q not a duration: %v", path, f.Placeholder, err)
			continue
		}
		if got != want {
			t.Errorf("field %q placeholder = %s, want runtime default %s", path, got, want)
		}
	}

	// Keep the guard self-maintaining: a placeholder that parses as a number or
	// a duration is a default hint and must be checked above, so a new defaulted
	// field can't drift unnoticed. Format-hint placeholders ("e.g. ...") don't
	// parse and are exempt, as are opt-in fields with no placeholder.
	for path, f := range fields {
		if _, ok := wantInt[path]; ok {
			continue
		}
		if _, ok := wantDur[path]; ok {
			continue
		}
		var asInt int
		if json.Unmarshal([]byte(f.Placeholder), &asInt) == nil {
			t.Errorf("field %q placeholder %q looks like a numeric default but is not asserted; add it to wantInt", path, f.Placeholder)
			continue
		}
		if _, err := time.ParseDuration(f.Placeholder); err == nil {
			t.Errorf("field %q placeholder %q looks like a duration default but is not asserted; add it to wantDur", path, f.Placeholder)
		}
	}
}

// TestConfigDescriptor_DeclaresDependencies asserts the onboarding descriptor
// requires screentest's hard dependencies.
func TestConfigDescriptor_DeclaresDependencies(t *testing.T) {
	desc, ok := modules.GetModuleConfigDescriptor(ModuleName)
	if !ok {
		t.Fatal("screentest module not registered with a ConfigDescriptor")
	}
	for _, dep := range []string{"noderegistry"} {
		if !slices.Contains(desc.Dependencies, dep) {
			t.Errorf("descriptor Dependencies = %v, want to include %q", desc.Dependencies, dep)
		}
	}
	// The topology requirement is "slurm OR nautobot.topology OR
	// [modules.noderegistry] topology_provider = per_node", which Dependencies
	// cannot express; it is enforced at load time by pickTopologyProvider.
	// Declaring slurm here would over-reject nautobot-only and per-node
	// tenants at onboarding.
	if slices.Contains(desc.Dependencies, "slurm") {
		t.Errorf("descriptor Dependencies = %v, must not unconditionally require slurm", desc.Dependencies)
	}
}

// TestParseConfig_RejectsBadDurations covers decodeDurationJSON's error branches:
// a duration field must be a parseable, non-negative Go duration string (or
// integer nanoseconds), not a garbage string, a non-string/non-integer JSON
// value, or a negative value (which would panic time.NewTicker at runtime).
func TestParseConfig_RejectsBadDurations(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload string
	}{
		{"unparseable string", `{"node_lock_cleanup_interval": "abc"}`},
		{"neither string nor integer", `{"sync_node_health_history_interval": true}`},
		{"negative duration string", `{"node_lock_cleanup_interval": "-5m"}`},
		{"negative nanoseconds", `{"sync_node_health_history_interval": -60000000000}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := modules.ParseModuleInput(ModuleName, json.RawMessage(tc.payload)); err == nil {
				t.Errorf("ParseModuleInput(%s) = nil error, want a parse failure", tc.payload)
			}
		})
	}
}

// TestModuleConfig_JSONRoundTrip proves UnmarshalJSON accepts both the form's
// duration-string form and the integer-nanoseconds form that Go's json.Marshal
// produces for a time.Duration, so a ModuleConfig survives a Marshal/Unmarshal
// round-trip.
func TestModuleConfig_JSONRoundTrip(t *testing.T) {
	// Integer nanoseconds, as encoding/json marshals a time.Duration.
	var fromInt ModuleConfig
	if err := json.Unmarshal([]byte(`{"node_lock_cleanup_interval": 900000000000}`), &fromInt); err != nil {
		t.Fatalf("unmarshal integer nanoseconds: %v", err)
	}
	if fromInt.NodeLockCleanupInterval != 15*time.Minute {
		t.Errorf("NodeLockCleanupInterval = %s, want 15m", fromInt.NodeLockCleanupInterval)
	}

	// Full round-trip through Go's own Marshal.
	orig := ModuleConfig{
		MaxParallelTests:              75,
		NodeLockCleanupInterval:       15 * time.Minute,
		SyncNodeHealthHistoryInterval: 45 * time.Minute,
	}
	data, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back ModuleConfig
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("unmarshal Go-marshaled config: %v", err)
	}
	if back.NodeLockCleanupInterval != orig.NodeLockCleanupInterval ||
		back.SyncNodeHealthHistoryInterval != orig.SyncNodeHealthHistoryInterval ||
		back.MaxParallelTests != orig.MaxParallelTests {
		t.Errorf("round-trip mismatch: got %+v, want %+v", back, orig)
	}
}

// TestParseConfig_PreservesUnexposedFields proves the json tags cover the whole
// config, not just the onboarding form fields: the onboarding create path
// marshals the parsed TOML table to JSON before ParseConfig, so a field the form
// does not expose (a PRISM flag, default_lookback) must still survive parse.
func TestParseConfig_PreservesUnexposedFields(t *testing.T) {
	payload := json.RawMessage(`{
		"failure_classification_enabled": true,
		"default_lookback": "168h",
		"category_selection_enabled": true
	}`)

	parsed, err := modules.ParseModuleInput(ModuleName, payload)
	if err != nil {
		t.Fatalf("ParseModuleInput: %v", err)
	}
	cfg := parsed.(*ModuleConfig)

	if !cfg.FailureClassificationEnabled {
		t.Error("FailureClassificationEnabled = false, want true (dropped by a missing json tag)")
	}
	if cfg.DefaultLookback != "168h" {
		t.Errorf("DefaultLookback = %q, want 168h", cfg.DefaultLookback)
	}
	if !cfg.CategorySelectionEnabled {
		t.Error("CategorySelectionEnabled = false, want true (dropped by a missing json tag)")
	}
}

func TestPublisherLoadsOnlySelectedNamedObjectstore(t *testing.T) {
	loader := modules.NewLoader(
		modules.ModuleSpec{
			Name:       "objectstore_old",
			Configured: true,
			Load: func(*modules.Loader) (modules.ModuleFeatures, error) {
				t.Fatal("loaded an unselected objectstore")
				return modules.ModuleFeatures{}, nil
			},
		},
		modules.ModuleSpec{
			Name:       "objectstore_current",
			Configured: true,
			Load: func(*modules.Loader) (modules.ModuleFeatures, error) {
				store, err := objectstore.NewModule("objectstore_current", &objectstore.ModuleConfig{
					BucketName:      "results",
					BaseEndpoint:    "https://objects.example.com",
					AccessKeyID:     "test-key",
					SecretAccessKey: "test-secret",
				}, workertest.NewRecordingWorker())
				return modules.ModuleFeatures{Name: "objectstore_current", Module: store}, err
			},
		},
	)
	var warnedSetting, warnedName string
	infra := modules.Infra{WarnUnresolvedName: func(setting, name string) {
		warnedSetting = setting
		warnedName = name
	}}
	httpConfig := sharedresultstore.Config{BaseURL: "https://ingest.example.com/documents"}
	for _, config := range []*sharedresultstore.Config{nil, &httpConfig} {
		options, err := loadPublisherObjectstore(loader, infra, config)
		if err != nil || len(options) != 0 {
			t.Fatalf("unexpected storage dependency for publisher config %+v: %v", config, err)
		}
	}

	cfg := sharedresultstore.Config{PublishURI: "s3://results", S3ObjectstoreModule: "objectstore_current"}
	options, err := loadPublisherObjectstore(loader, infra, &cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sharedresultstore.New(&cfg, nil, workertest.NewRecordingWorker(), options...); err != nil {
		t.Fatalf("configured destination unavailable: %v", err)
	}

	cfg.S3ObjectstoreModule = "objectstore_old"
	if _, err := sharedresultstore.New(&cfg, nil, workertest.NewRecordingWorker(), options...); err == nil {
		t.Fatal("registered an unselected destination")
	}

	const missingName = "objectstore_missing"
	for _, tc := range []struct {
		config  sharedresultstore.Config
		setting string
	}{
		{sharedresultstore.Config{PublishURI: "s3://results", S3ObjectstoreModule: missingName}, "s3_objectstore_module"},
		{sharedresultstore.Config{PublishURI: "gs://results", GCSObjectstoreModule: missingName}, "gcs_objectstore_module"},
	} {
		warnedSetting, warnedName = "", ""
		if _, err := loadPublisherObjectstore(loader, infra, &tc.config); err == nil {
			t.Fatal("accepted a missing destination")
		}
		if warnedName != missingName || warnedSetting != "modules.screentest.shared_result_store_publisher."+tc.setting {
			t.Fatalf("warned about %q in %q, want %q in publisher field %q", warnedName, warnedSetting, missingName, tc.setting)
		}
	}
}

func TestNewModuleFromConfigLoadsOnlyPublisherObjectstore(t *testing.T) {
	configuredModule := func(name string, module scriptrt.Module) modules.ModuleSpec {
		return modules.ModuleSpec{
			Name:       name,
			Configured: true,
			Load: func(*modules.Loader) (modules.ModuleFeatures, error) {
				return modules.ModuleFeatures{Name: name, Module: module}, nil
			},
		}
	}

	storeConfig := objectstore.ModuleConfig{
		BucketName:      "test-results",
		BaseEndpoint:    "https://objects.example.com",
		AccessKeyID:     "test-key",
		SecretAccessKey: "test-secret",
	}
	const selectedName = "objectstore_results"
	const unrelatedName = "objectstore_unrelated"
	for _, tc := range []struct {
		name          string
		publisher     *sharedresultstore.Config
		defaultStore  bool
		httpModule    bool
		selectedLoads int
	}{
		{"disabled", nil, false, false, 0},
		{"legacy HTTP", &sharedresultstore.Config{BaseURL: "https://ingest.example.com/documents"}, false, true, 0},
		{"HTTPS URI", &sharedresultstore.Config{PublishURI: "https://ingest.example.com/documents"}, false, true, 0},
		{"named objectstore URI", &sharedresultstore.Config{PublishURI: "s3://test-results/results/", S3ObjectstoreModule: selectedName}, false, false, 1},
		{"default objectstore URI", &sharedresultstore.Config{PublishURI: "s3://test-results/results/", S3ObjectstoreModule: "objectstore"}, true, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			worker := workertest.NewRecordingWorker()
			selectedLoads, unrelatedLoads := 0, 0
			specs := []modules.ModuleSpec{
				configuredModule("noderegistry", &noderegistry.Module{}),
				configuredModule("slurm", &slurm.Module{}),
				configuredModule(results.ModuleName, &results.Module{}),
				{
					Name:       "http",
					Configured: tc.httpModule,
					Load: func(*modules.Loader) (modules.ModuleFeatures, error) {
						if !tc.httpModule {
							return modules.ModuleFeatures{}, modules.ErrDependencyNotConfigured
						}
						return modules.ModuleFeatures{Name: "http", Module: &httpmodule.Module{}}, nil
					},
				},
				{
					Name:       "objectstore",
					Configured: tc.defaultStore,
					Load: func(*modules.Loader) (modules.ModuleFeatures, error) {
						if !tc.defaultStore {
							return modules.ModuleFeatures{}, modules.ErrDependencyNotConfigured
						}
						store, err := objectstore.NewModule("objectstore", &storeConfig, worker)
						return modules.ModuleFeatures{Name: "objectstore", Module: store}, err
					},
				},
				{
					Name:       selectedName,
					Configured: true,
					Load: func(*modules.Loader) (modules.ModuleFeatures, error) {
						selectedLoads++
						store, err := objectstore.NewModule(selectedName, &storeConfig, worker)
						return modules.ModuleFeatures{Name: selectedName, Module: store}, err
					},
				},
				{
					Name:       unrelatedName,
					Configured: true,
					Load: func(*modules.Loader) (modules.ModuleFeatures, error) {
						unrelatedLoads++
						invalid := storeConfig
						invalid.BucketName = ""
						_, err := objectstore.NewModule(unrelatedName, &invalid, worker)
						return modules.ModuleFeatures{}, err
					},
				},
			}
			for _, name := range []string{"nautobot", "history", "nico", "slack"} {
				specs = append(specs, modules.ModuleSpec{
					Name: name,
					Load: func(*modules.Loader) (modules.ModuleFeatures, error) {
						return modules.ModuleFeatures{}, modules.ErrDependencyNotConfigured
					},
				})
			}

			cfg := &ModuleConfig{SharedResultStorePublisher: tc.publisher}
			loader := modules.NewLoader(specs...)

			infra := modules.NoopInfra()
			infra.Pool = dbtest.NewMaestroTestDB(t)
			constructed, err := newModuleFromConfig(cfg, loader, infra, worker)
			if err != nil {
				t.Fatalf("construct ScreenTest: %v", err)
			}
			// None of these configurations enables history; the census still works.
			presence, ok := constructed.(*Module).nodePresenceProvider.(*historysdk.Store)
			if !ok {
				t.Fatal("Screen Test did not use the SDK presence store")
			}
			if _, err := presence.NodePresences(t.Context()); err != nil {
				t.Fatal(err)
			}

			if selectedLoads != tc.selectedLoads || unrelatedLoads != 0 {
				t.Fatalf("ScreenTest loaded selected store %d times and unrelated store %d times, want %d and 0", selectedLoads, unrelatedLoads, tc.selectedLoads)
			}
			// Loading the unrelated store independently still validates its configuration.
			if _, err := loader.LoadByName(unrelatedName); err == nil {
				t.Fatal("the unrelated store's invalid configuration should fail when loaded")
			}
		})
	}
}
