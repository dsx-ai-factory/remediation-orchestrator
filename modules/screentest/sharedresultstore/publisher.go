// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package sharedresultstore publishes screen test documents from Go workflows
// to a configured test result store.
package sharedresultstore

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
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
	ValidateAuthProfileURL(string, string) error
	PostFile(context.Context, string, *scriptrt.File, map[string]string, string, string) (*httpmodule.Response, error)
	Post(workflow.Context, string, string, map[string]string, string, string, bool) (*httpmodule.Response, error)
}

// Config identifies the destination and an existing HTTP OAuth2 profile.
// Omitting this configuration disables publishing.
type Config struct {
	// BaseURL includes the destination tenant query parameter.
	BaseURL string `toml:"base_url" json:"base_url"`
	// AuthProfile selects the HTTP module's existing authentication and URL policy.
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

// A blocked result path should be reported before tests run, without making
// publication policy a prerequisite for module loading or workflow replay.
func (p *Publisher) validateDestinations(config Config) error {
	if err := config.Validate(); err != nil {
		return err
	}
	if p.client == nil {
		return fmt.Errorf("shared result-store publishing requires the HTTP module")
	}
	for _, path := range []string{routes.DispatchesPath, routes.RecordsPath} {
		endpoint, err := url.JoinPath(config.BaseURL, path)
		if err != nil {
			return fmt.Errorf("build shared result-store URL: %w", err)
		}
		if err := p.client.ValidateAuthProfileURL(config.AuthProfile, endpoint); err != nil {
			return fmt.Errorf("shared result-store destination %s: %w", path, err)
		}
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
	URL         string            `json:"url"`
	Path        string            `json:"path"`
	AuthProfile string            `json:"auth_profile"`
	Document    *scriptrt.File    `json:"document"`
	Identity    *DocumentIdentity `json:"identity,omitempty"`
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
// Pending uploads enforce the current HTTP authentication and destination policy
// inside the activity, independently of recorded workflow configuration.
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

// ConfigForExecution records the destination so activities before and after a
// test use the same configuration, even across worker configuration changes.
func (p *Publisher) ConfigForExecution(ctx workflow.Context) (*Config, error) {
	config, err := p.configuration(ctx)
	if err != nil || !config.Enabled {
		return nil, err
	}
	if err := config.Config.Validate(); err != nil {
		return nil, err
	}
	return &config.Config, nil
}

// PublishVerifiedDispatchInActivity posts a validated dispatch without persisting
// an intermediate file. The caller owns retries, and the temporary file
// reference is never returned in a workflow payload.
func (p *Publisher) PublishVerifiedDispatchInActivity(ctx context.Context, config Config, contract string, identity DocumentIdentity) error {
	if !ValidDocumentID(identity.ID) || !ValidContentHash(identity.ContentHash) {
		return temporal.NewNonRetryableApplicationError("result-store document identity is invalid", "InvalidInput", nil)
	}
	if err := p.validateDestinations(config); err != nil {
		return temporal.NewNonRetryableApplicationError(err.Error(), "ResultStoreInvalidConfiguration", nil)
	}
	endpoint, err := url.JoinPath(config.BaseURL, routes.DispatchesPath)
	if err != nil {
		return err
	}
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("dispatch-publication", dispatchFileSource{contract: contract})
	_, err = p.publishActivity(scriptrt.WithFileSourceRegistry(ctx, registry), publishActivityArgs{
		URL: endpoint, Path: routes.DispatchesPath, AuthProfile: config.AuthProfile,
		Document: scriptrt.NewFile("dispatch.json", "dispatch-publication", "dispatch"), Identity: &identity,
	})
	return err
}

type dispatchFileSource struct {
	contract string
}

func (s dispatchFileSource) OpenFile(context.Context, string, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(s.contract)), nil
}

// PublishVerifiedRecordTo uses the destination recorded before test execution,
// so a rollout cannot send the result to a different store from its dispatch.
func (p *Publisher) PublishVerifiedRecordTo(ctx workflow.Context, config Config, document *scriptrt.File, identity DocumentIdentity) error {
	if err := config.Validate(); err != nil {
		return err
	}
	return p.publishWithConfiguration(ctx, workflowConfig{Enabled: true, Config: config}, routes.RecordsPath, document, &identity)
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
	return p.publishWithConfiguration(ctx, config, path, document, nil)
}

func (p *Publisher) publishWithConfiguration(ctx workflow.Context, config workflowConfig, path string, document *scriptrt.File, identity *DocumentIdentity) error {
	if !config.Enabled {
		return nil
	}
	if document == nil {
		return temporal.NewNonRetryableApplicationError("result-store document is required", "InvalidInput", nil)
	}
	if identity != nil && (!ValidDocumentID(identity.ID) || !ValidContentHash(identity.ContentHash)) {
		return temporal.NewNonRetryableApplicationError("result-store document identity is invalid", "InvalidInput", nil)
	}
	endpoint, err := url.JoinPath(config.Config.BaseURL, path)
	if err != nil {
		return fmt.Errorf("build shared result-store URL: %w", err)
	}

	_, err = p.publishFn(ctx, publishActivityArgs{
		URL: endpoint, Path: path, AuthProfile: config.Config.AuthProfile, Document: document,
		Identity: identity,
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
	if p.client == nil {
		return nil, temporal.NewNonRetryableApplicationError("shared result-store publishing requires the HTTP module", "ResultStoreInvalidConfiguration", nil)
	}
	if !p.client.HasAuthProfile(args.AuthProfile) {
		return nil, temporal.NewNonRetryableApplicationError(fmt.Sprintf("shared result-store auth_profile %q is not configured in the HTTP module", args.AuthProfile), "ResultStoreInvalidConfiguration", nil)
	}
	response, err := p.client.PostFile(ctx, args.URL, args.Document, nil, args.AuthProfile, "application/json")
	if err != nil {
		return nil, err
	}
	if response == nil {
		return nil, fmt.Errorf("HTTP module returned no response")
	}
	if response.StatusCode == http.StatusOK || response.StatusCode == http.StatusCreated {
		if !confirmedIngestReceipt(args.Path, response, args.Identity) {
			return nil, temporal.NewNonRetryableApplicationError("response did not confirm storage", "ResultStoreInvalidReceipt", nil)
		}
		return &struct{}{}, nil
	}
	if args.Identity != nil && args.Path == routes.RecordsPath && response.StatusCode == http.StatusConflict && confirmsStoredRecord(response.Body, args.Identity.ContentHash) {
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

func confirmedIngestReceipt(path string, response *httpmodule.Response, identity *DocumentIdentity) bool {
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
	if !ValidContentHash(receipt.ContentHash) || identity != nil && receipt.ContentHash != identity.ContentHash {
		return false
	}
	switch path {
	case routes.RecordsPath:
		return response.StatusCode == http.StatusCreated && receipt.Status == "stored" && ValidDocumentID(receipt.RecordID) && receipt.MessageID == "" && (identity == nil || receipt.RecordID == identity.ID)
	case routes.DispatchesPath:
		statusMatches := response.StatusCode == http.StatusCreated && receipt.Status == "stored" || response.StatusCode == http.StatusOK && receipt.Status == "duplicate"
		return statusMatches && ValidDocumentID(receipt.MessageID) && receipt.RecordID == "" && (identity == nil || receipt.MessageID == identity.ID)
	default:
		return false
	}
}

// The record endpoint reports duplicates and conflicting content with the same
// HTTP status. Only a matching canonical hash proves the submitted record is kept.
func confirmsStoredRecord(body, expectedHash string) bool {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &fields); err != nil || fields == nil {
		return false
	}
	var storedHash string
	if err := json.Unmarshal(fields["stored_content_hash"], &storedHash); err != nil {
		return false
	}
	return ValidContentHash(storedHash) && storedHash == expectedHash
}
