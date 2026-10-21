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
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/agent"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/analysis"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian/jira"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian/jirasm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian/jsmassets"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/bcm"
	causalgraphmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/causalgraph"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/claim"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/enroot"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/filetransfer"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/gcp"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/grafana"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	httpmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/http"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/insights"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kubernetes"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kv"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/lakehouse"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/maestro"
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
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/providerrecidivism"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/recidivism"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/redfish"
	signalstoremod "github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slack"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/teleport"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/truant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

var DynamicLoading bool

type scopedRouteProvider interface {
	RegisterAuthorizedRoutes(*authz.AuthorizedMux)
}

type scopeContributor interface {
	ScopeGrants() []rbac.ScopeGrant
}

func registerModuleRoutes(authMux *authz.AuthorizedMux, mods map[string]scriptrt.Module) {
	if authMux == nil {
		return
	}
	for _, mod := range mods {
		if scoped, ok := mod.(scopedRouteProvider); ok {
			scoped.RegisterAuthorizedRoutes(authMux)
		}
	}
}

func registerModuleScopes(mods map[string]scriptrt.Module) {
	for _, mod := range mods {
		contributor, ok := mod.(scopeContributor)
		if !ok {
			continue
		}
		for _, grant := range contributor.ScopeGrants() {
			rbac.RegisterScope(grant.Scope, grant.MinRole)
		}
	}
}

type persistentWorkflowProvider interface {
	PersistentWorkflowSpecs() []temporalutil.PersistentWorkflowSpec
}

type fileSourceProvider interface {
	FileSourceSpecs() []scriptrt.FileSourceSpec
}

// ModuleLoadResult holds the output of NewModulesFromParsedTOMLConfig.
type ModuleLoadResult struct {
	Modules    *scriptrt.Modules
	UIRegistry *tenant.UIRegistry
	// MaintenanceModeSetter is wired up here (inside the moduleloader) to avoid
	// Bazel duplicate-package type-identity issues that break type assertions in main.
	MaintenanceModeSetter func(ctx context.Context, enabled bool, updatedBy string) error
}

type moduleLoadOptions struct {
	constructors           map[string]modules.Constructor
	agentOptions           []agent.ModuleOption
	nicoCallHomeDispatcher nico.CallHomeDispatcher
}

// ModuleLoadOption supplies construction-only module dependencies.
type ModuleLoadOption func(*moduleLoadOptions)

// WithConstructorForTest builds the named registered module with construct
// instead of its registered constructor, for a dependency its config cannot
// carry, such as a simulator transport. Production callers do not pass this
// option.
func WithConstructorForTest[T any, PT interface {
	*T
	modules.ModuleConfig
}](name string, construct func(cfg PT, l *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error)) ModuleLoadOption {
	return func(loadOptions *moduleLoadOptions) {
		if loadOptions.constructors == nil {
			loadOptions.constructors = map[string]modules.Constructor{}
		}
		loadOptions.constructors[name] = modules.NewConstructor(name, construct)
	}
}

// WithAgentOptionsForTest supplies agent dependencies used only by tests.
// Production callers do not pass this option.
func WithAgentOptionsForTest(opts ...agent.ModuleOption) ModuleLoadOption {
	return func(loadOptions *moduleLoadOptions) {
		loadOptions.agentOptions = append(loadOptions.agentOptions, opts...)
	}
}

// WithNICoCallHomeDispatcher supplies the process-level Agent session router
// to NICo modules that opt into outbound Agent connections.
func WithNICoCallHomeDispatcher(dispatcher nico.CallHomeDispatcher) ModuleLoadOption {
	return func(loadOptions *moduleLoadOptions) {
		loadOptions.nicoCallHomeDispatcher = dispatcher
	}
}

// slurmDomainsTopologyAdapter satisfies domains.TopologyProvider with the slurm
// module, which resolves the deployment cluster ID internally. The clusterID
// parameter stays on the interface because the kubernetes implementation needs
// it as a per-call kubeconfig context selector.
// TODO: delete this adapter once the kubernetes side of the interface settles
type slurmDomainsTopologyAdapter struct {
	sm *slurm.Module
}

func (a slurmDomainsTopologyAdapter) GetHostnamesInDomain(ctx context.Context, _, hostname string) ([]string, error) {
	return a.sm.GetHostnamesInDomain(ctx, hostname)
}

func (a slurmDomainsTopologyAdapter) GetTopologyHierarchyCtx(ctx context.Context) (*topology.Hierarchy, error) {
	return a.sm.GetTopologyHierarchyCtx(ctx)
}

// resolveClusterID returns the deployment cluster ID from the parsed slurm config,
// falling back to the override when there is no slurm section.
func resolveClusterID(p *ParsedTOMLConfig) string {
	if slurmCfg, err := getConfig[slurm.ModuleConfig](p, "slurm"); err == nil {
		if id := slurmCfg.ResolveClusterID(); id != "" {
			return id
		}
	}
	return p.clusterIDOverride
}

// ValidateConfiguredModuleConfigs applies the same typed decoding and
// ModuleConfig checks used by the runtime loader to every recognized
// [modules] table. A module with a registered constructor validates through
// the registry and the validator map covers the rest. Unknown tables are left
// opaque for extension modules.
func ValidateConfiguredModuleConfigs(config *ParsedTOMLConfig) error {
	names := make([]string, 0, len(config.modules))
	for name := range config.modules {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		if err := validateConfiguredModuleConfig(config, name); err != nil {
			return err
		}
	}
	return nil
}

func validateModuleConfig[C modules.ModuleConfig](config *ParsedTOMLConfig, name string) error {
	_, err := getConfig[C](config, name)
	return err
}

type moduleConfigValidator func(*ParsedTOMLConfig, string) error

// staticModuleConfigValidators maps each [modules.<name>] table a spec decodes
// with a typed config to its validator, so onboarding rejects an invalid table
// before the loader does.
//
// TODO: derive this map from the registry once every module registers through
// RegisterConstruct. A table missing here is not validated at onboarding.
var staticModuleConfigValidators = map[string]moduleConfigValidator{
	"lakehouse":                   validateModuleConfig[lakehouse.ModuleConfig],
	"bcm":                         validateModuleConfig[bcm.ModuleConfig],
	"signalstore":                 validateModuleConfig[signalstoremod.ModuleConfig],
	"mqtt":                        validateModuleConfig[mqtt.ModuleConfig],
	"featureflags":                validateModuleConfig[featureflags.ModuleConfig],
	"claim":                       validateModuleConfig[claim.ModuleConfig],
	"testing":                     validateModuleConfig[scriptrt.TestingModuleConfig],
	"noderegistry":                validateModuleConfig[noderegistry.ModuleConfig],
	"kubernetes":                  validateModuleConfig[kubernetes.ModuleConfig],
	"redfish":                     validateModuleConfig[redfish.ModuleConfig],
	"command":                     validateModuleConfig[command.ModuleConfig],
	"slack":                       validateModuleConfig[slack.ModuleConfig],
	"history":                     validateModuleConfig[history.ModuleConfig],
	"slurm":                       validateModuleConfig[slurm.ModuleConfig],
	"recidivism":                  validateModuleConfig[recidivism.ModuleConfig],
	"objectstore":                 validateModuleConfig[objectstore.ModuleConfig],
	"filetransfer":                validateModuleConfig[filetransfer.ModuleConfig],
	"enroot":                      validateModuleConfig[enroot.ModuleConfig],
	"insights":                    validateModuleConfig[insights.ModuleConfig],
	"grafana":                     validateModuleConfig[grafana.ModuleConfig],
	"ocicompute":                  validateModuleConfig[ocicompute.ModuleConfig],
	"nico":                        validateModuleConfig[nico.ModuleConfig],
	"gcp":                         validateModuleConfig[gcp.ModuleConfig],
	"ocisr":                       validateModuleConfig[ocisr.ModuleConfig],
	"ociobjectstorage":            validateModuleConfig[ociobjectstorage.ModuleConfig],
	"nautobot":                    validateModuleConfig[nautobot.ModuleConfig],
	"scriptnoderegistrypopulator": validateModuleConfig[scriptnoderegistrypopulator.ModuleConfig],
	"syncnoderegistry":            validateModuleConfig[syncnoderegistry.ModuleConfig],
	"monitor":                     validateModuleConfig[monitor.ModuleConfig],
	"causalgraph":                 validateModuleConfig[causalgraphmodule.ModuleConfig],
	"modelrec":                    validateModuleConfig[modelrec.ModuleConfig],
	"analysis":                    validateModuleConfig[analysis.ModuleConfig],
	"providerrecidivism":          validateModuleConfig[providerrecidivism.ModuleConfig],
	"agent":                       validateModuleConfig[agent.ModuleConfig],
	"truant":                      validateModuleConfig[truant.ModuleConfig],
	"http":                        validateModuleConfig[httpmodule.ModuleConfig],
	"kv":                          validateModuleConfig[kv.ModuleConfig],
	"jira":                        validateModuleConfig[jira.ModuleConfig],
	"teleport":                    validateModuleConfig[teleport.ModuleConfig],
	"maestro":                     validateModuleConfig[maestro.ModuleConfig],
}

// staticModulePrefixValidators covers the named-instance families
// (objectstore_reports, bcm_primary, ...). Consulted only when no exact
// name matches; the first matching prefix wins.
var staticModulePrefixValidators = []struct {
	prefix   string
	validate moduleConfigValidator
}{
	{prefix: "objectstore_", validate: validateModuleConfig[objectstore.ModuleConfig]},
	{prefix: "jirasm_", validate: validateModuleConfig[jirasm.ModuleConfig]},
	{prefix: "jsmassets_", validate: validateModuleConfig[jsmassets.ModuleConfig]},
	{prefix: "bcm_", validate: validateModuleConfig[bcm.ModuleConfig]},
	{prefix: "llm", validate: validateModuleConfig[llm.ModuleConfig]},
}

func validateConfiguredModuleConfig(config *ParsedTOMLConfig, name string) error {
	if r, ok := modules.LookupConstruct(name); ok {
		if _, err := registryConfig(config, r); err != nil {
			return fmt.Errorf("module config %q: %w", name, err)
		}
		return nil
	}
	validate, ok := staticModuleConfigValidators[name]
	if !ok {
		for _, family := range staticModulePrefixValidators {
			if strings.HasPrefix(name, family.prefix) {
				validate = family.validate
				break
			}
		}
	}
	if validate == nil {
		return nil
	}
	if err := validate(config, name); err != nil {
		return fmt.Errorf("module config %q: %w", name, err)
	}
	return nil
}

// processRuntimeModules are the modules the static loader builds even when
// tenants load their own: the process-wide Starlark runtime that compiles
// scripts before any tenant is known. Registered builtins join through
// inProcessRuntime and are not listed. Everything else is per tenant.
// TODO: replace the list with a process-runtime marker on the module config,
// read into modules.Registered like Builtin. metrics registers already, and
// the others take the marker as they register.
var processRuntimeModules = map[string]bool{
	"archive": true, "builtins": true, "globals": true, "messaging": true,
	"metrics": true, "patterns": true, "stringutils": true,
}

// inProcessRuntime reports whether the static loader builds name under
// DynamicLoading. A registered builtin always qualifies: scripts call its
// functions by bare name, so the runtime that compiles them needs it.
func inProcessRuntime(name string) bool {
	if r, ok := modules.LookupConstruct(name); ok && r.Builtin {
		return true
	}
	return processRuntimeModules[name]
}

// loadStaticModules loads specs and returns the load error of any registered
// builtin LoadAll did not build. A builtin is never optional, since scripts
// call its functions by bare name, but LoadAll skips a module that reads as
// not configured, such as one whose hard dependency is a tenant module stubbed
// under DynamicLoading.
func loadStaticModules(specs []modules.ModuleSpec) ([]modules.ModuleFeatures, error) {
	loader := modules.NewLoader(specs...)
	loaded, err := loader.LoadAll()
	if err != nil {
		return nil, err
	}
	for _, r := range modules.RegisteredConstructs() {
		if !r.Builtin {
			continue
		}
		if _, err = loader.LoadByName(r.Name); err != nil {
			return nil, fmt.Errorf("builtin %q did not load: %w", r.Name, err)
		}
	}
	return loaded, nil
}

// NewModulesFromParsedTOMLConfig builds the single-tenant module set from the
// same spec list the dynamic loader uses, against the process worker and
// Maestro, then wires routes, scopes, file sources, materialized views,
// persistent workflows and the UI registry, which stay process-wide.
func NewModulesFromParsedTOMLConfig(
	ctx context.Context,
	parsedTOMLConfig *ParsedTOMLConfig,
	authMux *authz.AuthorizedMux,
	dbPool *pgxpool.Pool,
	logger *slog.Logger,
	m *core.Maestro,
	opts ...ModuleLoadOption,
) (*ModuleLoadResult, error) {
	loadOptions := moduleLoadOptions{}
	for _, opt := range opts {
		opt(&loadOptions)
	}
	c := parsedTOMLConfig.moduleConfig
	w := m.Worker
	tc := m.Client

	infra := ModuleInfra{
		Infra: modules.Infra{
			Pool:                   dbPool,
			Logger:                 logger,
			Store:                  m.Store,
			Runtime:                m.Runtime,
			TenantWorkflowExecutor: m.TenantWorkflowExecutor,
			Config:                 c,
			Core:                   m,
		},
		NICoCallHomeDispatcher: loadOptions.nicoCallHomeDispatcher,
		constructors:           loadOptions.constructors,
		agentOptions:           loadOptions.agentOptions,
	}

	specs := moduleSpecs(parsedTOMLConfig, infra)
	if DynamicLoading {
		// Tenant modules stay in the list as not-configured stubs rather than
		// vanishing, so a process-runtime module's optional dependency on one
		// reads as absent, the way it does on a deployment without that table.
		for i, spec := range specs {
			if inProcessRuntime(spec.Name) {
				continue
			}
			name := spec.Name
			specs[i].Load = func(*modules.Loader) (modules.ModuleFeatures, error) {
				return modules.ModuleFeatures{}, fmt.Errorf("%w: %q is loaded per tenant", modules.ErrDependencyNotConfigured, name)
			}
		}
	}
	loaded, err := loadStaticModules(specs)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(loaded, func(a, b modules.ModuleFeatures) int { return strings.Compare(a.Name, b.Name) })

	mods := map[string]scriptrt.Module{}
	var options []scriptrt.ModuleOptions
	for _, features := range loaded {
		if features.Module == nil {
			continue
		}
		if features.IsBuiltin {
			options = append(options, scriptrt.WithBuiltin(features.Module))
			continue
		}
		mods[features.Name] = features.Module
		options = append(options, scriptrt.WithModule(features.Name, features.Module))
	}

	registerModuleScopes(mods)
	registerModuleRoutes(authMux, mods)
	registerFileSources(mods)

	// Register materialized view refresh schedules for modules that implement MaterializedViewProvider
	if dbPool != nil {
		m.MaterializedViewManager = core.NewMaterializedViewManager(dbPool, tc, w, logger)

		for moduleName, mod := range mods {
			if provider, ok := mod.(core.MaterializedViewProvider); ok {
				for _, mvConfig := range provider.MaterializedViewManagerConfigs() {
					if err := m.MaterializedViewManager.Register(ctx, mvConfig); err != nil {
						logger.Warn("Failed to register materialized view refresh",
							"module", moduleName,
							"view", mvConfig.Name,
							"error", err)
					}
				}
			}
		}
	}

	runtimeCtx := tenantcontext.WithTenantUUIDInContext(ctx, tenant.DefaultTenantUUID.String())
	if err := registerPersistentWorkflows(runtimeCtx, mods, w, tc); err != nil {
		return nil, err
	}

	// Collect UI registrations from modules that implement UIRegistrar
	reg := tenant.NewUIRegistry()
	for _, mod := range mods {
		if registrar, ok := mod.(tenant.UIRegistrar); ok {
			reg.Register(registrar.RegisterUI())
		}
	}

	var maintenanceModeSetter func(ctx context.Context, enabled bool, updatedBy string) error
	type maintenanceModeManager interface {
		SetMaintenanceMode(ctx context.Context, enabled bool, updatedBy string) error
	}
	if ff, ok := mods["featureflags"].(maintenanceModeManager); ok {
		maintenanceModeSetter = ff.SetMaintenanceMode
	}

	return &ModuleLoadResult{
		Modules:               scriptrt.NewModules(options...),
		UIRegistry:            reg,
		MaintenanceModeSetter: maintenanceModeSetter,
	}, nil
}

func registerPersistentWorkflows(ctx context.Context, moduleMap map[string]scriptrt.Module, w worker.Worker, tc client.Client) error {
	for _, registration := range modules.RegisteredConstructs() {
		for _, spec := range registration.GlobalPersistentWorkflows {
			if err := registerPersistentWorkflow(ctx, registration.Name, spec, w, tc); err != nil {
				return err
			}
		}
	}
	for moduleName, mod := range moduleMap {
		provider, ok := mod.(persistentWorkflowProvider)
		if !ok {
			continue
		}
		for _, spec := range provider.PersistentWorkflowSpecs() {
			if err := registerPersistentWorkflow(ctx, moduleName, spec, w, tc); err != nil {
				return err
			}
		}
	}
	return nil
}

func registerPersistentWorkflow(ctx context.Context, moduleName string, spec temporalutil.PersistentWorkflowSpec, w worker.Worker, tc client.Client) error {
	w.RegisterWorkflow(spec.WorkflowName, spec.Workflow)
	if err := temporalutil.StartOrSignalGlobalPersistentWorkflow(ctx, tc, w.TaskQueue(), spec); err != nil {
		return fmt.Errorf("failed to apply persistent workflow %s for module %s: %w", spec.WorkflowID, moduleName, err)
	}
	return nil
}

func registerFileSources(moduleMap map[string]scriptrt.Module) {
	registerFileSourceSpecs(moduleMap, scriptrt.RegisterFileSource)
}

func registerFileSourceSpecs(moduleMap map[string]scriptrt.Module, register func(string, scriptrt.FileSource)) {
	for _, mod := range moduleMap {
		provider, ok := mod.(fileSourceProvider)
		if !ok {
			continue
		}
		for _, spec := range provider.FileSourceSpecs() {
			register(spec.Name, spec.Source)
		}
	}
}
