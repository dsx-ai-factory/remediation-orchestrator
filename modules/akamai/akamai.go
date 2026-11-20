// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package akamai

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// ModuleName is the Starlark namespace and activity prefix.
const (
	ModuleName             = "akamai"
	defaultBaseURL         = "https://api.linode.com/v4"
	defaultCapacityBaseURL = "https://extapi.linode.com"
	maxJSONBytes           = 8 << 20
	maxResultBytes         = 1 << 20
)

// ModuleConfig configures authentication and local request limits.
type ModuleConfig struct {
	CapacityBaseURL string `json:"capacity_base_url,omitempty" toml:"capacity_base_url"`
	CapacityToken   string `json:"capacity_token,omitempty" toml:"capacity_token"`
	BaseURL         string `json:"base_url,omitempty" toml:"base_url"`
	Token           string `json:"token,omitempty" toml:"token"`
	RequestTimeout  string `json:"request_timeout,omitempty" toml:"request_timeout"`
}

// Dependencies reports that no other module is required.
func (ModuleConfig) Dependencies() []string { return nil }

// WithDefaults fills optional settings without modifying the caller's config.
func (c ModuleConfig) WithDefaults() ModuleConfig {
	if c.BaseURL == "" {
		c.BaseURL = defaultBaseURL
	}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	if c.CapacityBaseURL == "" {
		c.CapacityBaseURL = defaultCapacityBaseURL
	}
	c.CapacityBaseURL = strings.TrimRight(c.CapacityBaseURL, "/")
	if c.RequestTimeout == "" {
		c.RequestTimeout = "30s"
	}
	return c
}

// Validate checks local limits without requiring write access to the provider.
func (c ModuleConfig) Validate() error {
	c = c.WithDefaults()
	if err := validateAPIBaseURL("base_url", c.BaseURL); err != nil {
		return err
	}
	if err := validateAPIBaseURL("capacity_base_url", c.CapacityBaseURL); err != nil {
		return err
	}
	if c.CapacityToken != "" && (strings.TrimSpace(c.CapacityToken) == "" || strings.ContainsAny(c.CapacityToken, "\r\n")) {
		return errors.New("capacity_token must not be blank or contain line breaks")
	}
	if strings.TrimSpace(c.Token) == "" || strings.ContainsAny(c.Token, "\r\n") {
		return errors.New("token is required and must not contain line breaks")
	}
	timeout, err := time.ParseDuration(c.RequestTimeout)
	if err != nil || timeout <= 0 || timeout >= time.Minute {
		return errors.New("request_timeout must be positive and less than 1m")
	}
	return nil
}

func validateAPIBaseURL(field, value string) error {
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return fmt.Errorf("%s must be an absolute API URL without credentials, query or fragment", field)
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	localHTTP := u.Scheme == "http" && (u.Hostname() == "localhost" || ip.IsLoopback())
	if u.Scheme != "https" && !localHTTP {
		return fmt.Errorf("%s must use HTTPS; HTTP is allowed only for loopback test servers", field)
	}
	return nil
}

func init() {
	modules.RegisterConstruct(ModuleName, func(cfg *ModuleConfig, _ *modules.Loader, _ modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		return NewModule(cfg, w)
	})
	modules.RegisterModuleDescriptor(ModuleName, modules.ModuleRegistration{
		ParseConfig: func(raw json.RawMessage) (modules.ModuleConfig, error) {
			var c ModuleConfig
			if e := json.Unmarshal(raw, &c); e != nil {
				return nil, e
			}
			c = c.WithDefaults()
			return &c, nil
		},
		ConfigDescriptor: &modules.ModuleConfigDescriptor{DisplayName: "Akamai", Description: "Linode breakfix operations and optional host-capacity reads", FieldGroups: []modules.FormFieldGroup{{Rows: []modules.FormRow{
			{Fields: []modules.FormField{{ID: "akamai-base-url", JSONPath: "base_url", Label: "API Base URL", Type: "text", Placeholder: defaultBaseURL, HelpText: "Include the API version path. HTTPS required except loopback test servers; credentials are sent to this endpoint."}}},
			{Fields: []modules.FormField{{ID: "akamai-token", JSONPath: "token", Label: "API Token", Type: "text", Required: true, Placeholder: "{env:AKAMAI_API_TOKEN}", HelpText: "Bearer token; provider IAM controls accessible resources and actions."}}},
			{Fields: []modules.FormField{{ID: "akamai-capacity-base-url", JSONPath: "capacity_base_url", Label: "Capacity API Base URL", Type: "text", Placeholder: defaultCapacityBaseURL, HelpText: "Separate capacity endpoint, without /capacity. HTTPS required except loopback test servers; capacity credentials are sent here."}}},
			{Fields: []modules.FormField{{ID: "akamai-capacity-token", JSONPath: "capacity_token", Label: "Capacity API Token", Type: "text", Placeholder: "{env:AKAMAI_CAPACITY_TOKEN}", HelpText: "Optional separate bearer token. Required only for capacity reads; the Linode API token is never substituted."}}},
			{Fields: []modules.FormField{{ID: "akamai-request-timeout", JSONPath: "request_timeout", Label: "Request Timeout", Type: "text", Placeholder: "30s", HelpText: "Positive duration below 1m."}}},
		}}}},
	})
}

type module struct {
	attempt temporalutil.ExecuteActivityFunc[request, result]
	upload  temporalutil.ExecuteActivityFunc[request, result]
	wait    temporalutil.ExecuteActivityFunc[request, result]
}

// NewModule validates local config and registers single-attempt activities.
func NewModule(config *ModuleConfig, w worker.Worker) (*module, error) {
	if config == nil {
		return nil, errors.New("Akamai module config is nil")
	}
	c := config.WithDefaults()
	if err := c.Validate(); err != nil {
		return nil, err
	}
	client := newAPIClient(c)
	m := &module{}
	// Provider writes have no idempotency key; lost responses require reconciliation.
	single := temporalutil.WithActivityRetryPolicy(&temporal.RetryPolicy{MaximumAttempts: 1})
	m.attempt = temporalutil.RegisterActivity(w, ModuleName, "request_attempt", client.attempt, temporalutil.DefaultFastTimeout, single)
	m.upload = temporalutil.RegisterActivity(w, ModuleName, "upload_attachment", client.attempt, temporalutil.DefaultSlowTimeout, single)
	m.wait = temporalutil.RegisterActivity(w, ModuleName, "wait_for_state", client.waitForState, temporalutil.DefaultFastTimeout)
	return m, nil
}

func (*module) Doc() string {
	return "Breakfix for an existing Linode instance: power actions, guarded LKE node recycling, repair tickets, and host capacity reads. Uncertain mutations require reconciliation before retrying."
}

func (m *module) execute(ctx workflow.Context, r request) (*result, error) {
	spec, err := r.spec()
	if err != nil {
		return nil, err
	}
	mutation := spec.method != http.MethodGet
	fn := m.attempt
	retry := temporalutil.DefaultRetryPolicy
	// Temporal retries activity timeouts, which cannot prove a write was unsent.
	if mutation {
		retry = &temporal.RetryPolicy{MaximumAttempts: 1}
	}
	if r.Action == "attach_support_ticket_file" {
		fn = m.upload
	}
	v, err := fn(ctx, r, temporalutil.WithActivityRetryPolicy(retry)).Get(ctx)
	if !mutation && temporal.IsTimeoutError(err) && ctx.Err() == nil {
		return nil, failure("ProviderUnavailable", "provider read timed out")
	}
	if mutation && err != nil {
		var app *temporal.ApplicationError
		if !errors.As(err, &app) {
			return nil, failure("SubmissionUnknown", "mutation activity did not return a provider result; reconcile before retrying")
		}
	}
	if err == nil && v == nil {
		return nil, contract("empty activity result")
	}
	return v, err
}

func checkNode(ctx workflow.Context, clusterID int64, nodeID string, instanceID int64, read func(workflow.Context, request) (*result, error)) (*LKENode, *Instance, error) {
	node, e := read(ctx, request{Action: "get_lke_node", ClusterID: clusterID, NodeID: nodeID})
	if e != nil {
		return nil, nil, e
	}
	if node.Node == nil || node.Node.InstanceID == nil {
		return nil, nil, failure("ScopeMismatch", fmt.Sprintf("LKE node %q in cluster %d has no instance; expected %d", nodeID, clusterID, instanceID))
	}
	if *node.Node.InstanceID != instanceID {
		return nil, nil, failure("ScopeMismatch", fmt.Sprintf("LKE node %q in cluster %d maps to instance %d; expected %d", nodeID, clusterID, *node.Node.InstanceID, instanceID))
	}
	inst, e := read(ctx, request{Action: "get_instance", InstanceID: instanceID})
	if e != nil {
		return nil, nil, e
	}
	if inst.Instance == nil || inst.Instance.LKEClusterID == nil {
		return nil, nil, failure("ScopeMismatch", fmt.Sprintf("instance %d has no LKE cluster; expected %d", instanceID, clusterID))
	}
	if *inst.Instance.LKEClusterID != clusterID {
		return nil, nil, failure("ScopeMismatch", fmt.Sprintf("instance %d belongs to LKE cluster %d; expected %d", instanceID, *inst.Instance.LKEClusterID, clusterID))
	}
	return node.Node, inst.Instance, nil
}

// The API has no conditional recycle, so repair ownership must be serialized.
func (m *module) recycle(ctx workflow.Context, r request) (*SubmissionReceipt, error) {
	if _, e := r.spec(); e != nil {
		return nil, e
	}
	if _, _, e := checkNode(ctx, r.ClusterID, r.NodeID, r.InstanceID, m.execute); e != nil {
		return nil, e
	}
	v, e := m.execute(ctx, r)
	if e != nil {
		return nil, e
	}
	return v.Receipt, nil
}

func (m *module) resolve(ctx workflow.Context, instanceID int64, clusterID *int64) (workerRef *LKEWorkerRef, err error) {
	bytesRead := 0
	read := func(ctx workflow.Context, r request) (*result, error) {
		v, err := m.execute(ctx, r)
		if err != nil {
			return nil, err
		}
		b, err := json.Marshal(v)
		if err != nil {
			return nil, contract()
		}
		bytesRead += len(b)
		if bytesRead > maxJSONBytes {
			return nil, failure("ResponseTooLarge", "LKE resolution exceeds cumulative 8 MiB limit")
		}
		return v, nil
	}
	inst, e := read(ctx, request{Action: "get_instance", InstanceID: instanceID})
	if e != nil {
		return nil, e
	}
	if inst.Instance == nil {
		return nil, contract("instance is missing")
	}
	if inst.Instance.LKEClusterID == nil {
		return nil, failure("ScopeMismatch", "instance is not an LKE worker")
	}
	cid := *inst.Instance.LKEClusterID
	if clusterID != nil && *clusterID != cid {
		return nil, failure("ScopeMismatch", fmt.Sprintf("instance %d belongs to LKE cluster %d, expected %d", instanceID, cid, *clusterID))
	}
	var found *LKEWorkerRef
	seenPools := map[int64]bool{}
	seenNodes := map[string]bool{}
	pages, total := int64(-1), int64(-1)
	// The byte budget bounds the scan without assuming a fleet size.
	for page := int64(1); ; page++ {
		v, err := read(ctx, request{Action: "list_lke_node_pools", ClusterID: cid, Page: page, PageSize: 100})
		if err != nil {
			return nil, err
		}
		p := v.Pools
		if p == nil {
			return nil, contract("LKE pool page is missing")
		}
		if len(p.Issues) > 0 {
			return nil, failure("ResolutionUnstable", "LKE pool inventory contains rejected rows; inspect page issues before resolving")
		}
		if pages >= 0 && (pages != p.Pages || total != p.Results) {
			return nil, failure("ResolutionUnstable", "LKE pool pagination changed during resolution")
		}
		pages, total = p.Pages, p.Results
		if len(p.Items) == 0 && page < pages {
			return nil, failure("ResolutionUnstable", "LKE pool pagination made no progress")
		}
		for _, pool := range p.Items {
			if seenPools[pool.ID] {
				return nil, failure("ResolutionUnstable", "LKE pool repeated across pages")
			}
			seenPools[pool.ID] = true
			for _, node := range pool.Nodes {
				if seenNodes[node.ID] {
					return nil, failure("ResolutionUnstable", "LKE node repeated across pools")
				}
				seenNodes[node.ID] = true
				if node.InstanceID != nil && *node.InstanceID == instanceID {
					if found != nil {
						return nil, failure("ResolutionUnstable", "instance maps to multiple LKE nodes")
					}
					found = &LKEWorkerRef{InstanceID: instanceID, ClusterID: cid, PoolID: pool.ID, NodeID: node.ID, Region: inst.Instance.Region}
				}
			}
		}
		if page >= pages {
			if int64(len(seenPools)) != total {
				return nil, failure("ResolutionUnstable", "LKE pool result count changed during resolution")
			}
			if found == nil {
				return nil, failure("ResolutionUnstable", "instance has no current LKE node mapping")
			}
			node, current, err := checkNode(ctx, cid, found.NodeID, instanceID, read)
			if err != nil {
				return nil, err
			}
			if node.PoolID != nil && *node.PoolID != found.PoolID || current.Region != found.Region {
				return nil, failure("ResolutionUnstable", "LKE node mapping changed during resolution")
			}
			pool, err := read(ctx, request{Action: "get_lke_node_pool", ClusterID: cid, PoolID: found.PoolID})
			if err != nil {
				return nil, err
			}
			if pool.Pool == nil {
				return nil, contract("LKE pool is missing")
			}
			matches := 0
			for _, n := range pool.Pool.Nodes {
				if n.ID == found.NodeID && n.InstanceID != nil && *n.InstanceID == instanceID {
					matches++
				}
			}
			if matches != 1 {
				return nil, failure("ResolutionUnstable", "LKE node pool membership changed during resolution")
			}
			return found, nil
		}
	}
}

func waitDurations(timeout, interval string) (time.Duration, time.Duration, error) {
	t, e := time.ParseDuration(timeout)
	if e != nil || t <= 0 {
		return 0, 0, invalid("timeout must be a positive duration")
	}
	p, e := time.ParseDuration(interval)
	if e != nil || p <= 0 {
		return 0, 0, invalid("poll_interval must be a positive duration")
	}
	return t, p, nil
}

func (m *module) waitInstance(ctx workflow.Context, id int64, state, timeout, interval string) (*Instance, error) {
	if id <= 0 || (state != "running" && state != "offline") {
		return nil, invalid("instance_id must be positive and state must be running or offline")
	}
	v, err := m.waitState(ctx, request{Action: "get_instance", InstanceID: id, State: state}, timeout, interval)
	if err != nil {
		return nil, err
	}
	return v.Instance, nil
}

func (m *module) waitTicketClosed(ctx workflow.Context, id int64, timeout, interval string) (*Ticket, error) {
	if id <= 0 {
		return nil, invalid("ticket_id must be positive")
	}
	v, err := m.waitState(ctx, request{Action: "get_support_ticket", TicketID: id, State: "closed"}, timeout, interval)
	if err != nil {
		return nil, err
	}
	return v.Ticket, nil
}

func (m *module) waitState(ctx workflow.Context, r request, timeout, interval string) (*result, error) {
	budget, period, err := waitDurations(timeout, interval)
	if err != nil {
		return nil, err
	}
	deadline := workflow.Now(ctx).Add(budget)
	r.PollInterval = period
	v, err := m.wait(ctx, r,
		temporalutil.WithActivityStartToCloseTimeout(min(budget, temporalutil.DefaultFastTimeout.StartToClose)),
		temporalutil.WithActivityScheduleToCloseTimeout(budget),
		temporalutil.WithActivityRetryPolicy(&temporal.RetryPolicy{InitialInterval: period, BackoffCoefficient: 1, MaximumInterval: period}),
	).Get(ctx)
	if err != nil && (temporal.IsTimeoutError(err) || ctx.Err() == nil && !workflow.Now(ctx).Before(deadline)) {
		return nil, temporal.NewNonRetryableApplicationError("provider state was not confirmed before the deadline", "WaitTimeout", err)
	}
	if err == nil {
		if stateErr := checkWaitState(r, v); stateErr != nil {
			return nil, stateErr
		}
	}
	return v, err
}
