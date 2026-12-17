// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package sharedresultstore publishes screen test documents from Go workflows
// to a configured test result store.
package sharedresultstore

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"io"
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	httpmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/http"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/objectstore"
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

// Each wire format owns both its request body and its acceptance contract.
// Transports own delivery and authentication; the publisher owns retries.
type publicationAdapter interface {
	Prepare(context.Context, *scriptrt.File, publicationMetadata) (context.Context, *scriptrt.File)
	Accepted(*httpmodule.Response) bool
}

func publicationAdapterForFormat(format string) (publicationAdapter, error) {
	switch format {
	case "envelope":
		return envelopePublicationAdapter{}, nil
	case "", "raw":
		return rawPublicationAdapter{}, nil
	default:
		return nil, fmt.Errorf("publication format %q must be envelope or raw", format)
	}
}

// A blocked result path should be reported before tests run, without making
// publication policy a prerequisite for module loading or workflow replay.
func (p *Publisher) validateDestinations(config ResolvedConfig) error {
	if err := config.Validate(); err != nil {
		return err
	}
	transport, err := p.transport(config.TransportType(), config.ObjectstoreModule)
	if err != nil {
		return err
	}
	return transport.Validate(config)
}

// Publisher owns the publication activity and delivery policy. Transports
// delegate credentials and network operations to the configured modules.
type Publisher struct {
	config       *ResolvedConfig
	client       filePoster
	objectstores map[string]ObjectStore
	publishFn    temporalutil.ExecuteActivityFunc[publishActivityArgs, struct{}]
}

type publishActivityArgs struct {
	Type                   TransportType            `json:"type,omitempty"`
	ObjectstoreModule      string                   `json:"objectstore_module,omitempty"`
	KeyPrefix              string                   `json:"key_prefix,omitempty"`
	URL                    string                   `json:"url"`
	Kind                   string                   `json:"kind"`
	IDField                string                   `json:"id_field,omitempty"`
	AuthProfile            string                   `json:"auth_profile"`
	Document               *scriptrt.File           `json:"document"`
	Identity               *DocumentIdentity        `json:"identity,omitempty"`
	Format                 string                   `json:"format,omitempty"`
	ObjectstoreDestination *objectstore.Destination `json:"objectstore_destination,omitempty"`
}

func publicationArgs(config ResolvedConfig, kind, idField string, document *scriptrt.File, identity *DocumentIdentity) publishActivityArgs {
	return publishActivityArgs{
		Type:                   config.Type,
		ObjectstoreModule:      config.ObjectstoreModule,
		KeyPrefix:              config.KeyPrefix,
		URL:                    config.BaseURL,
		Kind:                   kind,
		IDField:                idField,
		Document:               document,
		Identity:               identity,
		AuthProfile:            config.AuthProfile,
		Format:                 config.publicationFormat(),
		ObjectstoreDestination: config.ObjectstoreDestination,
	}
}

// The publishing entry point chooses identity; formats do not depend on API routes.
type publicationMetadata struct {
	Kind       string
	DocumentID string
	IDField    string
}

func (m publicationMetadata) documentID(body []byte) (string, error) {
	if m.DocumentID != "" {
		return m.DocumentID, nil
	}
	// Unverified entry points resolve their declared field inside the activity.
	var fields map[string]json.RawMessage
	if err := jsonv2.Unmarshal(body, &fields); err != nil {
		return "", fmt.Errorf("read document identity: %w", err)
	}
	var id string
	if err := jsonv2.Unmarshal(fields[m.IDField], &id); err != nil || id == "" {
		return "", fmt.Errorf("document requires its declared identity field")
	}
	return id, nil
}

type workflowConfig struct {
	Enabled bool
	Config  ResolvedConfig
}

// New constructs a publisher using module-owned transports. A nil config
// disables publication. Pending uploads use their recorded transport and
// destination while enforcing the current module authentication policy.
func New(config *Config, client filePoster, w worker.Worker, options ...Option) (*Publisher, error) {
	// A disabled module can still replay an enabled recorded configuration;
	// preserve a missing HTTP dependency as nil rather than a nil receiver.
	if module, ok := client.(*httpmodule.Module); ok && module == nil {
		client = nil
	}
	p := &Publisher{client: client, objectstores: make(map[string]ObjectStore)}
	for _, option := range options {
		option(p)
	}
	if config != nil {
		resolved, err := config.Resolve()
		if err != nil {
			return nil, err
		}
		transport, err := p.transport(resolved.TransportType(), resolved.ObjectstoreModule)
		if err != nil {
			return nil, err
		}
		if err := transport.Configured(resolved); err != nil {
			return nil, err
		}
		// Persist the effective default so future default changes cannot reinterpret new snapshots.
		resolved.Format = resolved.publicationFormat()
		p.config = &resolved
	}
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
	return p.publish(ctx, "dispatch", "message_id", document)
}

// PublishRecord schedules streaming publication of one complete 3.x decision record.
func (p *Publisher) PublishRecord(ctx workflow.Context, document *scriptrt.File) error {
	return p.publish(ctx, "result", "record_id", document)
}

// ConfigForExecution records the destination so activities before and after a
// test use the same configuration, even across worker configuration changes.
func (p *Publisher) ConfigForExecution(ctx workflow.Context) (*ResolvedConfig, error) {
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
func (p *Publisher) PublishVerifiedDispatchInActivity(ctx context.Context, config ResolvedConfig, contract string, identity DocumentIdentity) error {
	if !ValidDocumentID(identity.ID) || !ValidContentHash(identity.ContentHash) {
		return temporal.NewNonRetryableApplicationError("result-store document identity is invalid", "InvalidInput", nil)
	}
	if err := p.validateDestinations(config); err != nil {
		return temporal.NewNonRetryableApplicationError(err.Error(), "ResultStoreInvalidConfiguration", nil)
	}
	args := publicationArgs(config, "dispatch", "", nil, &identity)
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("dispatch-publication", dispatchFileSource{contract: contract})
	args.Document = scriptrt.NewFile("dispatch.json", "dispatch-publication", "dispatch")
	_, err := p.publishActivity(scriptrt.WithFileSourceRegistry(ctx, registry), args)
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
func (p *Publisher) PublishVerifiedRecordTo(ctx workflow.Context, config ResolvedConfig, document *scriptrt.File, identity DocumentIdentity) error {
	if err := config.Validate(); err != nil {
		return err
	}
	return p.publishWithConfiguration(ctx, workflowConfig{Enabled: true, Config: config}, "result", "", document, &identity)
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

func (p *Publisher) publish(ctx workflow.Context, kind, idField string, document *scriptrt.File) error {
	config, err := p.configuration(ctx)
	if err != nil {
		return err
	}
	return p.publishWithConfiguration(ctx, config, kind, idField, document, nil)
}

func (p *Publisher) publishWithConfiguration(ctx workflow.Context, config workflowConfig, kind, idField string, document *scriptrt.File, identity *DocumentIdentity) error {
	if !config.Enabled {
		return nil
	}
	if document == nil {
		return temporal.NewNonRetryableApplicationError("result-store document is required", "InvalidInput", nil)
	}
	if identity != nil && (!ValidDocumentID(identity.ID) || !ValidContentHash(identity.ContentHash)) {
		return temporal.NewNonRetryableApplicationError("result-store document identity is invalid", "InvalidInput", nil)
	}
	args := publicationArgs(config.Config, kind, idField, document, identity)

	_, err := p.publishFn(ctx, args).Get(ctx)
	if err != nil {
		return fmt.Errorf("publish result-store document: %w", err)
	}
	return nil
}

func (p *Publisher) publishActivity(ctx context.Context, args publishActivityArgs) (*struct{}, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	config := ResolvedConfig{
		Type:                   args.Type,
		ObjectstoreModule:      args.ObjectstoreModule,
		KeyPrefix:              args.KeyPrefix,
		BaseURL:                args.URL,
		AuthProfile:            args.AuthProfile,
		Format:                 args.Format,
		ObjectstoreDestination: args.ObjectstoreDestination,
	}
	// Keep objectstore payload validation at the activity boundary while the
	// transport's checks focus on its recorded destination.
	if config.TransportType() == TransportObjectstore {
		if err := config.Validate(); err != nil {
			return nil, temporal.NewNonRetryableApplicationError(err.Error(), "ResultStoreInvalidConfiguration", nil)
		}
	}
	transport, err := p.transport(config.TransportType(), config.ObjectstoreModule)
	if err != nil {
		return nil, temporal.NewNonRetryableApplicationError(err.Error(), "ResultStoreInvalidConfiguration", nil)
	}
	if err = transport.Configured(config); err != nil {
		return nil, temporal.NewNonRetryableApplicationError(err.Error(), "ResultStoreInvalidConfiguration", nil)
	}
	if args.Document == nil {
		return nil, temporal.NewNonRetryableApplicationError("result-store document is required", "InvalidInput", nil)
	}
	adapter, err := publicationAdapterForFormat(args.Format)
	if err != nil {
		return nil, temporal.NewNonRetryableApplicationError(err.Error(), "ResultStoreInvalidConfiguration", nil)
	}
	metadata := publicationMetadata{Kind: args.Kind, IDField: args.IDField}
	if args.Identity != nil {
		metadata.DocumentID = args.Identity.ID
	}
	if err := transport.Publish(ctx, config, args.Document, adapter, metadata); err != nil {
		return nil, err
	}
	return &struct{}{}, nil
}

func publishRetryPolicy() *temporal.RetryPolicy {
	return &temporal.RetryPolicy{
		InitialInterval:    time.Second,
		BackoffCoefficient: 2,
		MaximumInterval:    2 * time.Second,
		MaximumAttempts:    3,
	}
}
