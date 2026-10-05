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
	"log/slog"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/cspdiscovereddomainsstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/topology"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/agent"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/analysis"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/archive"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/artifacts"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian/jira"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian/jirasm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian/jsmassets"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/bcm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/builtins"
	causalgraphmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/causalgraph"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/childworkflows"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/claim"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/cycletracker"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/domains"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/enroot"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/filetransfer"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/gcp"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/globals"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/grafana"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/healthmonitor"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	httpmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kubernetes"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kv"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/lakehouse"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/maestro"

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
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/providerrecidivism"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/recidivism"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/redfish"

	signalstoremod "github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slack"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/ssh"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/stringutils"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/teleport"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/truant"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/validation"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/workflows"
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
	agentOptions []agent.ModuleOption
	nicoOptions  []nico.ModuleOption
}

// ModuleLoadOption supplies construction-only module dependencies.
type ModuleLoadOption func(*moduleLoadOptions)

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
		loadOptions.nicoOptions = append(loadOptions.nicoOptions, nico.WithCallHomeDispatcher(dispatcher))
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
// ModuleConfig validation used by the runtime loader to every recognized
// [modules] table. Unknown tables are left opaque for extension modules.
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

func validateConfiguredModuleConfig(config *ParsedTOMLConfig, name string) error {
	var err error
	switch name {
	case "signalstore":
		err = validateModuleConfig[signalstoremod.ModuleConfig](config, name)
	case "mqtt":
		err = validateModuleConfig[mqtt.ModuleConfig](config, name)
	case "featureflags":
		err = validateModuleConfig[featureflags.ModuleConfig](config, name)
	case "claim":
		err = validateModuleConfig[claim.ModuleConfig](config, name)
	case "testing":
		err = validateModuleConfig[scriptrt.TestingModuleConfig](config, name)
	case "noderegistry":
		err = validateModuleConfig[noderegistry.ModuleConfig](config, name)
	case "ssh":
		err = validateModuleConfig[ssh.ModuleConfig](config, name)
	case "kubernetes":
		err = validateModuleConfig[kubernetes.ModuleConfig](config, name)
	case "redfish":
		err = validateModuleConfig[redfish.ModuleConfig](config, name)
	case "command":
		err = validateModuleConfig[command.ModuleConfig](config, name)
	case "slack":
		err = validateModuleConfig[slack.ModuleConfig](config, name)
	case "history":
		err = validateModuleConfig[history.ModuleConfig](config, name)

	case "artifacts":
		err = validateModuleConfig[artifacts.ModuleConfig](config, name)
	case "slurm":
		err = validateModuleConfig[slurm.ModuleConfig](config, name)
	case "recidivism":
		err = validateModuleConfig[recidivism.ModuleConfig](config, name)
	case "objectstore":
		err = validateModuleConfig[objectstore.ModuleConfig](config, name)
	case "filetransfer":
		err = validateModuleConfig[filetransfer.ModuleConfig](config, name)
	case "enroot":
		err = validateModuleConfig[enroot.ModuleConfig](config, name)

	case "grafana":
		err = validateModuleConfig[grafana.ModuleConfig](config, name)

	case "ocicompute":
		err = validateModuleConfig[ocicompute.ModuleConfig](config, name)
	case "nico":
		err = validateModuleConfig[nico.ModuleConfig](config, name)

	case "gcp":
		err = validateModuleConfig[gcp.ModuleConfig](config, name)
	case "ocisr":
		err = validateModuleConfig[ocisr.ModuleConfig](config, name)
	case "ociobjectstorage":
		err = validateModuleConfig[ociobjectstorage.ModuleConfig](config, name)
	case "nautobot":
		err = validateModuleConfig[nautobot.ModuleConfig](config, name)
	case "scriptnoderegistrypopulator":
		err = validateModuleConfig[scriptnoderegistrypopulator.ModuleConfig](config, name)
	case "syncnoderegistry":
		err = validateModuleConfig[syncnoderegistry.ModuleConfig](config, name)

	case "monitor":
		err = validateModuleConfig[monitor.ModuleConfig](config, name)
	case "causalgraph":
		err = validateModuleConfig[causalgraphmodule.ModuleConfig](config, name)
	case "modelrec":
		err = validateModuleConfig[modelrec.ModuleConfig](config, name)
	case "validation":
		err = validateModuleConfig[validation.ModuleConfig](config, name)
	case "analysis":
		err = validateModuleConfig[analysis.ModuleConfig](config, name)

	case "providerrecidivism":
		err = validateModuleConfig[providerrecidivism.ModuleConfig](config, name)
	case "agent":
		err = validateModuleConfig[agent.ModuleConfig](config, name)
	case "truant":
		err = validateModuleConfig[truant.ModuleConfig](config, name)
	case "http":
		err = validateModuleConfig[httpmodule.ModuleConfig](config, name)
	case "kv":
		err = validateModuleConfig[kv.ModuleConfig](config, name)
	case "jira":
		err = validateModuleConfig[jira.ModuleConfig](config, name)
	case "teleport":
		err = validateModuleConfig[teleport.ModuleConfig](config, name)

	case "maestro":
		err = validateModuleConfig[maestro.ModuleConfig](config, name)
	default:
		switch {
		case strings.HasPrefix(name, "objectstore_"):
			err = validateModuleConfig[objectstore.ModuleConfig](config, name)
		case strings.HasPrefix(name, "jirasm_"):
			err = validateModuleConfig[jirasm.ModuleConfig](config, name)
		case strings.HasPrefix(name, "jsmassets_"):
			err = validateModuleConfig[jsmassets.ModuleConfig](config, name)
		case strings.HasPrefix(name, "bcm_"):
			err = validateModuleConfig[bcm.ModuleConfig](config, name)
		case strings.HasPrefix(name, "llm"):
			err = validateModuleConfig[llm.ModuleConfig](config, name)
		}
	}
	if err != nil {
		return fmt.Errorf("module config %q: %w", name, err)
	}
	return nil
}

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
	p := parsedTOMLConfig // short name for passing into addModule and related functions

	rt := m.Runtime
	w := m.Worker
	tc := m.Client
	store := m.Store

	getEntrypoints := m.GetEntrypoints

	executeWorkflow := m.ExecuteWorkflowFromWorkflow
	cspStore := cspdiscovereddomainsstore.NewPgxCSPDiscoveredDomainsStore(dbPool)
	executeWorkflowCtx := m.ExecuteWorkflow
	executeChildWorkflow := m.ExecuteChildWorkflow
	queryWorkflowResult := m.QueryWorkflowResult

	executeFnForScript := m.ExecuteFnForScript

	tenantWorkflowExecutor := m.TenantWorkflowExecutor

	// the map is initialized with simple modules that are infallible
	mods := map[string]scriptrt.Module{
		"stringutils": stringutils.NewModule(),
		"metrics":     metrics.NewModule(w, otel.GetMeterProvider(), c.Datacenter, logger),
		"archive":     archive.NewModule(w),
		"globals":     globals.NewModule(),
		"patterns":    patterns.New(),
		"messaging":   messaging.New(),
	}

	moduleLoadErrs := []error{
		addModule(mods, p, "cycletracker", func() (scriptrt.Module, error) {
			return cycletracker.NewModule(), nil
		}),
		addModule(mods, p, "temporal", func() (scriptrt.Module, error) {
			mod, err := temporal.NewModule(c.TemporalUIBaseURL, c.MaestroHostname, w)
			if err != nil {
				return nil, err
			}
			return mod, nil
		}),
		addModuleIfConfigLoaded(mods, p, "signalstore", func(cfg *signalstoremod.ModuleConfig) (scriptrt.Module, error) {
			metricsModule, err := getExistingModule[*metrics.Module](mods, "metrics")
			if err != nil {
				return nil, err
			}
			return signalstoremod.New(cfg, w, signalstore.New(dbPool), metricsModule, c.TemporalUIBaseURL), nil
		}),
		addModuleIfConfigLoaded(mods, p, "mqtt", func(cfg *mqtt.ModuleConfig) (scriptrt.Module, error) {
			signalstoreModule, err := getExistingModule[*signalstoremod.Module](mods, signalstoremod.ModuleName)
			if err != nil {
				return nil, fmt.Errorf("mqtt module requires the signalstore module: %w", err)
			}
			return mqtt.NewModule(
				cfg,
				w,
				signalstoreModule,
				logger,
				mqtt.WithMachineStateWorkflowStarter(store, w.TaskQueue(), executeWorkflowCtx),
			)
		}),

		addModule(mods, p, "featureflags", func() (scriptrt.Module, error) {
			cfg, err := getConfig[featureflags.ModuleConfig](p, "featureflags")
			if err != nil {
				if errors.Is(err, ErrModuleNotFound) {
					// Use default config if not found in TOML
					cfg = &featureflags.ModuleConfig{}
				} else {
					return nil, fmt.Errorf("failed to load config for featureflags: %w", err)
				}
			}
			metricsModule, err := getExistingModule[*metrics.Module](mods, "metrics")
			if err != nil {
				return nil, err
			}
			return featureflags.NewModule(cfg, w, store, metricsModule, logger)
		}),

		addModuleIfConfigLoaded(mods, p, "claim", func(claimCfg *claim.ModuleConfig) (scriptrt.Module, error) {
			return claim.New(claimCfg, w, dbPool, logger)
		}),

		addModuleIfConfigLoaded(mods, p, "testing", func(testingCfg *scriptrt.TestingModuleConfig) (scriptrt.Module, error) {
			return scriptrt.NewTestingModuleWithConfig(w, testingCfg), nil
		}),
		addModule(mods, p, "noderegistry", func() (scriptrt.Module, error) {
			metricsModule, err := getExistingModule[*metrics.Module](mods, "metrics")
			if err != nil {
				return nil, err
			}
			nrCfg, _ := getConfig[noderegistry.ModuleConfig](p, "noderegistry")
			return noderegistry.NewModule(w, dbPool, metricsModule, store, knowledge.New(dbPool), nrCfg, resolveClusterID(p), nil, m.TenantWorkflowExecutor)
		}),
		addModuleIfConfigLoaded(mods, p, "ssh", func(sshCfg *ssh.ModuleConfig) (scriptrt.Module, error) {
			noderegistryModule, err := getExistingModule[*noderegistry.Module](mods, "noderegistry")
			if err != nil {
				return nil, err
			}
			featureFlagsModule, err := getExistingModule[*featureflags.Module](mods, "featureflags")
			if err != nil {
				return nil, err
			}
			return ssh.NewModule(sshCfg, w, noderegistryModule, featureFlagsModule, c.Datacenter)
		}),
		addModuleIfConfigLoaded(mods, p, kubernetes.ModuleName, func(k8sCfg *kubernetes.ModuleConfig) (scriptrt.Module, error) {
			ssModule, _ := getOptionalExistingModule[*signalstoremod.Module](mods, signalstoremod.ModuleName)
			return kubernetes.NewModule(k8sCfg, w, store, executeWorkflowCtx, dbPool, ssModule, m.TenantWorkflowExecutor)
		}),
		addModuleIfConfigLoaded(mods, p, "redfish", func(redfishCfg *redfish.ModuleConfig) (scriptrt.Module, error) {
			sshModule, _ := getExistingModule[*ssh.Module](mods, "ssh")
			// Pass nil to use the static REDFISH_PASSWORD from config.
			// When a vault module is available, wire it here as a CredentialProvider instead.
			return redfish.NewModule(redfishCfg, w, sshModule, nil)
		}),
		addModuleIfConfigLoaded(mods, p, "command", func(commandCfg *command.ModuleConfig) (scriptrt.Module, error) {
			executors := map[string]command.CommandExecutor{}
			sshModule, _ := getExistingModule[*ssh.Module](mods, "ssh")
			if sshModule != nil {
				executors["ssh"] = sshModule
			}
			featureFlagsModule, err := getExistingModule[*featureflags.Module](mods, "featureflags")
			if err != nil {
				return nil, err
			}
			if len(executors) == 0 {
				return nil, fmt.Errorf("no command executors available, at least one must be loaded")
			}
			return command.NewModule(commandCfg, executors, featureFlagsModule)
		}),

		addModuleIfConfigLoaded(mods, p, "slack", func(slackCfg *slack.ModuleConfig) (scriptrt.Module, error) {
			return slack.NewModule(slackCfg, w)
		}),
		addModuleIfConfigLoaded(mods, p, "history", func(historyCfg *history.ModuleConfig) (scriptrt.Module, error) {
			return history.NewModule(historyCfg, c.TemporalUIBaseURL, dbPool, w, logger)
		}),

		addModuleIfConfigLoaded(mods, p, "lakehouse", func(cfg *lakehouse.ModuleConfig) (scriptrt.Module, error) {
			return lakehouse.NewModule(cfg, w, dbPool, logger, m.TenantWorkflowExecutor)
		}),
		addModule(mods, p, "artifacts", func() (scriptrt.Module, error) {
			cfg, err := getConfig[artifacts.ModuleConfig](p, "artifacts")
			if err != nil {
				if errors.Is(err, ErrModuleNotFound) {
					cfg = &artifacts.ModuleConfig{} // Use default config
				} else {
					return nil, fmt.Errorf("failed to load config for artifacts: %w", err)
				}
			}

			sshModule, err := getOptionalExistingModule[*ssh.Module](mods, "ssh")
			if err != nil {
				return nil, err
			}

			return artifacts.NewModule(w, *cfg, sshModule)
		}),
		addModuleIfConfigLoaded(mods, p, "slurm", func(slurmCfg *slurm.ModuleConfig) (scriptrt.Module, error) {
			historyModule, err := getExistingModule[*history.Module](mods, "history")
			if err != nil {
				return nil, err
			}
			metricsModule, err := getExistingModule[*metrics.Module](mods, "metrics")
			if err != nil {
				return nil, err
			}
			commandModule, err := getExistingModule[*command.Module](mods, "command")
			if err != nil {
				return nil, err
			}
			noderegistryModule, err := getExistingModule[*noderegistry.Module](mods, "noderegistry")
			if err != nil {
				return nil, err
			}
			sshModule, err := getExistingModule[*ssh.Module](mods, "ssh")
			if err != nil {
				return nil, err
			}
			// Create knowledge graph instance for temporal fact tracking
			knowledgeGraph := knowledge.New(dbPool)
			return slurm.NewModule(
				slurmCfg, w, store,
				executeWorkflowCtx,
				executeFnForScript,
				dbPool,
				historyModule, metricsModule,
				commandModule, noderegistryModule,
				knowledgeGraph,
				sshModule)
		}),
		addModuleIfConfigLoaded(mods, p, "recidivism", func(recidivismCfg *recidivism.ModuleConfig) (scriptrt.Module, error) {
			historyModule, err := getExistingModule[*history.Module](mods, "history")
			if err != nil {
				return nil, err
			}
			noderegistryModule, err := getExistingModule[*noderegistry.Module](mods, "noderegistry")
			if err != nil {
				return nil, err
			}
			// Use slurm's topology for domain-level recidivism (falls back to hostname prefix if not available)
			slurmModule, _ := getOptionalExistingModule[*slurm.Module](mods, "slurm")
			var topologyProvider recidivism.TopologyProvider
			if slurmModule != nil {
				topologyProvider = slurmModule
			}
			return recidivism.NewModule(recidivismCfg, historyModule, noderegistryModule, topologyProvider, c.Datacenter, w, logger)
		}),
		addModule(mods, p, "domains", func() (scriptrt.Module, error) {
			var topology domains.TopologyProvider
			var clusterIDFn func() string

			if slurmModule, _ := getOptionalExistingModule[*slurm.Module](mods, "slurm"); slurmModule != nil {
				topology = slurmDomainsTopologyAdapter{sm: slurmModule}
				clusterIDFn = slurmModule.GetClusterID
			} else if k8sModule, _ := getOptionalExistingModule[*kubernetes.Module](mods, "kubernetes"); k8sModule != nil {
				topology = k8sModule.GetActivities()
			}

			return domains.NewModule(topology, clusterIDFn, w, m.JoinCoordinator, dbPool)
		}),
		addModuleIfConfigLoaded(mods, p, "objectstore", func(objectstoreCfg *objectstore.ModuleConfig) (scriptrt.Module, error) {
			return objectstore.NewModule("objectstore", objectstoreCfg, w)
		}),
		addModuleForEachConfig(mods, p, "objectstore_*", func(moduleName string, objectstoreCfg *objectstore.ModuleConfig) (scriptrt.Module, error) {
			return objectstore.NewModule(moduleName, objectstoreCfg, w)
		}),
		addModuleIfConfigLoaded(mods, p, filetransfer.ModuleName, func(filetransferCfg *filetransfer.ModuleConfig) (scriptrt.Module, error) {
			commandModule, err := getExistingModule[*command.Module](mods, "command")
			if err != nil {
				return nil, fmt.Errorf("filetransfer module requires command: %w", err)
			}
			objectstoreModule, err := getExistingModule[*objectstore.Module](mods, "objectstore")
			if err != nil {
				return nil, fmt.Errorf("filetransfer module requires objectstore: %w", err)
			}
			return filetransfer.NewModule(filetransferCfg, commandModule, objectstoreModule)
		}),
		addModuleIfConfigLoaded(mods, p, enroot.ModuleName, func(enrootCfg *enroot.ModuleConfig) (scriptrt.Module, error) {
			commandModule, err := getExistingModule[*command.Module](mods, "command")
			if err != nil {
				return nil, fmt.Errorf("enroot module requires command: %w", err)
			}
			filetransferModule, err := getOptionalExistingModule[*filetransfer.Module](mods, filetransfer.ModuleName)
			if err != nil {
				return nil, fmt.Errorf("enroot module optional filetransfer dependency: %w", err)
			}
			return enroot.NewModule(enrootCfg, commandModule, filetransferModule)
		}),

		addModuleIfConfigLoaded(mods, p, "nautobot", func(nautobotCfg *nautobot.ModuleConfig) (scriptrt.Module, error) {
			return nautobot.NewModule(
				nautobotCfg,
				w,
				store,
				dbPool,
				w.TaskQueue(),
				executeWorkflowCtx,
				executeFnForScript,
			)
		}),

		addModuleIfConfigLoaded(mods, p, "grafana", func(grafanaCfg *grafana.ModuleConfig) (scriptrt.Module, error) {
			return grafana.NewModule(grafanaCfg, store, w.TaskQueue(), executeWorkflowCtx)
		}),

		addModuleForEachConfig(mods, p, "jirasm_*", func(moduleName string, jirasmCfg *jirasm.ModuleConfig) (scriptrt.Module, error) {
			sm, sw, err := jirasmCfg.JiraClients()
			if err != nil {
				return nil, err
			}
			signalstoreModule, err := getExistingModule[*signalstoremod.Module](mods, signalstoremod.ModuleName)
			if err != nil {
				return nil, err
			}
			return jirasm.New(jirasmCfg, moduleName, store, w, sm, sw, signalstoreModule, c.Datacenter, getEntrypoints, executeWorkflow)
		}),
		addModuleForEachConfig(mods, p, "jsmassets_*", func(moduleName string, jsmassetsCfg *jsmassets.ModuleConfig) (scriptrt.Module, error) {
			jsma, err := jsmassetsCfg.JiraAssetsClient()
			if err != nil {
				return nil, err
			}
			return jsmassets.New(jsmassetsCfg, moduleName, w, jsma), nil
		}),
		addModuleIfConfigLoaded(mods, p, ocicompute.ModuleName, func(ocicomputeCfg *ocicompute.ModuleConfig) (scriptrt.Module, error) {
			sig, err := getExistingModule[*signalstoremod.Module](mods, signalstoremod.ModuleName)
			if err != nil {
				return nil, err
			}
			return ocicompute.NewModule(ocicomputeCfg, w, rt, sig, getEntrypoints, executeWorkflow, ocicompute.LegacyTemporalModuleName)
		}),
		addModuleForEachConfig(mods, p, "bcm_*", func(moduleName string, bcmCfg *bcm.ModuleConfig) (scriptrt.Module, error) {
			// Get the OCI compute module if available and integration is enabled
			var ociComputeModule bcm.OciComputeProvider
			if bcmCfg.EnableOciBCM {
				var err error
				ociComputeModule, err = getExistingModule[*ocicompute.Module](mods, ocicompute.ModuleName)
				if err != nil {
					ociComputeModule = nil
				}
			}
			featureFlagsModule, err := getExistingModule[*featureflags.Module](mods, "featureflags")
			if err != nil {
				return nil, err
			}
			commandModule, err := getOptionalExistingModule[*command.Module](mods, "command")
			if err != nil {
				return nil, err
			}
			sshModule, err := getOptionalExistingModule[*ssh.Module](mods, "ssh")
			if err != nil {
				return nil, err
			}

			var kg knowledge.Graph
			if dbPool != nil {
				kg = knowledge.New(dbPool)
			}
			return bcm.NewModule(moduleName, bcmCfg, w, store, rt, getEntrypoints, executeWorkflow, ociComputeModule, featureFlagsModule, commandModule, sshModule, c.Datacenter, cspStore, kg)
		}),

		addModuleIfConfigLoaded(mods, p, "nico", func(nicoCfg *nico.ModuleConfig) (scriptrt.Module, error) {
			return nico.NewModule(nicoCfg, w, loadOptions.nicoOptions...)
		}),

		// GCP is loaded after bcm_* so that it can optionally depend on a named BCM module.
		addModuleIfConfigLoaded(mods, p, "gcp", func(gcpCfg *gcp.ModuleConfig) (scriptrt.Module, error) {
			bcmModule, err := getOptionalExistingModule[*bcm.Module](mods, gcpCfg.BCMModuleName)
			if err != nil {
				return nil, err
			}
			var kg knowledge.Graph
			if dbPool != nil {
				kg = knowledge.New(dbPool)
			}
			return gcp.NewModule(gcpCfg, w, getEntrypoints, executeWorkflow, bcmModule, cspStore, kg)
		}),
		addModuleIfConfigLoaded(mods, p, ocisr.ModuleName, func(ocisrCfg *ocisr.ModuleConfig) (scriptrt.Module, error) {
			sig, err := getExistingModule[*signalstoremod.Module](mods, signalstoremod.ModuleName)
			if err != nil {
				return nil, err
			}
			return ocisr.NewModule(ocisrCfg, w, sig, dbPool)
		}),
		addModuleIfConfigLoaded(mods, p, ociobjectstorage.ModuleName, func(ociOsCfg *ociobjectstorage.ModuleConfig) (scriptrt.Module, error) {
			return ociobjectstorage.NewModule(ociOsCfg, w)
		}),
		addModuleIfConfigLoaded(mods, p, "scriptnoderegistrypopulator", func(cfg *scriptnoderegistrypopulator.ModuleConfig) (scriptrt.Module, error) {
			return scriptnoderegistrypopulator.NewModule(
				cfg,
				w.TaskQueue(),
				executeChildWorkflow,
				queryWorkflowResult,
				getEntrypoints,
				core.RegisterEntrypoint,
			)
		}),
		addModuleIfConfigLoaded(mods, p, "syncnoderegistry", func(syncnoderegistryCfg *syncnoderegistry.ModuleConfig) (scriptrt.Module, error) {
			noderegistryModule, err := getExistingModule[*noderegistry.Module](mods, "noderegistry")
			if err != nil {
				return nil, err
			}

			metricsModule, err := getExistingModule[*metrics.Module](mods, "metrics")
			if err != nil {
				return nil, err
			}

			scriptModule, err := getOptionalExistingModule[*scriptnoderegistrypopulator.Module](mods, "scriptnoderegistrypopulator")
			if err != nil {
				return nil, err
			}

			k8sModule, err := getOptionalExistingModule[*kubernetes.Module](mods, kubernetes.ModuleName)
			if err != nil {
				return nil, err
			}

			nautobotModule, err := getOptionalExistingModule[*nautobot.Module](mods, "nautobot")
			if err != nil {
				return nil, err
			}

			return syncnoderegistry.NewModule(
				syncnoderegistryCfg,
				w,
				noderegistryModule,
				scriptModule,
				k8sModule,
				nautobotModule,
				metricsModule,
			)
		}),

		addModuleIfConfigLoaded(mods, p, monitor.ModuleName, func(monitorCfg *monitor.ModuleConfig) (scriptrt.Module, error) {
			historyModule, err := getExistingModule[*history.Module](mods, "history")
			if err != nil {
				return nil, err
			}
			slurmModule, err := getOptionalExistingModule[*slurm.Module](mods, "slurm")
			if err != nil {
				return nil, err
			}
			noderegistryModule, err := getOptionalExistingModule[*noderegistry.Module](mods, "noderegistry")
			if err != nil {
				return nil, err
			}
			return monitor.NewModule(monitorCfg, c.Datacenter, historyModule, slurmModule, noderegistryModule, c.TemporalUIBaseURL, c.WorkflowLogsBaseURL, logger)
		}),
		addModuleForEachConfig(mods, p, "llm*", func(moduleName string, llmCfg *llm.ModuleConfig) (scriptrt.Module, error) {
			return llm.NewModule(*llmCfg, moduleName, w)
		}),
		addModuleIfConfigLoaded(mods, p, causalgraphmodule.ModuleName, func(causalgraphCfg *causalgraphmodule.ModuleConfig) (scriptrt.Module, error) {
			cfg := causalgraphCfg.WithDefaults()
			llmModule, err := getExistingModule[*llm.Module](mods, "llm")
			if err != nil {
				return nil, err
			}
			return causalgraphmodule.NewModule(cfg, llmModule, dbPool, logger)
		}),
		addModuleIfConfigLoaded(mods, p, "modelrec", func(modelrecCfg *modelrec.ModuleConfig) (scriptrt.Module, error) {
			llmModule, err := getExistingModule[*llm.Module](mods, modelrecCfg.LLMModuleName)
			if err != nil {
				return nil, err
			}
			objectstoreModule, err := getExistingModule[*objectstore.Module](mods, "objectstore")
			if err != nil {
				return nil, err
			}
			return modelrec.NewModule(modelrecCfg, llmModule, objectstoreModule, dbPool, w)
		}),
		addModuleIfConfigLoaded(mods, p, "validation", func(validationCfg *validation.ModuleConfig) (scriptrt.Module, error) {
			objectstoreModule, err := getOptionalExistingModule[*objectstore.Module](mods, "objectstore")
			if err != nil {
				return nil, err
			}
			validationModule, err := validation.NewModule(validationCfg, w, objectstoreModule, logger)
			if err != nil {
				return nil, fmt.Errorf("failed to create validation module: %w", err)
			}
			return validationModule, nil
		}),
		addModuleIfConfigLoaded(mods, p, "analysis", func(analysisCfg *analysis.ModuleConfig) (scriptrt.Module, error) {
			cfg := analysisCfg.WithDefaults()
			llmModule, err := getExistingModule[*llm.Module](mods, "llm")
			if err != nil {
				return nil, err
			}
			causalGraphModule, err := getOptionalExistingModule[*causalgraphmodule.Module](mods, causalgraphmodule.ModuleName)
			if err != nil {
				return nil, err
			}
			options := []analysis.ModuleOption{analysis.WithDBPool(dbPool)}
			if causalGraphModule != nil {
				options = append(options, analysis.WithCausalGraphBuilder(causalGraphModule.Builder()))
			}
			return analysis.NewModule(cfg, llmModule, rt, logger, w, options...)
		}),

		addModuleIfConfigLoaded(mods, p, "providerrecidivism", func(prCfg *providerrecidivism.ModuleConfig) (scriptrt.Module, error) {
			return providerrecidivism.NewModule(w, logger, dbPool), nil
		}),
		addModuleIfConfigLoaded(mods, p, agent.ModuleName, func(agentCfg *agent.ModuleConfig) (scriptrt.Module, error) {
			llmModule, err := getExistingModule[*llm.Module](mods, llm.ModuleName)
			if err != nil {
				return nil, err
			}

			metricsModule, err := getExistingModule[*metrics.Module](mods, "metrics")
			if err != nil {
				return nil, err
			}

			m, err := agent.NewModule(*agentCfg, llmModule, rt, logger, w, metricsModule, dbPool, store, c.TemporalUIBaseURL, tenantWorkflowExecutor, agent.AgentWorkflowName, loadOptions.agentOptions...)
			if err != nil {
				return nil, err
			}

			return m, nil
		}),
		addModuleIfConfigLoaded(mods, p, "truant", func(truantCfg *truant.ModuleConfig) (scriptrt.Module, error) {
			slurmModule, err := getOptionalExistingModule[*slurm.Module](mods, "slurm")
			if err != nil {
				return nil, err
			}
			if fc := truantCfg.FactCheckActionHandlerConfig; fc != nil && fc.Enabled && slurmModule != nil && fc.ClusterID != slurmModule.GetClusterID() {
				return nil, fmt.Errorf("truant fact_check cluster_id (%s) must match the slurm module cluster ID (%s)", fc.ClusterID, slurmModule.GetClusterID())
			}
			metricsModule, err := getExistingModule[*metrics.Module](mods, "metrics")
			if err != nil {
				return nil, err
			}
			return truant.NewModule(truantCfg, w, store, w.TaskQueue(), executeWorkflowCtx, slurmModule, metricsModule, c.Datacenter)
		}),
		addModule(mods, p, "healthmonitor", func() (scriptrt.Module, error) {
			return healthmonitor.NewModule(
				w,
				tc,
				store,
				getEntrypoints,
				executeChildWorkflow,
				queryWorkflowResult,
				logger,
				c.TemporalUIBaseURL,
				m.TenantWorkflowExecutor,
				identity.TenantIdentity{
					TenantUUID: tenant.DefaultTenantUUID.String(),
					TenantID:   tenant.DefaultTenantID,
				},
			)
		}),
		addModule(mods, p, "childworkflow", func() (scriptrt.Module, error) {
			return childworkflows.New(m, w.TaskQueue()), nil
		}),
		addModuleIfConfigLoaded(mods, p, "http", func(cfg *httpmodule.ModuleConfig) (scriptrt.Module, error) {
			return httpmodule.NewModule(cfg, w)
		}),
		addModuleIfConfigLoaded(mods, p, "kv", func(_ *kv.ModuleConfig) (scriptrt.Module, error) {
			return kv.NewModule(w, dbPool), nil
		}),
		addModuleIfConfigLoaded(mods, p, jira.ModuleName, func(config *jira.ModuleConfig) (scriptrt.Module, error) {
			signalstoreModule, err := getOptionalExistingModule[*signalstoremod.Module](mods, signalstoremod.ModuleName)
			if err != nil {
				return nil, err
			}
			return jira.New(store, w, *config, signalstoreModule, getEntrypoints, executeWorkflow)
		}),
		addModuleIfConfigLoaded(mods, p, "teleport", func(teleportCfg *teleport.ModuleConfig) (scriptrt.Module, error) {
			metricsModule, err := getExistingModule[*metrics.Module](mods, "metrics")
			if err != nil {
				return nil, err
			}
			return teleport.NewModule(teleportCfg, w, metricsModule, knowledge.New(dbPool))
		}),

		addModuleIfConfigLoaded(mods, p, "maestro", func(config *maestro.ModuleConfig) (scriptrt.Module, error) {
			signalstoreModule, err := getExistingModule[*signalstoremod.Module](mods, signalstoremod.ModuleName)
			if err != nil {
				return nil, err
			}
			mod, err := maestro.NewModule(config, store, w, signalstoreModule, m)
			if err != nil {
				return nil, err
			}
			return mod, nil
		}),
	}
	if err := errors.Join(moduleLoadErrs...); err != nil {
		return nil, err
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

	slurmModule, err := getOptionalExistingModule[*slurm.Module](mods, "slurm")
	if err != nil {
		return nil, err
	}
	builtinConfig := builtins.BuiltinModuleConfig{
		ClusterIdGetter: slurmModule.GetClusterID,
	}

	builtinsModule, err := builtins.NewModule(builtinConfig, w)
	if err != nil {
		return nil, err
	}

	options := []scriptrt.ModuleOptions{
		scriptrt.WithBuiltin(builtinsModule),
		scriptrt.WithBuiltin(workflows.NewModule(store)),
	}

	for name, mod := range mods {
		options = append(options, scriptrt.WithModule(name, mod))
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
	for moduleName, mod := range moduleMap {
		provider, ok := mod.(persistentWorkflowProvider)
		if !ok {
			continue
		}
		for _, spec := range provider.PersistentWorkflowSpecs() {
			w.RegisterWorkflow(spec.WorkflowName, spec.Workflow)
			if err := temporalutil.StartOrSignalGlobalPersistentWorkflow(ctx, tc, w.TaskQueue(), spec); err != nil {
				return fmt.Errorf("failed to apply persistent workflow %s for module %s: %w", spec.WorkflowID, moduleName, err)
			}
		}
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

// addModule is used to load modules that don't have a configuration, but can fail upon creation. To
// load modules that cannot fail upon creation, simply add it to the map manually.
func addModule(
	moduleMap map[string]scriptrt.Module,
	parsedTOMLConfig *ParsedTOMLConfig,
	moduleName string,
	createModuleFn func() (scriptrt.Module, error),
) error {
	// we don't want to load default module when operating in multitenant with dynamic loader
	if DynamicLoading {
		return nil
	}

	module, err := createModuleFn()
	if err != nil {
		return fmt.Errorf("failed to create module %s: %w", moduleName, err)
	}
	if module != nil && !reflect.ValueOf(module).IsNil() {
		moduleMap[moduleName] = module
	}
	return nil
}

// addModuleIfConfigLoaded is used to load modules that have a configuration. If the configuration doesn't
// exist, then the function returns without an error.
func addModuleIfConfigLoaded[C modules.ModuleConfig](
	moduleMap map[string]scriptrt.Module,
	parsedConfigTOML *ParsedTOMLConfig,
	moduleName string,
	createModuleFn func(config *C) (scriptrt.Module, error),
) error {
	if DynamicLoading {
		return nil
	}

	cfg, err := getConfig[C](parsedConfigTOML, moduleName)
	if err != nil {
		if errors.Is(err, ErrModuleNotFound) {
			return nil
		}
		return fmt.Errorf("failed to load config for module %s: %w", moduleName, err)
	}
	module, err := createModuleFn(cfg)
	if err != nil {
		return fmt.Errorf("failed to create module %s: %w", moduleName, err)
	}
	if module != nil && !reflect.ValueOf(module).IsNil() {
		moduleMap[moduleName] = module
	}
	return nil
}

// addModuleForEachConfig is used to load modules that have multiple configurations. The patternName that is
// passed in needs to contain a '*' character, and the matched configuration entries are passed to the
// `createModuleFn`.
func addModuleForEachConfig[C modules.ModuleConfig](
	moduleMap map[string]scriptrt.Module,
	parsedConfigTOML *ParsedTOMLConfig,
	patternName string,
	createModuleFn func(moduleName string, config *C) (scriptrt.Module, error),
) error {
	if !strings.Contains(patternName, "*") {
		return fmt.Errorf("pattern name (%s) must have a '*'", patternName)
	}
	if DynamicLoading {
		return nil
	}

	for moduleName := range parsedConfigTOML.modules {
		if !matchesWildcardPattern(patternName, moduleName) {
			continue
		}
		cfg, err := getConfig[C](parsedConfigTOML, moduleName)
		if err != nil {
			return fmt.Errorf("failed to load config for module %s: %w", moduleName, err)
		}
		module, err := createModuleFn(moduleName, cfg)
		if err != nil {
			return fmt.Errorf("failed to create module %s: %w", moduleName, err)
		}
		if module != nil && !reflect.ValueOf(module).IsNil() {
			moduleMap[moduleName] = module
		}
	}

	return nil
}

// getExistingModule is used to handle dependencies between modules. If the needed module doesn't exist, then the
// function returns with an error.
func getExistingModule[M scriptrt.Module](moduleMap map[string]scriptrt.Module, neededModuleName string) (M, error) {
	var emptyModule M
	module, ok := moduleMap[neededModuleName]
	if !ok {
		return emptyModule, fmt.Errorf("the %s module is not loaded", neededModuleName)
	}
	return getConcreteModule[M](neededModuleName, module)
}

// getOptionalExistingModule is used to handle dependencies between modules. If the needed module doesn't exist, then the
// function returns with the zero-value of the module.
func getOptionalExistingModule[M scriptrt.Module](moduleMap map[string]scriptrt.Module, neededModuleName string) (M, error) {
	var emptyModule M
	module, ok := moduleMap[neededModuleName]
	if !ok {
		return emptyModule, nil
	}
	return getConcreteModule[M](neededModuleName, module)
}

func getConcreteModule[M scriptrt.Module](moduleName string, module scriptrt.Module) (M, error) {
	var emptyModule M
	concreteModule, ok := module.(M)
	if !ok {
		return emptyModule, fmt.Errorf("%s module is an unexpected type", moduleName)
	}
	return concreteModule, nil
}

func wildCardToRegexp(pattern string) string {
	if pattern == "" {
		return "^$"
	}
	var result strings.Builder
	for i, literal := range strings.Split(pattern, "*") {

		// Replace * with .*
		if i > 0 {
			result.WriteString(".*")
		}

		// Quote any regular expression meta characters in the
		// literal text.
		result.WriteString(regexp.QuoteMeta(literal))
	}

	return result.String()
}

func matchesWildcardPattern(pattern string, value string) bool {
	result, _ := regexp.MatchString(wildCardToRegexp(pattern), value)
	return result
}
