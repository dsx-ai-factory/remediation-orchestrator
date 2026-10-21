// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package firebird

import (
	"fmt"
	"net/url"
	"regexp"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

const (
	// ModuleName is the name used to register the Firebird module.
	ModuleName = "firebird"

	defaultProject             = "default"
	defaultRequestTimeout      = 30 * time.Second
	defaultRetryCount          = 5
	defaultOperationTimeout    = 10 * time.Minute
	defaultOperationPollPeriod = 2 * time.Second
	maxConsecutivePollFailures = 5
)

var externalPlaceholderPattern = regexp.MustCompile(`^\{(?:env:[A-Z_][A-Z0-9_]*|file:[^{}]+|jsonfile:[^{}]+:[^{}]+|jsonfile_as_file:[^{}]+:[^{}]+)\}$`)

// ModuleConfig configures Firebird authentication, request handling, and workflow behavior.
type ModuleConfig struct {
	GRPCEndpoint             string   `json:"grpc_endpoint,omitempty" toml:"grpc_endpoint"`                             // oss-allow: private-surface Firebird configuration schema
	DefaultProject           string   `json:"default_project,omitempty" toml:"default_project"`                         // oss-allow: private-surface Firebird configuration schema
	ClientID                 string   `json:"client_id,omitempty" toml:"client_id"`                                     // oss-allow: private-surface Firebird configuration schema
	ClientSecret             string   `json:"client_secret,omitempty" toml:"client_secret"`                             // oss-allow: private-surface Firebird configuration schema
	RequestTimeout           string   `json:"request_timeout,omitempty" toml:"request_timeout"`                         // oss-allow: private-surface Firebird configuration schema
	RetryCount               int      `json:"retry_count,omitempty" toml:"retry_count"`                                 // oss-allow: private-surface Firebird configuration schema
	OperationWaitTimeout     string   `json:"operation_wait_timeout,omitempty" toml:"operation_wait_timeout"`           // oss-allow: private-surface Firebird configuration schema
	HostnameTag              string   `json:"hostname_tag,omitempty" toml:"hostname_tag"`                               // oss-allow: private-surface Firebird configuration schema
	EnableKnowledgeGraphSync bool     `json:"enable_knowledge_graph_sync,omitempty" toml:"enable_knowledge_graph_sync"` // oss-allow: private-surface Firebird configuration schema
	KnowledgeGraphTags       []string `json:"knowledge_graph_tags,omitempty" toml:"knowledge_graph_tags"`               // oss-allow: private-surface Firebird configuration schema
}

type workflowKnowledgeGraphConfig struct {
	HostnameTag string
	Tags        []string
}

// Dependencies returns the modules that Firebird requires.
func (ModuleConfig) Dependencies() []string {
	return []string{"signalstore"}
}

// WithDefaults returns a copy with optional values populated.
func (mc ModuleConfig) WithDefaults() ModuleConfig {
	if mc.DefaultProject == "" {
		mc.DefaultProject = defaultProject
	}
	if mc.RequestTimeout == "" {
		mc.RequestTimeout = defaultRequestTimeout.String()
	}
	if mc.RetryCount == 0 {
		mc.RetryCount = defaultRetryCount
	}
	if mc.OperationWaitTimeout == "" {
		mc.OperationWaitTimeout = defaultOperationTimeout.String()
	}
	return mc
}

// Validate checks that the configuration is safe and internally consistent.
func (mc ModuleConfig) Validate() error {
	cfg := mc.WithDefaults()
	if cfg.GRPCEndpoint == "" {
		return fmt.Errorf("`grpc_endpoint` is required")
	}
	if err := validateHTTPSEndpoint("grpc_endpoint", cfg.GRPCEndpoint); err != nil {
		return err
	}
	if cfg.ClientID == "" {
		return fmt.Errorf("`client_id` is required")
	}
	if cfg.ClientSecret == "" {
		return fmt.Errorf("`client_secret` is required")
	}
	if cfg.RetryCount < 0 {
		return fmt.Errorf("`retry_count` must not be negative")
	}
	requestTimeout, err := positiveDuration("request_timeout", cfg.RequestTimeout)
	if err != nil {
		return err
	}
	if requestTimeout >= temporalutil.DefaultFastTimeout.StartToClose {
		return fmt.Errorf(
			"`request_timeout` must be less than the fast activity timeout of %s",
			temporalutil.DefaultFastTimeout.StartToClose,
		)
	}
	if _, err := positiveDuration("operation_wait_timeout", cfg.OperationWaitTimeout); err != nil {
		return err
	}
	return nil
}

func (mc ModuleConfig) requestTimeout() time.Duration {
	d, _ := time.ParseDuration(mc.WithDefaults().RequestTimeout)
	return d
}

func (mc ModuleConfig) operationWaitTimeout() time.Duration {
	d, _ := time.ParseDuration(mc.WithDefaults().OperationWaitTimeout)
	return d
}

func (mc ModuleConfig) operationWaitTimeoutForWorkflow(ctx workflow.Context) (time.Duration, error) {
	var timeout time.Duration
	encoded := workflow.SideEffect(ctx, func(workflow.Context) any {
		return mc.operationWaitTimeout()
	})
	if err := encoded.Get(&timeout); err != nil {
		return 0, fmt.Errorf("read Firebird operation wait timeout from workflow history: %w", err)
	}
	return timeout, nil
}

func (mc ModuleConfig) hostnameTagForWorkflow(ctx workflow.Context) (string, error) {
	var hostnameTag string
	encoded := workflow.SideEffect(ctx, func(workflow.Context) any {
		return mc.HostnameTag
	})
	if err := encoded.Get(&hostnameTag); err != nil {
		return "", fmt.Errorf("read Firebird hostname tag from workflow history: %w", err)
	}
	return hostnameTag, nil
}

func (mc ModuleConfig) knowledgeGraphConfigForWorkflow(ctx workflow.Context) (workflowKnowledgeGraphConfig, error) {
	var config workflowKnowledgeGraphConfig
	encoded := workflow.SideEffect(ctx, func(workflow.Context) any {
		return workflowKnowledgeGraphConfig{
			HostnameTag: mc.HostnameTag,
			Tags:        append([]string(nil), mc.KnowledgeGraphTags...),
		}
	})
	if err := encoded.Get(&config); err != nil {
		return workflowKnowledgeGraphConfig{}, fmt.Errorf("read Firebird knowledge graph config from workflow history: %w", err)
	}
	return config, nil
}

func validateHTTPSEndpoint(name, raw string) error {
	if externalPlaceholderPattern.MatchString(raw) {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil ||
		u.Scheme != "https" ||
		u.Host == "" ||
		u.User != nil ||
		(u.Path != "" && u.Path != "/") ||
		u.RawQuery != "" ||
		u.Fragment != "" {
		return fmt.Errorf("`%s` must be a valid HTTPS endpoint without credentials", name)
	}
	return nil
}

func positiveDuration(name, raw string) (time.Duration, error) {
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("`%s` must be a positive duration", name)
	}
	return d, nil
}
