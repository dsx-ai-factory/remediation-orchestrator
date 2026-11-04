// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package sharedresultstore publishes screen test documents from Go workflows
// to a configured test result store.
package sharedresultstore

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	httpmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/http"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/testresultstore/routes"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// Documents stream from files inside the publish activity, while a fitness
// decision is a small request built in workflow code, so the publisher needs
// both of the HTTP module's POST paths
type filePoster interface {
	HasAuthProfile(string) bool
	PostFile(context.Context, string, *scriptrt.File, map[string]string, string, string) (*httpmodule.Response, error)
	Post(workflow.Context, string, string, map[string]string, string, string, bool) (*httpmodule.Response, error)
}

// Config identifies the destination and an existing HTTP OAuth2 profile.
// Omitting this configuration disables publishing.
type Config struct {
	// BaseURL includes the destination tenant query parameter.
	BaseURL     string `toml:"base_url" json:"base_url"`
	AuthProfile string `toml:"auth_profile" json:"auth_profile"`
}

// Validate checks the publisher configuration without making a network request.
func (c Config) Validate() error {
	endpoint, err := url.Parse(c.BaseURL)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Fragment != "" || endpoint.Opaque != "" {
		return fmt.Errorf("shared result-store base_url must be an HTTPS URL without credentials or fragment")
	}
	query, err := url.ParseQuery(endpoint.RawQuery)
	if err != nil {
		return fmt.Errorf("shared result-store base_url query: %w", err)
	}
	tenants := query["tenant"]
	if len(tenants) != 1 || tenants[0] == "" || strings.TrimSpace(tenants[0]) != tenants[0] {
		return fmt.Errorf("shared result-store base_url must contain one non-empty tenant query parameter without surrounding whitespace")
	}
	if c.AuthProfile == "" || strings.TrimSpace(c.AuthProfile) != c.AuthProfile {
		return fmt.Errorf("shared result-store auth_profile must be non-empty and have no surrounding whitespace")
	}
	return nil
}

// Publisher owns a result-store activity and its delivery policy while reusing
// the HTTP module's file streaming and authentication.
type Publisher struct {
	config    *Config
	client    filePoster
	publishFn temporalutil.ExecuteActivityFunc[publishActivityArgs, struct{}]
}

type publishActivityArgs struct {
	URL         string         `json:"url"`
	Path        string         `json:"path"`
	AuthProfile string         `json:"auth_profile"`
	Document    *scriptrt.File `json:"document"`
}

type workflowConfig struct {
	Enabled bool
	Config  Config
}

type ingestReceipt struct {
	Status      string `json:"status"`
	RecordID    string `json:"record_id"`
	MessageID   string `json:"message_id"`
	ContentHash string `json:"content_hash"`
}

// New constructs a publisher using the configured HTTP module. A nil
// configuration disables publication and does not require an HTTP module.
// Retain the HTTP module and auth profile while enabled publishing histories
// may replay, even if publication is disabled for new executions.
func New(config *Config, client filePoster, w worker.Worker) (*Publisher, error) {
	// A disabled module can still replay an enabled recorded configuration;
	// preserve a missing HTTP dependency as nil rather than a nil receiver.
	if module, ok := client.(*httpmodule.Module); ok && module == nil {
		client = nil
	}
	if config != nil {
		if err := config.Validate(); err != nil {
			return nil, err
		}
		if client == nil {
			return nil, fmt.Errorf("shared result-store publishing requires the HTTP module")
		}
		if !client.HasAuthProfile(config.AuthProfile) {
			return nil, fmt.Errorf("shared result-store auth_profile %q is not configured in the HTTP module", config.AuthProfile)
		}
		copied := *config
		config = &copied
	}
	p := &Publisher{config: config, client: client}
	// Disabled publishers must still register the activity for histories whose
	// recorded configuration enabled delivery.
	p.publishFn = temporalutil.RegisterActivity(w, "screentest", "publish_shared_result_store", p.publishActivity,
		temporalutil.Timeout{StartToClose: 30 * time.Second, ScheduleToClose: 30 * time.Second},
		temporalutil.WithActivityRetryPolicy(publishRetryPolicy()))
	return p, nil
}

// PublishDispatch schedules streaming publication of one complete 3.x dispatch document.
// The caller must reference a persisted file, not encode document bytes in its ID.
func (p *Publisher) PublishDispatch(ctx workflow.Context, document *scriptrt.File) error {
	return p.publish(ctx, routes.DispatchesPath, document)
}

// PublishRecord schedules streaming publication of one complete 3.x decision record.
func (p *Publisher) PublishRecord(ctx workflow.Context, document *scriptrt.File) error {
	return p.publish(ctx, routes.RecordsPath, document)
}

func (p *Publisher) configuration(ctx workflow.Context) (workflowConfig, error) {
	// Record the disabled state too, so a configuration rollout cannot introduce
	// HTTP commands while replaying a workflow that originally skipped publishing.
	encoded := workflow.SideEffect(ctx, func(workflow.Context) any {
		if p.config == nil {
			return workflowConfig{}
		}
		return workflowConfig{Enabled: true, Config: *p.config}
	})
	var config workflowConfig
	if err := encoded.Get(&config); err != nil {
		return workflowConfig{}, fmt.Errorf("read shared result-store configuration: %w", err)
	}
	return config, nil
}

func (p *Publisher) publish(ctx workflow.Context, path string, document *scriptrt.File) error {
	config, err := p.configuration(ctx)
	if err != nil {
		return err
	}
	if !config.Enabled {
		return nil
	}
	if document == nil {
		return temporal.NewNonRetryableApplicationError("result-store document is required", "InvalidInput", nil)
	}
	if p.client == nil {
		return fmt.Errorf("shared result-store publishing requires the HTTP module")
	}
	endpoint, err := url.JoinPath(config.Config.BaseURL, path)
	if err != nil {
		return fmt.Errorf("build shared result-store URL: %w", err)
	}

	_, err = p.publishFn(ctx, publishActivityArgs{
		URL: endpoint, Path: path, AuthProfile: config.Config.AuthProfile, Document: document,
	}).Get(ctx)
	if err != nil {
		return fmt.Errorf("publish result-store document: %w", err)
	}
	return nil
}

func (p *Publisher) publishActivity(ctx context.Context, args publishActivityArgs) (*struct{}, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	response, err := p.client.PostFile(ctx, args.URL, args.Document, nil, args.AuthProfile, "application/json")
	if err != nil {
		return nil, err
	}
	if response == nil {
		return nil, fmt.Errorf("HTTP module returned no response")
	}
	if response.StatusCode == http.StatusOK || response.StatusCode == http.StatusCreated {
		if !validIngestReceipt(args.Path, response) {
			return nil, temporal.NewNonRetryableApplicationError("response did not confirm storage", "ResultStoreInvalidReceipt", nil)
		}
		return &struct{}{}, nil
	}
	message := fmt.Sprintf("publish result-store document: HTTP status %d", response.StatusCode)
	if response.StatusCode == http.StatusRequestTimeout || response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500 && response.StatusCode <= 599 {
		return nil, temporal.NewApplicationErrorWithOptions(message, "ResultStoreRetryableStatus",
			temporal.ApplicationErrorOptions{NextRetryDelay: response.RetryAfter})
	}
	return nil, temporal.NewNonRetryableApplicationError(message, "ResultStoreRejectedDocument", nil)
}

func publishRetryPolicy() *temporal.RetryPolicy {
	return &temporal.RetryPolicy{
		InitialInterval:    time.Second,
		BackoffCoefficient: 2,
		MaximumInterval:    2 * time.Second,
		MaximumAttempts:    3,
	}
}

// Redirects can produce login pages with HTTP 200. Validate the receiver's
// acknowledgement shape without reopening the file; this does not correlate
// its receipt ID or hash with the uploaded document bytes.
func validIngestReceipt(path string, response *httpmodule.Response) bool {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(response.Body), &fields); err != nil || fields == nil {
		return false
	}
	var receipt ingestReceipt
	for _, field := range []struct {
		name  string
		value *string
	}{
		{"status", &receipt.Status},
		{"record_id", &receipt.RecordID},
		{"message_id", &receipt.MessageID},
		{"content_hash", &receipt.ContentHash},
	} {
		if raw, exists := fields[field.name]; exists {
			if string(raw) == "null" || json.Unmarshal(raw, field.value) != nil {
				return false
			}
		}
	}
	if len(receipt.ContentHash) != len("sha256:")+64 || !strings.HasPrefix(receipt.ContentHash, "sha256:") {
		return false
	}
	for _, digit := range receipt.ContentHash[len("sha256:"):] {
		if (digit < '0' || digit > '9') && (digit < 'a' || digit > 'f') {
			return false
		}
	}
	validID := func(id string) bool { return id != "" && len(id) <= 256 && !strings.ContainsRune(id, '\x00') }
	switch path {
	case routes.RecordsPath:
		return response.StatusCode == http.StatusCreated && receipt.Status == "stored" && validID(receipt.RecordID) && receipt.MessageID == ""
	case routes.DispatchesPath:
		statusMatches := response.StatusCode == http.StatusCreated && receipt.Status == "stored" || response.StatusCode == http.StatusOK && receipt.Status == "duplicate"
		return statusMatches && validID(receipt.MessageID) && receipt.RecordID == ""
	default:
		return false
	}
}
