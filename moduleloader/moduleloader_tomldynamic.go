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
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/google/uuid"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/cspdiscovereddomainsstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/mcpserver"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/secrets"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/workflowexec"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/workflownames"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/agent"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/artifacts"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian/jira"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/bcm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/builtins"
	causalgraphmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/causalgraph"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/claim"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/domains"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/enroot"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/filetransfer"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/gcp"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/globals"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	httpmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kubernetes"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kv"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/lakehouse"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/messaging"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/modelrec"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/monitor"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/mqtt"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nautobot"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry/scriptnoderegistrypopulator"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry/syncnoderegistry"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/objectstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/oci/ocicompute"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/oci/ociobjectstorage"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/oci/ocisr"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/patterns"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/recidivism"

	signalstoremod "github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slack"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/ssh"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/stringutils"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/teleport"
	temporalmod "github.com/dsx-ai-factory/remediation-orchestrator/modules/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/workflows"
)

// DynamicConfigGetter fetches dynamic module configuration for a tenant.
type DynamicConfigGetter interface {
	GetDynamicConfigSnapshot(ctx context.Context, tenantID string) (*tenant.ConfigSnapshot, error)
	GetDynamicConfigSnapshotByRef(ctx context.Context, tenantID string, ref tenant.ConfigRef) (*tenant.ConfigSnapshot, error)
}

// DynamicActivityTenantResolver is the tenantmanager subset used by dynamic activity dispatch.
type DynamicActivityTenantResolver interface {
	ResolveTenant(ctx context.Context, tenantID string) (*tenant.TenantInfo, error)
	// ResolveTenantByRef resolves a pinned config version instead of the active
	// config, used when an activity carries a ConfigRef (onboarding smoke tests).
	ResolveTenantByRef(ctx context.Context, tenantID string, ref tenant.ConfigRef) (*tenant.TenantInfo, error)
}

// ModuleSpecConstructor returns a modules.ModuleSpec given a configuration and
// infrastructure. The resulting modules.ModuleSpec can then be passed into a
// modules.Loader to actually construct the desired module(s).
type ModuleSpecConstructor func(*ParsedTOMLConfig, ModuleInfra) modules.ModuleSpec

// ModuleInfra holds infrastructure dependencies available to dynamic module specs.
type ModuleInfra struct {
	Pool       *pgxpool.Pool
	Mux        router.ServeMux
	Logger     *slog.Logger
	Store      store.Store
	Runtime    *scriptrt.Runtime
	Authorizer authz.Authorizer

	NodeRegistrySyncRunBuffers *noderegistry.SyncRunBuffers
	TenantWorkflowExecutor     *workflowexec.TenantExecutor
	NICoCallHomeDispatcher     nico.CallHomeDispatcher
	metadataOnly               bool
}

// noopServeMux silently discards all route registrations.
type noopServeMux struct{}

func (noopServeMux) Handle(string, http.Handler)                                 {}
func (noopServeMux) HandleFunc(string, func(http.ResponseWriter, *http.Request)) {}

// NoopModuleInfra returns a ModuleInfra with safe defaults for fields that are
// unavailable inside a workflow context. Modules constructed with this infra
// produce valid starlark bindings; actual work is dispatched via activities to
// the Temporal worker where real infra is available.
func NoopModuleInfra() ModuleInfra {
	executor := workflowexec.NewTenantExecutor(workflowexec.ModeSingle)
	return ModuleInfra{
		Logger:                 slog.New(slog.NewTextHandler(io.Discard, nil)),
		Mux:                    noopServeMux{},
		TenantWorkflowExecutor: executor,
		metadataOnly:           true,
	}
}

type DynamicDefinitionOption func(*dynamicDefinitionOptions)

type dynamicDefinitionOptions struct {
	additionalSpecs []ModuleSpecConstructor
	// legacyWorkflowNames maps a bare (unprefixed) workflow name to its
	// "module/func" form. Modules that register bare names — and in-flight
	// executions whose history froze a bare type name — are rewritten through
	// this map before splitting so they route under the dynamic dispatcher
	// (see WithLegacyWorkflowNames, DCA-8835). Names that already contain a
	// slash miss the map and dispatch unchanged.
	legacyWorkflowNames map[string]string
}

// WithAdditionalModuleSpec adds a dynamic module spec that receives the parsed
// TOML config and infrastructure dependencies.
func WithAdditionalModuleSpec(specFn ModuleSpecConstructor) DynamicDefinitionOption {
	return func(o *dynamicDefinitionOptions) {
		o.additionalSpecs = append(o.additionalSpecs, specFn)
	}
}

// WithLegacyWorkflowNames registers a mapping from bare (unprefixed) workflow
// type names to their module-prefixed dynamic-dispatch form ("module/func").
// DynamicWorkflowDefinition applies it before routing so a module that
// registers bare workflow names — or an in-flight execution whose history froze
// a bare type name — still routes under the dynamic dispatcher, which otherwise
// requires a "module/func" name. The dispatcher stays module-agnostic; the
// mapping is supplied by the owning module at the composition root (DCA-8835).
//
// Entries merge across calls. A bare name registered by two modules with
// different prefixed targets is a composition-root wiring bug — the dispatcher
// would route that bare name to whichever module registered last, silently. We
// panic on such a collision rather than last-write-wins: this runs once at
// startup, so failing the process immediately beats letting a mis-routed
// workflow surface in production. Re-registering the same bare name to the same
// target is idempotent and allowed.
func WithLegacyWorkflowNames(names map[string]string) DynamicDefinitionOption {
	return func(o *dynamicDefinitionOptions) {
		if o.legacyWorkflowNames == nil {
			o.legacyWorkflowNames = make(map[string]string, len(names))
		}
		for bare, prefixed := range names {
			if existing, ok := o.legacyWorkflowNames[bare]; ok && existing != prefixed {
				panic(fmt.Sprintf("WithLegacyWorkflowNames: bare workflow name %q already mapped to %q, refusing to overwrite with %q", bare, existing, prefixed))
			}
			o.legacyWorkflowNames[bare] = prefixed
		}
	}
}

func parseDynamicDefinitionOptions(opts ...DynamicDefinitionOption) dynamicDefinitionOptions {
	var parsedOpts dynamicDefinitionOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&parsedOpts)
		}
	}
	return parsedOpts
}

// moduleSpecs takes the default ModuleSpecConstructors, as well as any additionally
// specified ones, and uses the provided config and infra to return a slice of
// modules.ModuleSpec.
func moduleSpecs(
	parsed *ParsedTOMLConfig,
	infra ModuleInfra,
	additionalModuleSpecConstructors ...ModuleSpecConstructor,
) []modules.ModuleSpec {
	moduleSpecs := []modules.ModuleSpec{}
	for _, msc := range slices.Concat(defaultDynamicModuleSpecConstructors, additionalModuleSpecConstructors) {
		moduleSpecs = append(moduleSpecs, msc(parsed, infra))
	}
	moduleNames := []string{}
	for moduleName := range parsed.modules {
		if strings.HasPrefix(moduleName, "objectstore_") {
			moduleNames = append(moduleNames, moduleName)
		}
	}
	slices.Sort(moduleNames)
	for _, moduleName := range moduleNames {
		moduleSpecs = append(moduleSpecs, NewModuleSpec(moduleName, func(cfg *objectstore.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
			return objectstore.NewModule(moduleName, cfg, w)
		})(parsed, infra))
	}
	return moduleSpecs
}

// defaultDynamicModuleSpecConstructors is the slice that is populated with
// all the modules that Remediation Orchestrator supports.
var defaultDynamicModuleSpecConstructors = []ModuleSpecConstructor{
	// featureflags is always loaded because many modules call IsEnabled without
	// nil-checking. When a [modules.featureflags] section exists in the TOML its
	// values are used; otherwise a default (empty) config is applied.
	NewAlwaysLoadedModuleSpec("featureflags", func(parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		cfg, err := getConfig[featureflags.ModuleConfig](parsed, "featureflags")
		if err != nil {
			if errors.Is(err, ErrModuleNotFound) {
				cfg = &featureflags.ModuleConfig{}
			} else {
				return nil, fmt.Errorf("failed to load config for featureflags: %w", err)
			}
		}
		metricsMod, err := modules.LoadDependency[*metrics.Module](l, "metrics")
		if err != nil {
			return nil, err
		}
		return featureflags.NewModule(cfg, w, infra.Store, metricsMod, infra.Logger)
	}),

	NewModuleSpec("claim", func(cfg *claim.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		return claim.New(cfg, w, infra.Pool, infra.Logger)
	}),

	NewModuleSpec("bcm", func(cfg *bcm.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		var ociComputeModule bcm.OciComputeProvider
		if cfg.EnableOciBCM {
			var err error
			ociComputeModule, _, err = modules.LoadOptionalDependency[*ocicompute.Module](l, "ocicompute")
			if err != nil {
				return nil, err
			}
		}

		featureFlagsModule, err := modules.LoadDependency[*featureflags.Module](l, "featureflags")
		if err != nil {
			return nil, err
		}
		commandModule, _, err := modules.LoadOptionalDependency[*command.Module](l, "command")
		if err != nil {
			return nil, err
		}
		sshModule, _, err := modules.LoadOptionalDependency[*ssh.Module](l, "ssh")
		if err != nil {
			return nil, err
		}

		m := core.NewWorkflowMinimal(infra.Store, infra.Runtime, w, infra.TenantWorkflowExecutor)
		cspStore := cspdiscovereddomainsstore.NewPgxCSPDiscoveredDomainsStore(infra.Pool)
		var kg knowledge.Graph
		if infra.Pool != nil {
			kg = knowledge.New(infra.Pool)
		}
		return bcm.NewModule(
			"bcm",
			cfg,
			w,
			infra.Store,
			infra.Runtime,
			m.GetEntrypoints,
			m.ExecuteWorkflowFromWorkflow,
			ociComputeModule,
			featureFlagsModule,
			commandModule,
			sshModule,
			parsed.moduleConfig.Datacenter,
			cspStore,
			kg,
		)
	}),

	NewModuleSpec("gcp", func(cfg *gcp.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		var bcmModule *bcm.Module
		if cfg.BCMModuleName != "" {
			var err error
			bcmModule, _, err = modules.LoadOptionalDependency[*bcm.Module](l, cfg.BCMModuleName)
			if err != nil {
				return nil, err
			}
		}

		m := core.NewWorkflowMinimal(infra.Store, infra.Runtime, w, infra.TenantWorkflowExecutor)
		cspStore := cspdiscovereddomainsstore.NewPgxCSPDiscoveredDomainsStore(infra.Pool)
		var kg knowledge.Graph
		if infra.Pool != nil {
			kg = knowledge.New(infra.Pool)
		}
		return gcp.NewModule(cfg, w, m.GetEntrypoints, m.ExecuteWorkflowFromWorkflow, bcmModule, cspStore, kg)
	}),

	NewAlwaysLoadedModuleSpec("temporal", func(parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		return temporalmod.NewModule(
			parsed.moduleConfig.TemporalUIBaseURL,
			parsed.moduleConfig.MaestroHostname,
			w,
		)
	}),

	NewModuleSpec("ssh", func(cfg *ssh.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		nrMod, err := modules.LoadDependency[*noderegistry.Module](l, "noderegistry")
		if err != nil {
			return nil, err
		}
		ffMod, _, err := modules.LoadOptionalDependency[*featureflags.Module](l, "featureflags")
		if err != nil {
			return nil, err
		}
		return ssh.NewModule(cfg, w, nrMod, ffMod, parsed.moduleConfig.Datacenter)
	}),

	NewModuleSpec(kubernetes.ModuleName, func(cfg *kubernetes.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		ssMod, _, err := modules.LoadOptionalDependency[*signalstoremod.Module](l, signalstoremod.ModuleName)
		if err != nil {
			return nil, err
		}
		executeWorkflow := func(ctx context.Context, req core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
			return core.NewMinimal(ctx, infra.Store, infra.Runtime, w, infra.TenantWorkflowExecutor).ExecuteWorkflow(ctx, req)
		}
		return kubernetes.NewModule(cfg, w, infra.Store, executeWorkflow, infra.Pool, ssMod, infra.TenantWorkflowExecutor)
	}),

	NewModuleSpec("command", func(cfg *command.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		executors := map[string]command.CommandExecutor{}
		sshMod, ok, err := modules.LoadOptionalDependency[*ssh.Module](l, "ssh")
		if err != nil {
			return nil, err
		}
		if ok {
			executors["ssh"] = sshMod
		}
		ffMod, _, err := modules.LoadOptionalDependency[*featureflags.Module](l, "featureflags")
		if err != nil {
			return nil, err
		}
		return command.NewModule(cfg, executors, ffMod)
	}),

	NewModuleSpec("history", func(cfg *history.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		return history.NewModule(cfg, parsed.moduleConfig.TemporalUIBaseURL, infra.Pool, w, infra.Logger)
	}),

	NewModuleSpec("http", func(cfg *httpmodule.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		return httpmodule.NewModule(cfg, w)
	}),

	NewModuleSpec("kv", func(_ *kv.ModuleConfig, _ *ParsedTOMLConfig, infra ModuleInfra, _ *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		return kv.NewModule(w, infra.Pool), nil
	}),

	NewModuleSpec("slack", func(cfg *slack.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		return slack.NewModule(cfg, w)
	}),

	NewModuleSpec("objectstore", func(cfg *objectstore.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		return objectstore.NewModule("objectstore", cfg, w)
	}),

	NewModuleSpec(filetransfer.ModuleName, func(cfg *filetransfer.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		commandModule, err := modules.LoadDependency[*command.Module](l, "command")
		if err != nil {
			return nil, fmt.Errorf("filetransfer module requires command: %w", err)
		}
		objectstoreModule, err := modules.LoadDependency[*objectstore.Module](l, "objectstore")
		if err != nil {
			return nil, fmt.Errorf("filetransfer module requires objectstore: %w", err)
		}
		return filetransfer.NewModule(cfg, commandModule, objectstoreModule)
	}),

	NewModuleSpec(enroot.ModuleName, func(cfg *enroot.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		commandModule, err := modules.LoadDependency[*command.Module](l, "command")
		if err != nil {
			return nil, fmt.Errorf("enroot module requires command: %w", err)
		}
		filetransferModule, _, err := modules.LoadOptionalDependency[*filetransfer.Module](l, filetransfer.ModuleName)
		if err != nil {
			return nil, fmt.Errorf("enroot module optional filetransfer dependency: %w", err)
		}
		return enroot.NewModule(cfg, commandModule, filetransferModule)
	}),

	NewModuleSpec("nico", func(cfg *nico.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		if infra.NICoCallHomeDispatcher == nil {
			if infra.metadataOnly {
				return nico.NewModule(cfg, w, nico.WithCallHomeBindingsOnly())
			}
			return nico.NewModule(cfg, w)
		}
		return nico.NewModule(cfg, w, nico.WithCallHomeDispatcher(infra.NICoCallHomeDispatcher))
	}),

	NewModuleSpec(llm.ModuleName, func(cfg *llm.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		return llm.NewModule(*cfg, llm.ModuleName, w)
	}),

	NewModuleSpec("modelrec", func(cfg *modelrec.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		llmMod, err := modules.LoadDependency[*llm.Module](l, cfg.LLMModuleName)
		if err != nil {
			return nil, err
		}
		objectstoreMod, err := modules.LoadDependency[*objectstore.Module](l, "objectstore")
		if err != nil {
			return nil, err
		}
		return modelrec.NewModule(cfg, llmMod, objectstoreMod, infra.Pool, w)
	}),

	NewModuleSpec(agent.ModuleName, func(cfg *agent.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		llmMod, err := modules.LoadDependency[*llm.Module](l, llm.ModuleName)
		if err != nil {
			return nil, err
		}
		metricsMod, err := modules.LoadDependency[*metrics.Module](l, "metrics")
		if err != nil {
			return nil, err
		}
		return agent.NewModule(*cfg, llmMod, infra.Runtime, infra.Logger, w, metricsMod, infra.Pool, infra.Store, parsed.moduleConfig.TemporalUIBaseURL, infra.TenantWorkflowExecutor, workflownames.DynamicAgentWorkflow)
	}),

	NewModuleSpec(causalgraphmodule.ModuleName, func(cfg *causalgraphmodule.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		llmMod, err := modules.LoadDependency[*llm.Module](l, llm.ModuleName)
		if err != nil {
			return nil, err
		}
		return causalgraphmodule.NewModule(cfg.WithDefaults(), llmMod, infra.Pool, infra.Logger)
	}),

	// Runtime-only dynamic construction uses NoopModuleInfra, so signalstore
	// route registration is limited to the HTTP mux builder.
	NewModuleSpec("signalstore", func(cfg *signalstoremod.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		metricsMod, err := modules.LoadDependency[*metrics.Module](l, "metrics")
		if err != nil {
			return nil, err
		}
		return signalstoremod.New(cfg, w, signalstore.New(infra.Pool), metricsMod, parsed.moduleConfig.TemporalUIBaseURL), nil
	}),

	NewModuleSpec("mqtt", func(cfg *mqtt.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		signalstoreModule, err := modules.LoadDependency[*signalstoremod.Module](l, signalstoremod.ModuleName)
		if err != nil {
			return nil, fmt.Errorf("mqtt module requires the signalstore module: %w", err)
		}
		opts := []mqtt.Option{}
		if infra.Store != nil && infra.Runtime != nil && infra.TenantWorkflowExecutor != nil {
			executeWorkflow := func(ctx context.Context, req core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
				return core.NewMinimal(ctx, infra.Store, infra.Runtime, w, infra.TenantWorkflowExecutor).ExecuteWorkflow(ctx, req)
			}
			opts = append(opts, mqtt.WithMachineStateWorkflowStarter(infra.Store, w.TaskQueue(), executeWorkflow))
		}
		return mqtt.NewModule(cfg, w, signalstoreModule, infra.Logger, opts...)
	}),

	NewModuleSpec(jira.ModuleName, func(cfg *jira.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		signalstoreModule, _, err := modules.LoadOptionalDependency[*signalstoremod.Module](l, signalstoremod.ModuleName)
		if err != nil {
			return nil, err
		}
		m := core.NewWorkflowMinimal(infra.Store, infra.Runtime, w, infra.TenantWorkflowExecutor)
		return jira.New(infra.Store, w, *cfg, signalstoreModule, m.GetEntrypoints, m.ExecuteWorkflowFromWorkflow)
	}),

	NewModuleSpec(ocicompute.ModuleName, func(cfg *ocicompute.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		sig, err := modules.LoadDependency[*signalstoremod.Module](l, signalstoremod.ModuleName)
		if err != nil {
			return nil, err
		}
		m := core.NewWorkflowMinimal(infra.Store, infra.Runtime, w, infra.TenantWorkflowExecutor)
		return ocicompute.NewModule(cfg, w, infra.Runtime, sig, m.GetEntrypoints, m.ExecuteWorkflowFromWorkflow, ocicompute.ModuleName)
	}),

	NewModuleSpec("nautobot", func(cfg *nautobot.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		executeWorkflow := func(ctx context.Context, req core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
			return core.NewMinimal(ctx, infra.Store, infra.Runtime, w, infra.TenantWorkflowExecutor).ExecuteWorkflow(ctx, req)
		}
		executeFnForScript := func(ctx context.Context, scriptID uuid.UUID, fn *starlark.Function, args map[string]any) (*scriptrt.ExecuteHandle, error) {
			return core.NewMinimal(ctx, infra.Store, infra.Runtime, w, infra.TenantWorkflowExecutor).ExecuteFnForScript(ctx, scriptID, fn, args)
		}
		return nautobot.NewModule(cfg, w, infra.Store, infra.Pool, w.TaskQueue(), executeWorkflow, executeFnForScript)
	}),

	NewModuleSpec(ocisr.ModuleName, func(cfg *ocisr.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		sig, err := modules.LoadDependency[*signalstoremod.Module](l, signalstoremod.ModuleName)
		if err != nil {
			return nil, err
		}
		return ocisr.NewModule(cfg, w, sig, infra.Pool)
	}),

	NewModuleSpec(ociobjectstorage.ModuleName, func(cfg *ociobjectstorage.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		return ociobjectstorage.NewModule(cfg, w)
	}),

	NewModuleSpec("artifacts", func(cfg *artifacts.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		sshMod, _, err := modules.LoadOptionalDependency[*ssh.Module](l, "ssh")
		if err != nil {
			return nil, err
		}
		return artifacts.NewModule(w, *cfg, sshMod)
	}),

	// Knowledge graph sync (enable_knowledge_graph_sync) is not wired up here:
	// the dynamic loader does not apply ScheduleProvider schedules. Setting that
	// flag will register the workflow but no schedule will trigger it.
	NewModuleSpec("teleport", func(cfg *teleport.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		metricsMod, err := modules.LoadDependency[*metrics.Module](l, "metrics")
		if err != nil {
			return nil, err
		}
		return teleport.NewModule(cfg, w, metricsMod, knowledge.New(infra.Pool))
	}),

	NewModuleSpec("slurm", func(cfg *slurm.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		historyMod, err := modules.LoadDependency[*history.Module](l, "history")
		if err != nil {
			return nil, err
		}
		metricsMod, err := modules.LoadDependency[*metrics.Module](l, "metrics")
		if err != nil {
			return nil, err
		}
		commandMod, err := modules.LoadDependency[*command.Module](l, "command")
		if err != nil {
			return nil, err
		}
		nrMod, err := modules.LoadDependency[*noderegistry.Module](l, "noderegistry")
		if err != nil {
			return nil, err
		}
		sshMod, err := modules.LoadDependency[*ssh.Module](l, "ssh")
		if err != nil {
			return nil, err
		}
		executeWorkflow := func(ctx context.Context, req core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
			return core.NewMinimal(ctx, infra.Store, infra.Runtime, w, infra.TenantWorkflowExecutor).ExecuteWorkflow(ctx, req)
		}
		executeFnForScript := func(ctx context.Context, scriptID uuid.UUID, fn *starlark.Function, args map[string]any) (*scriptrt.ExecuteHandle, error) {
			return core.NewMinimal(ctx, infra.Store, infra.Runtime, w, infra.TenantWorkflowExecutor).ExecuteFnForScript(ctx, scriptID, fn, args)
		}
		return slurm.NewModule(
			cfg,
			w,
			infra.Store,
			executeWorkflow,
			executeFnForScript,
			infra.Pool,
			historyMod, metricsMod, commandMod, nrMod,
			knowledge.New(infra.Pool),
			sshMod,
		)
	}),

	NewAlwaysLoadedModuleSpec("domains", func(parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		// Match the static loader's provider precedence without requiring a
		// separate config section for this topology-backed module.
		m := core.NewWorkflowMinimal(infra.Store, infra.Runtime, w, infra.TenantWorkflowExecutor)
		if _, configured := parsed.modules["slurm"]; configured {
			slurmMod, err := modules.LoadDependency[*slurm.Module](l, "slurm")
			if err != nil {
				return nil, err
			}
			return domains.NewModule(slurmDomainsTopologyAdapter{sm: slurmMod}, slurmMod.GetClusterID, w, m.JoinCoordinator, infra.Pool)
		}
		if _, configured := parsed.modules[kubernetes.ModuleName]; configured {
			k8sMod, err := modules.LoadDependency[*kubernetes.Module](l, kubernetes.ModuleName)
			if err != nil {
				return nil, err
			}
			return domains.NewModule(k8sMod.GetActivities(), nil, w, m.JoinCoordinator, infra.Pool)
		}
		// LoadAll treats ErrDependencyNotConfigured as an intentional skip,
		// matching the static loader's omission of domains without a topology provider.
		return nil, fmt.Errorf("%w: domains requires slurm or kubernetes", modules.ErrDependencyNotConfigured)
	}),

	NewModuleSpec("recidivism", func(cfg *recidivism.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		historyMod, err := modules.LoadDependency[*history.Module](l, "history")
		if err != nil {
			return nil, err
		}
		nrMod, err := modules.LoadDependency[*noderegistry.Module](l, "noderegistry")
		if err != nil {
			return nil, err
		}
		slurmMod, slurmLoaded, err := modules.LoadOptionalDependency[*slurm.Module](l, "slurm")
		if err != nil {
			return nil, err
		}
		var topologyProvider recidivism.TopologyProvider
		if slurmLoaded {
			topologyProvider = slurmMod
		}
		return recidivism.NewModule(cfg, historyMod, nrMod, topologyProvider, parsed.moduleConfig.Datacenter, w, infra.Logger)
	}),

	NewModuleSpec(monitor.ModuleName, func(cfg *monitor.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		historyMod, err := modules.LoadDependency[*history.Module](l, "history")
		if err != nil {
			return nil, err
		}
		slurmMod, _, err := modules.LoadOptionalDependency[*slurm.Module](l, "slurm")
		if err != nil {
			return nil, err
		}
		nrMod, _, err := modules.LoadOptionalDependency[*noderegistry.Module](l, "noderegistry")
		if err != nil {
			return nil, err
		}
		return monitor.NewModule(cfg, parsed.moduleConfig.Datacenter, historyMod, slurmMod, nrMod, parsed.moduleConfig.TemporalUIBaseURL, parsed.moduleConfig.WorkflowLogsBaseURL, infra.Logger)
	}),

	NewModuleSpec("lakehouse", func(cfg *lakehouse.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		return lakehouse.NewModule(cfg, w, infra.Pool, infra.Logger, infra.TenantWorkflowExecutor)
	}),

	NewModuleSpec("scriptnoderegistrypopulator", func(cfg *scriptnoderegistrypopulator.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		m := core.NewWorkflowMinimal(infra.Store, infra.Runtime, w, infra.TenantWorkflowExecutor)
		executeChildWorkflow := func(ctx workflow.Context, req core.WorkflowExecutionRequest) (*core.ChildWorkflowResult, error) {
			return m.ExecuteChildWorkflow(ctx, req)
		}
		queryWorkflowResult := func(ctx workflow.Context, workflowID, runID, workflowName, queryName string, failOnUnknownQueryError bool) (any, error) {
			return m.QueryWorkflowResult(ctx, workflowID, runID, workflowName, queryName, failOnUnknownQueryError)
		}
		getEntrypoints := func(ctx workflow.Context, et scriptrt.EntrypointType) ([]*scriptrt.Entrypoint, error) {
			return m.GetEntrypoints(ctx, et)
		}

		return scriptnoderegistrypopulator.NewModule(
			cfg,
			"",
			executeChildWorkflow,
			queryWorkflowResult,
			getEntrypoints,
			core.RegisterEntrypoint,
		)
	}),

	NewModuleSpec("syncnoderegistry", func(cfg *syncnoderegistry.ModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		nrMod, err := modules.LoadDependency[*noderegistry.Module](l, "noderegistry")
		if err != nil {
			return nil, err
		}
		metricsMod, err := modules.LoadDependency[*metrics.Module](l, "metrics")
		if err != nil {
			return nil, err
		}

		var scriptPopMod *scriptnoderegistrypopulator.Module
		if mod, ok, err := modules.LoadOptionalDependency[*scriptnoderegistrypopulator.Module](l, "scriptnoderegistrypopulator"); err != nil {
			return nil, err
		} else if ok {
			scriptPopMod = mod
		}

		var k8sMod *kubernetes.Module
		if mod, ok, err := modules.LoadOptionalDependency[*kubernetes.Module](l, kubernetes.ModuleName); err != nil {
			return nil, err
		} else if ok {
			k8sMod = mod
		}

		var nautobotMod *nautobot.Module
		if mod, ok, err := modules.LoadOptionalDependency[*nautobot.Module](l, "nautobot"); err != nil {
			return nil, err
		} else if ok {
			nautobotMod = mod
		}

		return syncnoderegistry.NewModule(
			cfg,
			w,
			nrMod,
			scriptPopMod,
			k8sMod,
			nautobotMod,
			metricsMod,
		)
	}),

	NewAlwaysLoadedModuleSpec("metrics", func(parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		return metrics.NewModule(w, otel.GetMeterProvider(), parsed.moduleConfig.Datacenter, infra.Logger), nil
	}),

	// Static-loader builtins replicated here so tenants get them in their
	// per-tenant runtime. These have no real infra dependencies.
	NewAlwaysLoadedBuiltinSpec("builtins", func(parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		return builtins.NewModule(builtins.BuiltinModuleConfig{
			ClusterIdGetter: func() string { return "" },
		}, w)
	}),
	NewAlwaysLoadedBuiltinSpec("workflows", func(parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		return workflows.NewModule(infra.Store), nil
	}),
	NewAlwaysLoadedModuleSpec("stringutils", func(parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		return stringutils.NewModule(), nil
	}),
	NewAlwaysLoadedModuleSpec("globals", func(parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		return globals.NewModule(), nil
	}),
	NewAlwaysLoadedModuleSpec("patterns", func(parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		return patterns.New(), nil
	}),
	NewAlwaysLoadedModuleSpec("messaging", func(parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		return messaging.New(), nil
	}),

	NewModuleSpecNoConfig("noderegistry", func(parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		metricsMod, err := modules.LoadDependency[*metrics.Module](l, "metrics")
		if err != nil {
			return nil, err
		}
		nrCfg, _ := getConfig[noderegistry.ModuleConfig](parsed, "noderegistry")
		return noderegistry.NewModule(w, infra.Pool, metricsMod, infra.Store, knowledge.New(infra.Pool), nrCfg, resolveClusterID(parsed), infra.NodeRegistrySyncRunBuffers, infra.TenantWorkflowExecutor)
	}),

	NewModuleSpec("testing", func(cfg *scriptrt.TestingModuleConfig, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		return scriptrt.NewTestingModuleWithConfig(w, cfg), nil
	}),
}

// NewModuleSpecNoConfig requires the module to be present in the TOML config
// before loading. Returns ErrDependencyNotConfigured if absent.
func NewModuleSpecNoConfig(
	name string,
	construct func(parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error),
) ModuleSpecConstructor {
	return newModuleSpec(name, false, false, func(parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		if _, ok := parsed.modules[name]; !ok {
			return nil, fmt.Errorf("%w: %q", modules.ErrDependencyNotConfigured, name)
		}
		return construct(parsed, infra, l, w)
	})
}

// NewSubmoduleSpec loads a zero-config submodule whenever a different,
// parent module is present in the TOML config, instead of requiring its own
// section. Use this for a submodule that has no configuration of its own and
// whose existence is implied entirely by its parent's presence, so tenants
// never need to configure it separately. Mirrors the static loader's existing
// pattern of constructing such a submodule inside its parent's
// addModuleIfConfigLoaded closure.
func NewSubmoduleSpec(
	name string,
	parentModuleName string,
	construct func(parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error),
) ModuleSpecConstructor {
	return newModuleSpec(name, false, false, func(parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		if _, ok := parsed.modules[parentModuleName]; !ok {
			return nil, fmt.Errorf("%w: %q", modules.ErrDependencyNotConfigured, name)
		}
		return construct(parsed, infra, l, w)
	})
}

// NewAlwaysLoadedModuleSpec always loads the module regardless of whether it
// appears in the TOML config. This mirrors the static loader behavior for
// infrastructure modules (like metrics) that are unconditionally created.
func NewAlwaysLoadedModuleSpec(
	name string,
	construct func(parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error),
) ModuleSpecConstructor {
	return newModuleSpec(name, false, true, construct)
}

// NewAlwaysLoadedBuiltinSpec is like NewAlwaysLoadedModuleSpec but marks the
// resulting module as a builtin: its Starlark functions are exposed at the
// top level (e.g. register_workflow) rather than under the module name. Use
// this for modules that the static loader registers via scriptrt.WithBuiltin.
func NewAlwaysLoadedBuiltinSpec(
	name string,
	construct func(parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error),
) ModuleSpecConstructor {
	return newModuleSpec(name, true, true, construct)
}

func newModuleSpec(
	name string,
	isBuiltin bool,
	autoLoaded bool,
	construct func(parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error),
) ModuleSpecConstructor {
	return func(parsed *ParsedTOMLConfig, infra ModuleInfra) modules.ModuleSpec {
		return modules.ModuleSpec{
			Name: name,
			Load: func(l *modules.Loader) (modules.ModuleFeatures, error) {
				cw := newCapturingWorker()
				// Dynamic workflows are reflect-invoked by the dispatcher, so
				// captured workflow registrations must use its supported shapes.
				mod, err := construct(parsed, infra, l, cw)
				if err != nil {
					return modules.ModuleFeatures{}, err
				}

				return modules.ModuleFeatures{
					Name:       name,
					Module:     mod,
					Activities: modules.NewActivities(cw.StrippedActivities(name)),
					Workflows:  modules.NewWorkflows(cw.StrippedWorkflows(name)),
					IsBuiltin:  isBuiltin,
					AutoLoaded: autoLoaded,
				}, nil
			},
		}
	}
}

func NewModuleSpec[MC modules.ModuleConfig](
	name string,
	construct func(cfg *MC, parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error),
) ModuleSpecConstructor {
	return NewModuleSpecNoConfig(name, func(parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		cfg, err := getConfig[MC](parsed, name)
		if err != nil {
			return nil, err
		}
		return construct(cfg, parsed, infra, l, w)
	})
}

// ConstructRuntimeFromTOML constructs a *scriptrt.Runtime with all of a
// tenant's modules loaded from the given TOML config. This resolves external
// placeholders that may read host state or materialize secret files, so callers
// must not use it from workflow context. Workflow-context callers should use
// NewConfigFromTOMLForWorkflow instead.
func ConstructRuntimeFromTOML(logger *slog.Logger, configTOML string, tenantWorkflowExecutor *workflowexec.TenantExecutor, opts ...DynamicDefinitionOption) (*scriptrt.Runtime, error) {
	if tenantWorkflowExecutor == nil {
		return nil, fmt.Errorf("tenant workflow executor is required")
	}
	parsed, err := NewConfigFromTOML(configTOML)
	if err != nil {
		return nil, fmt.Errorf("failed to parse config: %w", err)
	}

	parsedOpts := parseDynamicDefinitionOptions(opts...)
	infra := NoopModuleInfra()
	infra.TenantWorkflowExecutor = tenantWorkflowExecutor
	rt, _, err := constructRuntimeFromParsedTOML(logger, parsed, infra, parsedOpts.additionalSpecs...)
	if err != nil {
		return nil, err
	}
	return rt, nil
}

// ConstructDocsRuntimeFromTOML constructs a runtime for metadata-only docs generation.
// It skips external placeholder resolution so static docs builds never read env vars,
// files, or materialize secrets.
func ConstructDocsRuntimeFromTOML(logger *slog.Logger, configTOML string, opts ...DynamicDefinitionOption) (*scriptrt.Runtime, map[string]modules.ModuleFeatures, error) {
	parsed, err := NewConfigFromTOML(configTOML, WithoutExternalPlaceholderResolution())
	if err != nil {
		return nil, nil, fmt.Errorf("failed to parse config: %w", err)
	}

	parsedOpts := parseDynamicDefinitionOptions(opts...)
	rt, featuresByName, err := constructRuntimeFromParsedTOML(logger, parsed, NoopModuleInfra(), parsedOpts.additionalSpecs...)
	if err != nil {
		return nil, nil, err
	}
	return rt, featuresByName, nil
}

// DynamicMuxResult holds the per-tenant HTTP mux and auxiliary setters built from a TOML config.
type DynamicMuxResult struct {
	Mux                   *http.ServeMux
	MaintenanceModeSetter func(ctx context.Context, enabled bool, updatedBy string) error
}

// BuildHTTPMuxFromTOML constructs tenant HTTP routes from TOML without changing
// global startup registration or dynamic workflow/activity handlers.
func BuildHTTPMuxFromTOML(logger *slog.Logger, configTOML string, infra ModuleInfra, opts ...DynamicDefinitionOption) (*DynamicMuxResult, error) {
	parsed, err := NewConfigFromTOML(configTOML)
	if err != nil {
		return nil, fmt.Errorf("failed to parse config: %w", err)
	}

	httpMux := http.NewServeMux()
	infra.Mux = router.WithRouteTags(httpMux)
	if infra.Logger == nil {
		infra.Logger = logger
	}

	parsedOpts := parseDynamicDefinitionOptions(opts...)
	_, featuresByName, err := constructRuntimeFromParsedTOML(logger, parsed, infra, parsedOpts.additionalSpecs...)
	if err != nil {
		return nil, err
	}
	authorizer := infra.Authorizer
	if authorizer == nil {
		authorizer = authz.NewAllowAllAuthorizer()
	}
	authMux := authz.NewAuthorizedMux(infra.Mux, authorizer)
	mods := moduleMapFromFeatures(featuresByName)
	registerModuleScopes(mods)
	registerModuleRoutes(authMux, mods)

	// Each tenant mux carries its own MCP handler wired to that tenant's
	// module instances. Tool backends then track module presence per tenant,
	// and MCP sessions are isolated per tenant by construction, since the
	// session table lives inside the handler. The static registration in main
	// is skipped in dynamic mode so this route is not shadowed.
	mcpserver.NewMcpServer(mcpserver.NewModuleRegistryFromMap(mods)).RegisterRoutes(authMux)

	result := &DynamicMuxResult{Mux: httpMux}
	type maintenanceModeManager interface {
		SetMaintenanceMode(ctx context.Context, enabled bool, updatedBy string) error
	}
	if ff, ok := featuresByName["featureflags"].Module.(maintenanceModeManager); ok {
		result.MaintenanceModeSetter = ff.SetMaintenanceMode
	}
	return result, nil
}

func moduleMapFromFeatures(featuresByName map[string]modules.ModuleFeatures) map[string]scriptrt.Module {
	mods := make(map[string]scriptrt.Module, len(featuresByName))
	for name, features := range featuresByName {
		if features.Module == nil {
			continue
		}
		mods[name] = features.Module
	}
	return mods
}

func constructRuntimeFromParsedTOML(
	logger *slog.Logger,
	parsed *ParsedTOMLConfig,
	infra ModuleInfra,
	additionalModuleSpecConstructors ...ModuleSpecConstructor,
) (*scriptrt.Runtime, map[string]modules.ModuleFeatures, error) {
	rt := scriptrt.NewRuntime(logger)
	infra.Runtime = rt

	l := modules.NewLoader(moduleSpecs(parsed, infra, additionalModuleSpecConstructors...)...)
	loaded, err := l.LoadAll()
	if err != nil {
		return nil, nil, err
	}

	featuresByName := map[string]modules.ModuleFeatures{}
	var moduleOpts []scriptrt.ModuleOptions
	for _, features := range loaded {
		featuresByName[features.Name] = features
		if features.Module == nil {
			continue
		}
		if features.IsBuiltin {
			moduleOpts = append(moduleOpts, scriptrt.WithBuiltin(features.Module))
		} else {
			moduleOpts = append(moduleOpts, scriptrt.WithModule(features.Name, features.Module))
		}
	}
	rt.LoadModules(scriptrt.NewModules(moduleOpts...))
	return rt, featuresByName, nil
}

// BuildUIRegistryFromTOML constructs modules from TOML purely for UI metadata extraction.
// It leaves external placeholders unresolved because UI metadata does not need
// secret values or materialized secret files.
func BuildUIRegistryFromTOML(configTOML string, opts ...DynamicDefinitionOption) (*tenant.UIRegistry, error) {
	parsed, err := NewConfigFromTOML(configTOML, WithoutExternalPlaceholderResolution())
	if err != nil {
		return nil, fmt.Errorf("failed to parse config: %w", err)
	}

	parsedOpts := parseDynamicDefinitionOptions(opts...)
	l := modules.NewLoader(moduleSpecs(parsed, NoopModuleInfra(), parsedOpts.additionalSpecs...)...)
	loaded, err := l.LoadAll()
	if err != nil {
		return nil, err
	}

	reg := tenant.NewUIRegistry()
	for _, features := range loaded {
		if registrar, ok := features.Module.(tenant.UIRegistrar); ok {
			reg.Register(registrar.RegisterUI())
		}
	}
	return reg, nil
}

// BuildFileSourceRegistryFromTOML constructs tenant modules with real infra so
// file-source specs see the same resolved config and placeholders as runtime modules.
func BuildFileSourceRegistryFromTOML(configTOML string, infra ModuleInfra, opts ...DynamicDefinitionOption) (*scriptrt.FileSourceRegistry, error) {
	parsed, err := NewConfigFromTOML(configTOML)
	if err != nil {
		return nil, fmt.Errorf("failed to parse config: %w", err)
	}

	parsedOpts := parseDynamicDefinitionOptions(opts...)
	_, featuresByName, err := constructRuntimeFromParsedTOML(infra.Logger, parsed, infra, parsedOpts.additionalSpecs...)
	if err != nil {
		return nil, err
	}

	moduleMap := map[string]scriptrt.Module{}
	for _, features := range featuresByName {
		if features.Module != nil {
			moduleMap[features.Name] = features.Module
		}
	}

	registry := scriptrt.NewFileSourceRegistry()
	registerFileSourceSpecs(moduleMap, registry.Register)
	return registry, nil
}

type moduleFunctionName struct {
	moduleName   string
	functionName string
}

func parseModuleFunctionName(fullName string) (moduleFunctionName, error) {
	moduleName, functionName, foundSlash := strings.Cut(fullName, "/")
	if !foundSlash {
		return moduleFunctionName{}, fmt.Errorf("expected slash in full name name %q", fullName)
	}

	return moduleFunctionName{
		moduleName:   moduleName,
		functionName: functionName,
	}, nil
}

// remap returns aliases[name] if present, otherwise name unchanged. Pure map
// lookup with fallback; carries no domain semantics of its own.
func remap(name string, aliases map[string]string) string {
	if mapped, ok := aliases[name]; ok {
		return mapped
	}
	return name
}

// DynamicActivityDefinition returns a dynamic activity handler that routes
// activity calls to the appropriate module based on the activity name.
const (
	// meterScopeModuleLoader is the OTEL meter scope for moduleloader instruments.
	meterScopeModuleLoader = "maestro-moduleloader"
	// dynamicWorkflowTenantContextVersion preserves the legacy config-fetch
	// command for workflow histories created before tenant validation.
	dynamicWorkflowTenantContextVersion = "moduleloader_dynamic_workflow_tenant_context"
	// metricDynamicActivityDefaultTenantFallbackTotal counts single-mode
	// compatibility dispatches that resolve missing context to the default tenant.
	metricDynamicActivityDefaultTenantFallbackTotal = "maestro_dynamic_activity_default_tenant_fallback_total"
)

func DynamicActivityDefinition(
	tenantResolver DynamicActivityTenantResolver,
	infra ModuleInfra,
	opts ...DynamicDefinitionOption,
) func(context.Context, converter.EncodedValues) (any, error) {
	// Activities execute module I/O, so construction must reject missing
	// process dependencies even when infra originated from NoopModuleInfra.
	infra.metadataOnly = false
	parsedOpts := parseDynamicDefinitionOptions(opts...)
	tenantWorkflowExecutor := workflowexec.MustTenantExecutor(infra.TenantWorkflowExecutor)
	if infra.NodeRegistrySyncRunBuffers == nil {
		infra.NodeRegistrySyncRunBuffers = noderegistry.NewSyncRunBuffers()
	}

	// Single mode preserves the legacy implicit-default behavior and counts it.
	// Multi mode rejects missing identity before this counter is incremented.
	defaultTenantFallbackCounter, meterErr := otel.Meter(meterScopeModuleLoader).Int64Counter(
		metricDynamicActivityDefaultTenantFallbackTotal,
		metric.WithDescription("Dynamic activities dispatched with no tenant in context, falling back to the default tenant."),
	)
	if meterErr != nil {
		logger := infra.Logger
		if logger == nil {
			logger = slog.Default()
		}
		logger.Warn("failed to register dynamic activity default-tenant fallback counter", "error", meterErr)
	}

	return func(ctx context.Context, encodedValues converter.EncodedValues) (result any, retErr error) {
		// By introducing this recover() to catch panics and then returning a non-retryable
		// error, we make panics that occur during integration tests much easier to catch.
		// Without this, panics result in infinite retries which is harder to debug.
		defer func() {
			if r := recover(); r != nil {
				retErr = newDynamicPanicError("activity", "DynamicActivityPanic", r)
			}
		}()

		fullName := activity.GetInfo(ctx).ActivityType.Name
		name, err := parseModuleFunctionName(fullName)
		if err != nil {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("failed to parse activity name %q: %v", fullName, err), "DynamicActivityRouting", err,
			)
		}

		tenantIdentity, err := tenantWorkflowExecutor.ResolveIdentity(ctx)
		if err != nil {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("failed to resolve tenant context: %v", err), "DynamicActivityTenantContext", err,
			)
		}
		propagatedTenantUUID := tenantcontext.FromActivityContext(ctx)
		tenantConfigID := tenantIdentity.TenantUUID
		if propagatedTenantUUID == "" {
			if tenantIdentity.TenantID == tenant.DefaultTenantID {
				defaultTenantFallbackCounter.Add(ctx, 1)
				if infra.Logger != nil {
					infra.Logger.Debug("dynamic activity dispatched without a tenant in context; using the default tenant", "activity", fullName)
				}
			} else if infra.Logger != nil {
				infra.Logger.Debug("dynamic activity dispatched without a tenant in context; using the resolved tenant identity", "activity", fullName, "tenant", tenantIdentity.TenantID)
			}
		}

		ctx = tenant.WithActivityTenantInfo(ctx, tenant.ActivityTenantInfo{
			TenantID: tenantIdentity.TenantID,
		})

		// A pinned config ref (onboarding smoke tests) resolves the draft config
		// the workflow is validating; otherwise modules build from the tenant's
		// active config.
		var tenantInfo *tenant.TenantInfo
		if configRef := tenantcontext.ConfigRefFromActivityContext(ctx); !configRef.IsZero() {
			tenantInfo, err = tenantResolver.ResolveTenantByRef(ctx, tenantConfigID, configRef)
		} else {
			tenantInfo, err = tenantResolver.ResolveTenant(ctx, tenantConfigID)
		}
		if err != nil {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("failed to resolve tenant %q: %v", tenantConfigID, err), "DynamicActivityTenantFetch", err,
			)
		}

		parsed, err := NewConfigFromTOML(tenantInfo.ConfigTOML)
		if err != nil {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("failed to parse dynamic config for tenant %q: %v", tenantConfigID, err), "DynamicActivityConfigParse", err,
			)
		}

		_, featuresByName, err := constructRuntimeFromParsedTOML(infra.Logger, parsed, infra, parsedOpts.additionalSpecs...)
		if err != nil {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("failed to get activities for tenant %q: %v", tenantConfigID, err), "DynamicActivityLoading", err,
			)
		}

		allActivities := map[string]modules.Activities{}
		for _, features := range featuresByName {
			allActivities[features.Name] = features.Activities
		}

		activities, ok := allActivities[name.moduleName]
		if !ok {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("no module %q found", name.moduleName), "DynamicActivityRouting", nil,
			)
		}

		activityFn, ok := activities.Get(name.functionName)
		if !ok {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("no activity %q found in module %q", name.functionName, name.moduleName), "DynamicActivityRouting", nil,
			)
		}

		if tenantInfo.FileSources == nil {
			err := fmt.Errorf("file sources unavailable for tenant %q", tenantConfigID)
			return nil, temporal.NewNonRetryableApplicationError(err.Error(), "DynamicActivityLoading", err)
		}
		ctx = secrets.WithActivityValues(ctx, parsed.Secrets())
		ctx = scriptrt.WithFileSourceRegistry(ctx, tenantInfo.FileSources)

		return invokeNamedRegisteredFunction("activity", fullName, activityFn, encodedValues, reflect.ValueOf(ctx), validateActivityFuncType)
	}
}

func invokeNamedRegisteredFunction(
	kind string,
	fullName string,
	fn any,
	encodedValues converter.EncodedValues,
	ctxValue reflect.Value,
	validate func(reflect.Type) error,
) (any, error) {
	fnType := reflect.TypeOf(fn)
	if err := validate(fnType); err != nil {
		return nil, fmt.Errorf("failed to invoke %s %q: invalid function shape: %w", kind, fullName, err)
	}

	inputStruct, err := decodeFunctionInput(encodedValues, fnType)
	if err != nil {
		return nil, fmt.Errorf("failed to invoke %s %q: failed to decode function input: %w", kind, fullName, err)
	}

	resultValues := reflect.ValueOf(fn).Call([]reflect.Value{ctxValue, inputStruct})
	result := resultValues[0].Interface()

	var resultErr error
	if !resultValues[1].IsNil() {
		resultErr = resultValues[1].Interface().(error)
	}

	return result, resultErr
}

func decodeFunctionInput(encodedValues converter.EncodedValues, fnType reflect.Type) (reflect.Value, error) {
	argType := fnType.In(1)
	inputPtr := reflect.New(argType).Interface()
	if err := encodedValues.Get(inputPtr); err != nil {
		return reflect.Value{}, err
	}
	return reflect.ValueOf(inputPtr).Elem(), nil
}

type dynamicConfigActivityArgs struct {
	TenantID string
}

type dynamicConfigActivityResult struct {
	tenant.ConfigRef
	ConfigTOML string
}

// DynamicConfigActivityName is the fully qualified activity name that must be
// registered on the worker for DynamicWorkflowDefinition to function. Use
// DynamicConfigActivity to get the activity implementation.
const DynamicConfigActivityName = "__maestro__/get_dynamic_config"

// DynamicConfigActivity returns an activity function that fetches dynamic
// module configuration for a given tenant. The caller is responsible for
// registering this on the worker under DynamicConfigActivityName.
func DynamicConfigActivity(dcg DynamicConfigGetter) func(context.Context, dynamicConfigActivityArgs) (*dynamicConfigActivityResult, error) {
	return func(ctx context.Context, args dynamicConfigActivityArgs) (*dynamicConfigActivityResult, error) {
		snapshot, err := dcg.GetDynamicConfigSnapshot(ctx, args.TenantID)
		if err != nil {
			return nil, err
		}
		return &dynamicConfigActivityResult{
			ConfigRef:  snapshot.ConfigRef,
			ConfigTOML: snapshot.ConfigTOML,
		}, nil
	}
}

// DynamicWorkflowDefinition returns a dynamic workflow handler that routes
// workflow calls to the appropriate module based on the workflow name.
//
// The workflow first fetches dynamic config through an activity for determinism,
// then loads only the requested module (plus dependencies), and finally invokes
// the requested workflow function.
//
// The caller must register the activity returned by DynamicConfigActivity on
// the worker under DynamicConfigActivityName.
func DynamicWorkflowDefinition(infra ModuleInfra, opts ...DynamicDefinitionOption) func(workflow.Context, converter.EncodedValues) (any, error) {
	parsedOpts := parseDynamicDefinitionOptions(opts...)
	tenantWorkflowExecutor := workflowexec.MustTenantExecutor(infra.TenantWorkflowExecutor)

	return func(ctx workflow.Context, encodedValues converter.EncodedValues) (result any, retErr error) {
		// Catch panics and return non-retryable errors so workflow tasks fail
		// fast instead of looping forever. Without this, a programming error
		// inside the dispatcher (e.g. nil pointer in a module constructor)
		// produces infinite Temporal retries that look like a hang.
		defer func() {
			if r := recover(); r != nil {
				retErr = newDynamicPanicError("workflow", "DynamicWorkflowPanic", r)
			}
		}()

		fullName := workflow.GetInfo(ctx).WorkflowType.Name
		name, err := parseModuleFunctionName(remap(fullName, parsedOpts.legacyWorkflowNames))
		if err != nil {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("failed to parse workflow name %q: %v", fullName, err), "DynamicWorkflowRouting", err,
			)
		}

		var tenantConfigID, tenantID string
		if workflow.GetVersion(ctx, dynamicWorkflowTenantContextVersion, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
			// Existing histories must schedule the same first activity with the
			// same input that was recorded before tenant validation was added.
			tenantConfigID = tenantcontext.FromWorkflowContext(ctx)
			if tenantConfigID == "" {
				tenantConfigID = tenant.DefaultTenantID
			}
			tenantID = tenantcontext.TenantIDFromWorkflowContext(ctx)
			if tenantID == "" {
				tenantID = tenantConfigID
			}
		} else {
			tenantIdentity, resolveErr := tenantWorkflowExecutor.ResolveIdentityInWorkflow(ctx)
			if resolveErr != nil {
				return nil, temporal.NewNonRetryableApplicationError(
					fmt.Sprintf("failed to resolve tenant context: %v", resolveErr), "DynamicWorkflowTenantContext", resolveErr,
				)
			}
			tenantConfigID = tenantIdentity.TenantUUID
			tenantID = tenantIdentity.TenantID
			if tenantcontext.FromWorkflowContext(ctx) == "" {
				// Log only: emitting a metric from workflow code is non-deterministic
				// and would break replay. workflow.GetLogger is replay-safe.
				if tenantIdentity.TenantID == tenant.DefaultTenantID {
					workflow.GetLogger(ctx).Debug("dynamic workflow dispatched without a tenant in context; using the default tenant", "workflow", fullName)
				} else {
					workflow.GetLogger(ctx).Debug("dynamic workflow dispatched without a tenant in context; using the resolved tenant identity", "workflow", fullName, "tenant", tenantIdentity.TenantID)
				}
			}
		}

		activityCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout:    temporalutil.DefaultFastTimeout.StartToClose,
			ScheduleToCloseTimeout: temporalutil.DefaultFastTimeout.ScheduleToClose,
			RetryPolicy:            temporalutil.DefaultRetryPolicy,
		})

		var cfgResult dynamicConfigActivityResult
		if execErr := workflow.ExecuteActivity(
			activityCtx,
			DynamicConfigActivityName,
			dynamicConfigActivityArgs{TenantID: tenantConfigID},
		).Get(activityCtx, &cfgResult); execErr != nil {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("failed to fetch dynamic config for tenant %q: %v", tenantConfigID, execErr), "DynamicWorkflowConfigFetch", execErr,
			)
		}

		ctx = tenant.WithWorkflowTenantInfo(ctx, tenant.WorkflowTenantInfo{
			TenantID:   tenantID,
			ConfigRef:  cfgResult.ConfigRef,
			ConfigTOML: cfgResult.ConfigTOML,
		})

		parsed, err := NewConfigFromTOMLForWorkflow(cfgResult.ConfigTOML)
		if err != nil {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("failed to parse dynamic config for tenant %q: %v", tenantConfigID, err), "DynamicWorkflowConfigParse", err,
			)
		}

		_, featuresByName, err := constructRuntimeFromParsedTOML(infra.Logger, parsed, infra, parsedOpts.additionalSpecs...)
		if err != nil {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("failed to load modules for tenant %q: %v", tenantID, err), "DynamicWorkflowModuleLoad", err,
			)
		}

		moduleFeatures, ok := featuresByName[name.moduleName]
		if !ok {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("no module %q found", name.moduleName), "DynamicWorkflowRouting", nil,
			)
		}

		workflowFn, ok := moduleFeatures.Workflows.Get(name.functionName)
		if !ok {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("no workflow %q found in module %q", name.functionName, name.moduleName), "DynamicWorkflowRouting", nil,
			)
		}

		workflowFnType := reflect.TypeOf(workflowFn)
		if err := validateNoInputWorkflowFuncType(workflowFnType); err == nil {
			resultValues := reflect.ValueOf(workflowFn).Call([]reflect.Value{reflect.ValueOf(ctx)})
			if len(resultValues) == 1 {
				if !resultValues[0].IsNil() {
					return nil, resultValues[0].Interface().(error)
				}
				return nil, nil
			}

			if !resultValues[1].IsNil() {
				return nil, resultValues[1].Interface().(error)
			}
			if resultValues[0].IsNil() {
				return nil, nil
			}
			return resultValues[0].Interface(), nil
		}

		return invokeNamedRegisteredFunction("workflow", fullName, workflowFn, encodedValues, reflect.ValueOf(ctx), validateWorkflowFuncType)
	}
}

func newDynamicPanicError(kind, errorType string, recovered any) error {
	return temporal.NewNonRetryableApplicationError(
		fmt.Sprintf("dynamic %s panicked: %v\n%s", kind, recovered, debug.Stack()), errorType, nil,
	)
}

func validateRegisteredFunctionType(fnType reflect.Type, expectedContextType reflect.Type, expectedContextName string) error {
	if fnType == nil || fnType.Kind() != reflect.Func {
		return fmt.Errorf("expected a function")
	}
	if fnType.NumIn() != 2 {
		return fmt.Errorf("expected two arguments")
	}
	if fnType.NumOut() != 2 {
		return fmt.Errorf("expected two return values")
	}
	if fnType.In(0) != expectedContextType {
		return fmt.Errorf("expected first argument to be %s", expectedContextName)
	}
	if fnType.In(1).Kind() != reflect.Struct {
		return fmt.Errorf("expected second argument to be a struct")
	}
	if err := validatePointerToStructReturn(fnType, 0, "first"); err != nil {
		return err
	}
	if err := validateErrorReturn(fnType, 1, "second"); err != nil {
		return err
	}
	return nil
}

func validateActivityFuncType(activityFnType reflect.Type) error {
	return validateRegisteredFunctionType(activityFnType, reflect.TypeFor[context.Context](), "context.Context")
}

func validateWorkflowFuncType(activityFnType reflect.Type) error {
	return validateRegisteredFunctionType(activityFnType, reflect.TypeFor[workflow.Context](), "workflow.Context")
}

func validateNoInputWorkflowFuncType(workflowFnType reflect.Type) error {
	if workflowFnType == nil || workflowFnType.Kind() != reflect.Func {
		return fmt.Errorf("expected a function")
	}
	if workflowFnType.NumIn() != 1 {
		return fmt.Errorf("expected one argument")
	}
	if workflowFnType.In(0) != reflect.TypeFor[workflow.Context]() {
		return fmt.Errorf("expected first argument to be workflow.Context")
	}
	switch workflowFnType.NumOut() {
	case 1:
		return validateErrorReturn(workflowFnType, 0, "only")
	case 2:
		if err := validatePointerToStructReturn(workflowFnType, 0, "first"); err != nil {
			return err
		}
		return validateErrorReturn(workflowFnType, 1, "second")
	default:
		return fmt.Errorf("expected one or two return values")
	}
}

func validatePointerToStructReturn(fnType reflect.Type, index int, ordinal string) error {
	if fnType.Out(index).Kind() != reflect.Pointer {
		return fmt.Errorf("expected %s return value to be a pointer", ordinal)
	}
	if fnType.Out(index).Elem().Kind() != reflect.Struct {
		return fmt.Errorf("expected %s return value to be a pointer to a struct", ordinal)
	}
	return nil
}

func validateErrorReturn(fnType reflect.Type, index int, ordinal string) error {
	if fnType.Out(index) != reflect.TypeFor[error]() {
		return fmt.Errorf("expected %s return value to be error", ordinal)
	}
	return nil
}
