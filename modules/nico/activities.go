// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	nicogrpc "github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/grpc"
	nicorest "github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/rest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/ssaauth"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/sshexec"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/vaultssh"
)

// dataHallEntry holds the REST and gRPC clients available for one data hall.
type dataHallEntry struct {
	cluster      string
	siteID       string
	maestroVPCID string
	client       *client
	admin        *adminClient
	// agentCallHome distinguishes a hall that can never have an Agent session
	// (direct — a permanent route failure) from one whose Agent is merely
	// reconnecting (retryable). The dispatcher reports both as a missing
	// session, so the route must be classified before dialing.
	agentCallHome bool
}

// Client returns the NICo REST client or raises an error if not defined
func (dh *dataHallEntry) Client() (*client, error) {
	if dh.client == nil {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("nico REST client not configured for data hall %q", dh.cluster),
			"nico_client_unavailable", nil,
		)
	}
	return dh.client, nil
}

// nicoActivityMetrics groups the module's observability instruments apart
// from the functional members of activities.
type nicoActivityMetrics struct {
	dpuPowerRequests       metric.Int64Counter
	dpuReprovisionRequests metric.Int64Counter
	// sshDialDuration is the latency signal for the tunnel dial plus SSH
	// handshake; a slow Agent hop is invisible in command output because the
	// detached command's runtime dwarfs it.
	sshDialDuration metric.Float64Histogram
	// sshDials counts dial outcomes; repeated "exhausted" means the fan-out is
	// wider than the Agent's tunnel cap. sshCancellationCleanups mirrors the
	// ssh module's cleanup metric.
	sshDials                metric.Int64Counter
	sshCancellationCleanups metric.Int64Counter
}

// activities holds the configured per-data-hall connections.
type activities struct {
	halls                 []dataHallEntry
	waitForVPCPeeringPoll func(context.Context) error
	screeningImage        ScreeningImageConfig
	// manifestClient fetches the screening image manifest from the image
	// store, which is not NICo and takes no NICo credential.
	manifestClient        *http.Client
	dpuRemediationEnabled bool
	metrics               nicoActivityMetrics
	// sshSigner reads Vault SSH certificate-authority material and signs
	// per-connection certificates; nil when [modules.nico.ssh] is not
	// configured, as is sshConfig. sshUserCAMount names the mount holding the
	// user CA — user and host CAs will live on separate mounts.
	sshSigner      sshCertAuthoritySource
	sshUserCAMount string
	sshConfig      *SSHConfig
	// callHomeDispatcher opens tunnels for SSH; the per-hall clients hold their own
	// reference for REST and gRPC relay. Nil in direct-only deployments.
	callHomeDispatcher CallHomeDispatcher
}

func newActivities(cfg *ModuleConfig, dispatchers ...CallHomeDispatcher) (*activities, error) {
	var callHomeDispatcher CallHomeDispatcher
	if len(dispatchers) > 0 {
		callHomeDispatcher = dispatchers[0]
	}
	// Direct data halls use the same SSA client, scope and token endpoint, so
	// they share one token source rather than each minting its own. Agent-only
	// configurations must not require CSC-side SSA credentials.
	var tokens *ssaauth.TokenSource

	if cfg.usesDirectREST() {
		ssaTokens, err := ssaauth.NewTokenSource(ssaauth.Config{
			TokenURL:         cfg.SSATokenURL,
			ClientID:         cfg.ClientID,
			ClientSecret:     cfg.ClientSecret,
			ClientSecretPath: cfg.ClientSecretPath,
			Scope:            cfg.scope(),
			RequestTimeout:   cfg.requestTimeout(),
		})
		if err != nil {
			return nil, err
		}
		tokens = ssaTokens
	}

	dpuPowerRequests, err := otel.GetMeterProvider().Meter("maestro-nico").Int64Counter(
		"maestro_nico_dpu_power_requests_total", metric.WithDescription("Guarded NICo DPU power requests by outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("create DPU power request counter: %w", err)
	}
	dpuReprovisionRequests, err := otel.GetMeterProvider().Meter("maestro-nico").Int64Counter(
		"maestro_nico_dpu_reprovision_requests_total", metric.WithDescription("Guarded host-scoped DPU reprovision attempts by mode and outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("create DPU reprovision request counter: %w", err)
	}
	sshDialDuration, err := otel.GetMeterProvider().Meter("maestro-nico").Float64Histogram(
		"maestro_nico_ssh_dial_duration_seconds",
		metric.WithDescription("Time to open the Agent tunnel and complete the SSH handshake, by outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(sshexec.NetworkLatencyBucketBoundaries...),
	)
	if err != nil {
		return nil, fmt.Errorf("create SSH dial duration histogram: %w", err)
	}
	sshDials, err := otel.GetMeterProvider().Meter("maestro-nico").Int64Counter(
		"maestro_nico_ssh_dials_total", metric.WithDescription("SSH dials through the Agent tunnel by outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("create SSH dial counter: %w", err)
	}
	sshCancellationCleanups, err := otel.GetMeterProvider().Meter("maestro-nico").Int64Counter(
		"maestro_nico_ssh_cancellation_cleanups_total", metric.WithDescription("SSH cancellation cleanups by outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("create SSH cancellation cleanup counter: %w", err)
	}
	a := &activities{
		waitForVPCPeeringPoll: waitForVPCPeeringPoll,
		screeningImage:        cfg.ScreeningImage,
		manifestClient:        newScreeningManifestClient(),
		dpuRemediationEnabled: cfg.EnableDPURemediation,
		metrics: nicoActivityMetrics{
			dpuPowerRequests:        dpuPowerRequests,
			dpuReprovisionRequests:  dpuReprovisionRequests,
			sshDialDuration:         sshDialDuration,
			sshDials:                sshDials,
			sshCancellationCleanups: sshCancellationCleanups,
		},
		callHomeDispatcher: callHomeDispatcher,
	}
	for _, dh := range cfg.DataHalls {
		// create the NICo REST client if requested
		var restClient *client
		if !cfg.DisableNICoREST {
			if dh.AgentCallHome {
				restClient = newClient(cfg.resolve(dh), tokens)
				restClient.callHome = &callHomeRESTClient{
					dispatcher:     callHomeDispatcher,
					siteID:         dh.SiteID,
					requestTimeout: cfg.requestTimeout(),
				}
			} else {
				restClient = newClient(cfg.resolve(dh), tokens)
			}
		}

		var admin *adminClient
		if dh.AgentCallHome {
			admin = newCallHomeAdminClient(callHomeDispatcher, dh.SiteID)
		} else {
			admin = newAdminClient(cfg.resolveAdmin(dh))
		}

		a.halls = append(a.halls, dataHallEntry{
			cluster:       dh.Cluster,
			siteID:        dh.SiteID,
			maestroVPCID:  dh.MaestroVPCID,
			client:        restClient,
			admin:         admin,
			agentCallHome: dh.AgentCallHome,
		})
	}

	// Built at module load so a bad Vault config fails at boot, not on the
	// first activity.
	if cfg.SSH != nil {
		vaultCfg := cfg.SSH.vaultConfig()
		signer, err := vaultssh.NewSignerSource(vaultCfg)
		if err != nil {
			return nil, fmt.Errorf("build ssh signer source: %w", err)
		}
		a.sshSigner = signer
		a.sshUserCAMount = vaultCfg.Mount
		a.sshConfig = cfg.SSH
	}
	return a, nil
}

func (a *activities) findEntry(dataHall string) (*dataHallEntry, error) {
	for i := range a.halls {
		if a.halls[i].cluster == dataHall {
			return &a.halls[i], nil
		}
	}
	return nil, &notFoundError{msg: fmt.Sprintf("unknown data hall %q (configured: %s)", dataHall, a.hallNames())}
}

// dataHallParamDoc is the shared Starlark documentation for the routing
// parameter every NICo-backed binding takes first.
const dataHallParamDoc = "Configured data hall (connection) name. Every call touches exactly this connection."

// routeEntry selects a configured connection. An empty name selects the sole
// configured data hall; with multiple halls, callers must choose explicitly.
// An unknown name is refused before any I/O.
func (a *activities) routeEntry(dataHall string) (*dataHallEntry, error) {
	if dataHall == "" {
		if len(a.halls) == 1 {
			return &a.halls[0], nil
		}
		return nil, routeError("data_hall is required; configured: " + a.hallNames())
	}
	entry, err := a.findEntry(dataHall)
	if err != nil {
		return nil, routeError(err.Error())
	}
	return entry, nil
}

// hasGRPCClient hides nico.grpc in REST-only deployments while still exposing
// it for the gRPC-capable halls in a mixed deployment.
func (a *activities) hasGRPCClient() bool {
	for _, hall := range a.halls {
		if hall.admin != nil {
			return true
		}
	}
	return false
}

// resolveGRPCClient rejects a configured REST-only hall instead of silently
// sending its request through a different hall's gRPC connection.
func (a *activities) resolveGRPCClient(dataHall string) (nicogrpc.RPCClient, error) {
	entry, err := a.routeEntry(dataHall)
	if err != nil {
		return nil, err
	}
	if entry.admin == nil {
		return nil, routeError(fmt.Sprintf("nico gRPC client not configured for data hall %q", entry.cluster))
	}
	return entry.admin, nil
}

// resolveRESTClient selects the REST connection without changing native site scope.
func (a *activities) resolveRESTClient(dataHall string) (nicorest.RESTClient, error) {
	entry, err := a.routeEntry(dataHall)
	if err != nil {
		return nil, err
	}
	return entry.Client()
}

// routeMachine routes exactly like routeEntry and then reads the machine from
// that one connection.
func (a *activities) routeMachine(ctx context.Context, dataHall, machineID string) (*dataHallEntry, *Machine, error) {
	entry, err := a.routeEntry(dataHall)
	if err != nil {
		return nil, nil, err
	}
	client, err := entry.Client()
	if err != nil {
		return nil, nil, err
	}
	machine, err := client.GetMachine(ctx, machineID)
	return entry, machine, err
}

// routeError carries no cause on purpose: an unknown data hall must not read
// as a missing resource to callers that treat a NICo 404 as a soft outcome.
func routeError(msg string) error {
	return temporal.NewNonRetryableApplicationError(msg, nicoAPIErrorType, nil)
}

type dataHallDecision struct {
	Cluster string
	Error   string
}

// routeDataHall records the chosen connection or rejection so a replay never
// consults changed module configuration. Activities still require a currently
// configured connection when they execute; the marker does not retain one.
func (m *Module) routeDataHall(ctx workflow.Context, dataHall string) (string, error) {
	var decision dataHallDecision
	err := workflow.SideEffect(ctx, func(workflow.Context) interface{} {
		entry, err := m.activities.routeEntry(dataHall)
		if err != nil {
			return dataHallDecision{Error: err.Error()}
		}
		return dataHallDecision{Cluster: entry.cluster}
	}).Get(&decision)
	if err != nil {
		return "", fmt.Errorf("decode data hall route: %w", err)
	}
	if decision.Error != "" {
		return "", routeError(decision.Error)
	}
	return decision.Cluster, nil
}

func (a *activities) hallNames() string {
	return strings.Join(a.dataHallNames(), ", ")
}

func (a *activities) dataHallNames() []string {
	names := make([]string, len(a.halls))
	for i, h := range a.halls {
		names[i] = h.cluster
	}
	return names
}

// nonRetryableIfForbidden marks a 403 as non-retryable (no permission) but leaves a 401 retryable (transient token refresh).
func nonRetryableIfForbidden(err error) error {
	if err == nil {
		return nil
	}
	if errors.As(err, new(*forbiddenError)) {
		return temporal.NewNonRetryableApplicationError(err.Error(), "nico_rest_forbidden", err)
	}
	return err
}

// ListMachinesActivity lists the machines of exactly one named data hall and
// stamps each with that label.
func (a *activities) ListMachinesActivity(ctx context.Context, args ListMachinesArgs) (*ListMachinesResult, error) {
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	return a.listFromEntry(ctx, entry, args.SiteID)
}

func (a *activities) listFromEntry(ctx context.Context, entry *dataHallEntry, siteID string) (*ListMachinesResult, error) {
	log := activity.GetLogger(ctx)
	client, err := entry.Client()
	if err != nil {
		return nil, err
	}
	machines, err := client.ListMachines(ctx, siteID)
	if err != nil {
		log.Info("nico.list_machines: error", "cluster", entry.cluster, "error", err.Error())
		return &ListMachinesResult{
			Success: false,
			Error:   err.Error(),
			Cluster: entry.cluster,
		}, err
	}
	for _, m := range machines {
		m.DataHall = entry.cluster
	}
	log.Info("nico.list_machines: ok", "cluster", entry.cluster, "count", len(machines))
	return &ListMachinesResult{
		Success:  true,
		Cluster:  entry.cluster,
		Machines: machines,
		Count:    len(machines),
	}, nil
}

func (a *activities) GetMachineActivity(ctx context.Context, args GetMachineArgs) (*GetMachineResult, error) {
	log := activity.GetLogger(ctx)
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	client, err := entry.Client()
	if err != nil {
		return nil, err
	}
	machine, err := client.GetMachine(ctx, args.MachineID)
	if err != nil {
		log.Info("nico.get_machine: error", "cluster", entry.cluster, "machine_id", args.MachineID, "error", err.Error())
		return &GetMachineResult{
			Success: false,
			Error:   err.Error(),
			Cluster: entry.cluster,
		}, err
	}
	machine.DataHall = entry.cluster
	log.Info("nico.get_machine: ok", "cluster", entry.cluster, "machine_id", args.MachineID)
	return &GetMachineResult{
		Success: true,
		Cluster: entry.cluster,
		Machine: machine,
	}, nil
}

// PowerActivity sends a Redfish power action via the NICo REST surface
// (PATCH nico/machine/{id}/power) using the SSA bearer-token client, avoiding
// the admin gRPC mTLS/CA trust path used by AdminPowerActivity.
func (a *activities) PowerActivity(ctx context.Context, args AdminPowerArgs) (*AdminPowerResult, error) {
	log := activity.GetLogger(ctx)
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	client, err := entry.Client()
	if err != nil {
		return nil, err
	}
	if err := client.MachinePowerControl(ctx, args.MachineID, args.Action, args.AcknowledgeAttachedInstance); err != nil {
		log.Info("nico.power: error", "cluster", entry.cluster, "machine_id", args.MachineID, "action", args.Action, "acknowledge_attached_instance", args.AcknowledgeAttachedInstance, "error", err.Error())
		return &AdminPowerResult{
			Success:   false,
			Error:     err.Error(),
			Cluster:   entry.cluster,
			MachineID: args.MachineID,
			Action:    args.Action,
		}, nonRetryableIfForbidden(err)
	}
	log.Info("nico.power: ok", "cluster", entry.cluster, "machine_id", args.MachineID, "action", args.Action, "acknowledge_attached_instance", args.AcknowledgeAttachedInstance)
	return &AdminPowerResult{
		Success:   true,
		Cluster:   entry.cluster,
		MachineID: args.MachineID,
		Action:    args.Action,
	}, nil
}

// HealthOverrideAddRESTActivity inserts a health report override via the NICo
// REST surface (PUT nico/machine/{id}/health-report) using the SSA bearer-token
// client, avoiding the admin gRPC mTLS/CA trust path.
func (a *activities) HealthOverrideAddRESTActivity(ctx context.Context, args HealthOverrideAddArgs) (*HealthOverrideAddResult, error) {
	log := activity.GetLogger(ctx)
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	client, err := entry.Client()
	if err != nil {
		return nil, err
	}
	request, err := buildHealthOverrideREST(args.Template)
	if err != nil {
		return &HealthOverrideAddResult{
			Success:   false,
			Error:     err.Error(),
			Cluster:   entry.cluster,
			MachineID: args.MachineID,
			Template:  args.Template,
		}, temporal.NewNonRetryableApplicationError(err.Error(), "invalid_input", err)
	}
	if err := client.HealthReportOverrideAdd(ctx, args.MachineID, request); err != nil {
		log.Info("nico.health_override_add_rest: error", "cluster", entry.cluster, "machine_id", args.MachineID, "template", args.Template, "error", err.Error())
		return &HealthOverrideAddResult{
			Success:   false,
			Error:     err.Error(),
			Cluster:   entry.cluster,
			MachineID: args.MachineID,
			Template:  args.Template,
		}, nonRetryableIfForbidden(err)
	}
	log.Info("nico.health_override_add_rest: ok", "cluster", entry.cluster, "machine_id", args.MachineID, "template", args.Template)
	return &HealthOverrideAddResult{
		Success:   true,
		Cluster:   entry.cluster,
		MachineID: args.MachineID,
		Template:  args.Template,
	}, nil
}

// HealthOverrideRemoveRESTActivity removes a health report override via the NICo
// REST surface (DELETE nico/machine/{id}/health-report/{source}) using the SSA
// bearer-token client, avoiding the admin gRPC mTLS/CA trust path.
func (a *activities) HealthOverrideRemoveRESTActivity(ctx context.Context, args HealthOverrideRemoveArgs) (*HealthOverrideRemoveResult, error) {
	log := activity.GetLogger(ctx)
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	client, err := entry.Client()
	if err != nil {
		return nil, err
	}
	source, err := templateToSource(args.Template)
	if err != nil {
		return &HealthOverrideRemoveResult{
			Success:   false,
			Error:     err.Error(),
			Cluster:   entry.cluster,
			MachineID: args.MachineID,
			Template:  args.Template,
		}, temporal.NewNonRetryableApplicationError(err.Error(), "invalid_input", err)
	}
	if err := client.HealthReportOverrideRemove(ctx, args.MachineID, source); err != nil {
		log.Info("nico.health_override_remove_rest: error", "cluster", entry.cluster, "machine_id", args.MachineID, "template", args.Template, "error", err.Error())
		return &HealthOverrideRemoveResult{
			Success:   false,
			Error:     err.Error(),
			Cluster:   entry.cluster,
			MachineID: args.MachineID,
			Template:  args.Template,
		}, nonRetryableIfForbidden(err)
	}
	log.Info("nico.health_override_remove_rest: ok", "cluster", entry.cluster, "machine_id", args.MachineID, "template", args.Template)
	return &HealthOverrideRemoveResult{
		Success:   true,
		Cluster:   entry.cluster,
		MachineID: args.MachineID,
		Template:  args.Template,
	}, nil
}

// BmcResetRESTActivity resets a machine's BMC via the NICo REST surface
// (PATCH nico/machine/{id}/bmc/reset) using the SSA bearer-token client,
// avoiding the admin gRPC mTLS/CA trust path.
func (a *activities) BmcResetRESTActivity(ctx context.Context, args BmcResetArgs) (*BmcResetResult, error) {
	log := activity.GetLogger(ctx)
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	client, err := entry.Client()
	if err != nil {
		return nil, err
	}
	// acknowledgeAttachedInstance=true so BMC reset works on InUse machines
	// during breakfix.
	if err := client.BmcReset(ctx, args.MachineID, true); err != nil {
		log.Info("nico.bmc_reset_rest: error", "cluster", entry.cluster, "machine_id", args.MachineID, "error", err.Error())
		return &BmcResetResult{
			Success:   false,
			Error:     err.Error(),
			Cluster:   entry.cluster,
			MachineID: args.MachineID,
		}, classifySubmissionError(err)
	}
	log.Info("nico.bmc_reset_rest: ok", "cluster", entry.cluster, "machine_id", args.MachineID)
	return &BmcResetResult{
		Success:   true,
		Cluster:   entry.cluster,
		MachineID: args.MachineID,
	}, nil
}

// DpuReprovisionRestartRESTActivity triggers a DPU reprovisioning restart via
// the NICo REST surface (PATCH nico/machine/{id}/dpu/reprovision, mode=Restart)
// using the SSA bearer-token client, avoiding the admin gRPC mTLS/CA trust path.
func (a *activities) DpuReprovisionRestartRESTActivity(ctx context.Context, args DpuReprovisionRestartArgs) (*DpuReprovisionRestartResult, error) {
	log := activity.GetLogger(ctx)
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	client, err := entry.Client()
	if err != nil {
		return nil, err
	}
	target, err := a.validateDpuTarget(ctx, client, args.dpuTargetRequest())
	if err != nil {
		return nil, err
	}
	// The REST endpoint only accepts a generic acknowledgement, so it cannot
	// atomically prove that the attached instance is still the one validated
	// above. Keep attached hosts out of this path; if an unassigned host is
	// allocated after validation, acknowledgeAttachedInstance=false makes NICo
	// reject the action at dispatch.
	if target.InstanceID != "" || target.TenantID != "" {
		return nil, dpuSafetyError("DPU reprovision restart does not support attached hosts without atomic instance identity enforcement")
	}
	if err := client.DpuReprovisionRestart(ctx, args.MachineID, args.AcknowledgeAttachedInstance); err != nil {
		log.Info("nico.dpu_reprovision_restart_rest: error", "cluster", entry.cluster, "machine_id", args.MachineID, "error", err.Error())
		return &DpuReprovisionRestartResult{
			Success:   false,
			Error:     err.Error(),
			Cluster:   entry.cluster,
			MachineID: args.MachineID,
		}, nonRetryableIfForbidden(err)
	}
	log.Info("nico.dpu_reprovision_restart_rest: ok", "cluster", entry.cluster, "machine_id", args.MachineID)
	return &DpuReprovisionRestartResult{
		Success:   true,
		Cluster:   entry.cluster,
		MachineID: args.MachineID,
	}, nil
}

// SetMaintenanceRESTActivity enables or disables maintenance mode on a machine via the NICo REST surface (PATCH nico/machine/{id} with setMaintenanceMode).
func (a *activities) SetMaintenanceRESTActivity(ctx context.Context, args SetMaintenanceArgs) (*SetMaintenanceResult, error) {
	log := activity.GetLogger(ctx)
	if args.Enable {
		msg := strings.TrimSpace(args.Message)
		if len(msg) < 5 || len(msg) > 256 {
			err := fmt.Errorf("maintenance message must be 5-256 characters when enabling maintenance (got %d)", len(msg))
			return &SetMaintenanceResult{
				Success:   false,
				Error:     err.Error(),
				MachineID: args.MachineID,
				Enabled:   args.Enable,
			}, temporal.NewNonRetryableApplicationError(err.Error(), "invalid_input", err)
		}
		args.Message = msg
	}
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	client, err := entry.Client()
	if err != nil {
		return nil, err
	}
	if _, err := client.SetMaintenance(ctx, args.MachineID, args.Enable, args.Message); err != nil {
		log.Info("nico.set_maintenance_rest: error", "cluster", entry.cluster, "machine_id", args.MachineID, "enable", args.Enable, "error", err.Error())
		return &SetMaintenanceResult{
			Success:   false,
			Error:     err.Error(),
			Cluster:   entry.cluster,
			MachineID: args.MachineID,
			Enabled:   args.Enable,
		}, nonRetryableIfForbidden(err)
	}
	log.Info("nico.set_maintenance_rest: ok", "cluster", entry.cluster, "machine_id", args.MachineID, "enable", args.Enable)
	return &SetMaintenanceResult{
		Success:   true,
		Cluster:   entry.cluster,
		MachineID: args.MachineID,
		Enabled:   args.Enable,
		Message:   args.Message,
	}, nil
}

func (a *activities) StatusHistoryActivity(ctx context.Context, args StatusHistoryArgs) (*StatusHistoryResult, error) {
	log := activity.GetLogger(ctx)
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	client, err := entry.Client()
	if err != nil {
		return nil, err
	}
	entries, err := client.StatusHistory(ctx, args.MachineID, args.Limit)
	if err != nil {
		log.Info("nico.status_history: error", "cluster", entry.cluster, "machine_id", args.MachineID, "error", err.Error())
		return &StatusHistoryResult{
			Success:   false,
			Error:     err.Error(),
			Cluster:   entry.cluster,
			MachineID: args.MachineID,
		}, err
	}
	log.Info("nico.status_history: ok", "cluster", entry.cluster, "machine_id", args.MachineID, "count", len(entries))
	return &StatusHistoryResult{
		Success:   true,
		Cluster:   entry.cluster,
		MachineID: args.MachineID,
		Entries:   entries,
		Count:     len(entries),
	}, nil
}
