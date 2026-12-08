// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package launchlayer

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/ssaauth"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// ModuleName is the configuration and activity namespace.
const ModuleName = "launchlayer"

const (
	vpcReadyPollInterval      = 30 * time.Second
	vpcReadyInactivityTimeout = 30 * time.Minute
)

func init() {
	modules.RegisterConstruct(ModuleName, func(cfg *ModuleConfig, _ *modules.Loader, _ modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		return NewModule(cfg, w)
	})
}

// Module schedules resource operations as activities so tokens never enter workflow history.
type Module struct {
	execute temporalutil.ExecuteActivityFunc[operationArgs, Response]
	submit  temporalutil.ExecuteActivityFunc[operationArgs, Response]
}

// NewModule configures a tenant-scoped client without fetching credentials or tokens.
func NewModule(cfg *ModuleConfig, w worker.Worker) (*Module, error) {
	if cfg == nil {
		return nil, errors.New("LaunchLayer configuration is required")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	timeout, err := cfg.timeout()
	if err != nil {
		return nil, err
	}
	ssaConfig := cfg.ssaConfig()
	ssaConfig.RequestTimeout = timeout
	tokens, err := ssaauth.NewTokenSource(ssaConfig)
	if err != nil {
		return nil, err
	}
	client := newAPIClient(*cfg, tokens, timeout)
	limits := activityTimeouts(timeout)
	return &Module{
		execute: temporalutil.RegisterActivity(w, ModuleName, "resource", client.execute, limits),
		// Compute currently assigns request IDs server-side and cannot deduplicate retries.
		submit: temporalutil.RegisterActivity(w, ModuleName, "submit_instance", client.execute, limits,
			func(options *workflow.ActivityOptions) {
				options.RetryPolicy = &temporal.RetryPolicy{MaximumAttempts: 1}
			}),
	}, nil
}

func activityTimeouts(requestTimeout time.Duration) temporalutil.Timeout {
	const (
		maxRequestsPerActivity  = 8
		activityTimeoutOverhead = 5 * time.Second
		minimumScheduleToClose  = 5 * time.Minute
	)
	// Peering creation makes four API calls when a conflict requires readback.
	// Each call can require a fresh token, so cached credentials cannot reduce the budget.
	attempt := maxRequestsPerActivity*requestTimeout + activityTimeoutOverhead
	return temporalutil.Timeout{
		StartToClose: attempt,
		// Leave room for queueing and retries even at the maximum request timeout.
		ScheduleToClose: max(minimumScheduleToClose, 3*attempt),
	}
}

// Doc describes the supported API boundary rather than promising unsupported reassignment.
func (*Module) Doc() string {
	return "Manage tenant VPCs, same-tenant VPC peerings, and asynchronous compute requests through LaunchLayer using SSA. create_instance returns a request ID, not an instance ID. Instance takeover/reassignment is unavailable in the current API."
}

// StarTypes registers activity results for durable workflow serialization.
func (*Module) StarTypes() []scriptrt.StarType {
	return []scriptrt.StarType{scriptrt.MakeStarType("LaunchLayer resource identity, status, and JSON response.", &Response{})}
}

// Attrs exposes the response document without credentials or client configuration.
func (r *Response) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":         scriptrt.MakeStarValue("Resource ID; create_instance returns the compute request ID.", r.ID),
		"status":     scriptrt.MakeStarValue("Server lifecycle state; acceptance does not imply readiness.", r.Status),
		"body_json":  scriptrt.MakeStarValue("JSON response document; decode with json.decode().", r.BodyJSON),
		"updated_at": scriptrt.MakeStarValue("Last resource update reported by LaunchLayer, when available.", r.UpdatedAt),
	}
}

// ToStarDict exposes named operations; callers cannot supply arbitrary URLs or tenant IDs.
func (m *Module) ToStarDict(_ *scriptrt.Session, _ *slog.Logger) scriptrt.StarDict {
	result := scriptrt.StarDict{}
	for _, binding := range []struct {
		name, param, doc string
		optional         bool
	}{
		{"ensure_vpc", "name", "Create or reuse a named BARE_METAL VPC in the configured organization. Safe to retry. Example: launchlayer.ensure_vpc(name=\"repair-network\").", false},
		{"ensure_tenant_operations_vpc", "site_id", "Create or reuse a BARE_METAL VPC using a stable organization/site name. This logical site key does not validate physical shard readiness. Example: launchlayer.ensure_tenant_operations_vpc(site_id=\"site-1\").", false},
		{"get_vpc", "vpc_id", "Get a VPC and check its organization. Example: launchlayer.get_vpc(vpc_id=\"vpc-1\").", false},
		{"get_instance", "instance_id", "Get an instance and check its organization. Example: launchlayer.get_instance(instance_id=\"instance-1\").", false},
		{"get_request", "request_id", "Observe an asynchronous compute request. Example: launchlayer.get_request(request_id=\"request-1\").", false},
		{"list_instances", "vpc_id", "List tenant instances, optionally filtered by VPC. Example: launchlayer.list_instances(vpc_id=\"vpc-1\").", true},
		{"list_requests", "vpc_id", "List tenant compute requests for reconciliation. Example: launchlayer.list_requests(vpc_id=\"vpc-1\").", true},
	} {
		result[binding.name] = scriptrt.MakeStarFn(binding.doc,
			[]scriptrt.Param{{Name: binding.param, Doc: "Resource selector.", Optional: binding.optional, Default: ""}},
			[]scriptrt.Return{{Name: "result", Doc: "LaunchLayer response."}},
			func(ctx workflow.Context, id string) (*Response, error) {
				return m.execute(ctx, operationArgs{Operation: binding.name, ID: id}).Get(ctx)
			},
		)
	}
	for _, name := range []string{"ensure_vpc_peering", "get_vpc_peering"} {
		result[name] = scriptrt.MakeStarFn("Create or observe a symmetric peering between VPCs in the configured tenant. Example: launchlayer."+name+"(vpc1_id=\"vpc-a\", vpc2_id=\"vpc-b\").",
			[]scriptrt.Param{{Name: "vpc1_id", Doc: "First VPC."}, {Name: "vpc2_id", Doc: "Second VPC."}},
			[]scriptrt.Return{{Name: "result", Doc: "Peering identity and state."}},
			func(ctx workflow.Context, first, second string) (*Response, error) {
				return m.execute(ctx, operationArgs{Operation: name, ID: first, PeerVPCID: second}).Get(ctx)
			},
		)
	}
	result["create_instance"] = scriptrt.MakeStarFn(
		"Submit a compute request for exactly one instance. payload_json accepts instance_type, vpc_id, fulfillment_strategy, security_groups, optional SSH keys, block_device_mapping, and provisioning. Owner comes from module configuration. Returns a request ID. No automatic retries: after an unknown outcome reconcile list_requests before submitting again. Example: launchlayer.create_instance(payload_json=json.encode(spec)).",
		[]scriptrt.Param{{Name: "payload_json", Doc: "Compute request fields without owner or num_instances."}},
		[]scriptrt.Return{{Name: "result", Doc: "Accepted request ID and status."}},
		func(ctx workflow.Context, payload string) (*Response, error) {
			return m.submit(ctx, operationArgs{Operation: "create_instance", PayloadJSON: payload}).Get(ctx)
		},
	)
	result["wait_for_vpc"] = scriptrt.MakeStarFn("Wait for aggregate VPC readiness, polling every 30 seconds and failing after 30 minutes without status or updated_at progress. Example: launchlayer.wait_for_vpc(id=\"vpc-1\").",
		[]scriptrt.Param{{Name: "id", Doc: "VPC ID returned by ensure or get."}},
		[]scriptrt.Return{{Name: "result", Doc: "Ready VPC, or an error on failure, cancellation, or inactivity."}},
		func(ctx workflow.Context, id string) (*Response, error) {
			return m.waitForVPC(ctx, id)
		},
	)
	for _, binding := range []struct{ name, operation, desired string }{
		{"wait_for_instance", "get_instance", "RUNNING"},
		{"wait_for_request", "get_request", "COMPLETED"},
	} {
		result[binding.name] = scriptrt.MakeStarFn("Poll resource readiness using durable workflow timers. Example: launchlayer."+binding.name+"(id=\"resource-1\", max_attempts=60).",
			[]scriptrt.Param{{Name: "id", Doc: "Resource ID."}, {Name: "max_attempts", Doc: "Maximum observations, 1 to 720.", Optional: true, Default: 60}},
			[]scriptrt.Return{{Name: "result", Doc: "Ready resource, or an error on terminal failure/timeout."}},
			func(ctx workflow.Context, id string, attempts int) (*Response, error) {
				return m.wait(ctx, binding.operation, id, "", binding.desired, attempts)
			},
		)
	}
	result["wait_for_vpc_peering"] = scriptrt.MakeStarFn("Wait for the pair to become READY. Example: launchlayer.wait_for_vpc_peering(vpc1_id=\"vpc-a\", vpc2_id=\"vpc-b\").",
		[]scriptrt.Param{{Name: "vpc1_id", Doc: "First VPC."}, {Name: "vpc2_id", Doc: "Second VPC."}, {Name: "max_attempts", Doc: "Maximum observations, 1 to 720.", Optional: true, Default: 60}},
		[]scriptrt.Return{{Name: "result", Doc: "Ready peering."}},
		func(ctx workflow.Context, first, second string, attempts int) (*Response, error) {
			return m.wait(ctx, "get_vpc_peering", first, second, "READY", attempts)
		},
	)
	return result
}

func (m *Module) waitForVPC(ctx workflow.Context, id string) (*Response, error) {
	lastProgressAt := workflow.Now(ctx)
	var previous *Response
	for {
		remaining := vpcReadyInactivityTimeout - workflow.Now(ctx).Sub(lastProgressAt)
		if remaining <= 0 {
			return nil, fmt.Errorf("VPC %q made no observable progress for %s", id, vpcReadyInactivityTimeout)
		}
		// Queueing and retries must not outlive the inactivity deadline.
		value, err := m.execute(ctx, operationArgs{Operation: "get_vpc", ID: id}, func(options *workflow.ActivityOptions) {
			options.ScheduleToCloseTimeout = min(options.ScheduleToCloseTimeout, remaining)
			options.StartToCloseTimeout = min(options.StartToCloseTimeout, options.ScheduleToCloseTimeout)
		}).Get(ctx)
		if err != nil {
			if workflow.Now(ctx).Sub(lastProgressAt) >= vpcReadyInactivityTimeout && !temporal.IsCanceledError(err) {
				return nil, fmt.Errorf("VPC %q made no observable progress for %s: %w", id, vpcReadyInactivityTimeout, err)
			}
			return nil, err
		}
		if value == nil || value.ID != id {
			return nil, errors.New("VPC readiness response does not match requested identity")
		}
		if value.Status == "READY" {
			return value, nil
		}
		switch value.Status {
		case "ERROR", "FAILED", "DELETED", "DELETING", "TERMINATING", "TERMINATED":
			return nil, fmt.Errorf("LaunchLayer VPC reached terminal state %s", value.Status)
		}
		if previous == nil || value.Status != previous.Status || value.UpdatedAt != "" && value.UpdatedAt != previous.UpdatedAt {
			lastProgressAt = workflow.Now(ctx)
		}
		if workflow.Now(ctx).Sub(lastProgressAt) >= vpcReadyInactivityTimeout {
			return nil, fmt.Errorf("VPC %q made no observable progress for %s (last status %q)", id, vpcReadyInactivityTimeout, value.Status)
		}
		previous = value
		remaining = vpcReadyInactivityTimeout - workflow.Now(ctx).Sub(lastProgressAt)
		if err := workflow.Sleep(ctx, min(vpcReadyPollInterval, remaining)); err != nil {
			return nil, err
		}
	}
}

func (m *Module) wait(ctx workflow.Context, operation, id, peer, desired string, attempts int) (*Response, error) {
	if attempts < 1 || attempts > 720 {
		return nil, errors.New("max_attempts must be between 1 and 720")
	}
	for i := 0; i < attempts; i++ {
		value, err := m.execute(ctx, operationArgs{Operation: operation, ID: id, PeerVPCID: peer}).Get(ctx)
		if err != nil {
			return nil, err
		}
		if value.Status == desired {
			return value, nil
		}
		switch value.Status {
		case "ERROR", "FAILED", "DELETED", "DELETING", "TERMINATING", "TERMINATED":
			return nil, fmt.Errorf("LaunchLayer resource reached terminal state %s", value.Status)
		}
		if i+1 < attempts {
			if err := workflow.Sleep(ctx, 5*time.Second); err != nil {
				return nil, err
			}
		}
	}
	return nil, errors.New("LaunchLayer readiness observation limit reached")
}
