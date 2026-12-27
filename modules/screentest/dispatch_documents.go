// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/sharedresultstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	v3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
	"github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/validator"
)

type validateDispatchContractArgs struct {
	RunID             string
	Nodes             []string
	ExpectedFramework string `json:",omitempty"`
}

type publishDispatchArgs struct {
	RunID       string
	Publication sharedresultstore.ResolvedConfig
}

type validatedDispatch struct {
	CorrelationID string
}

type prepareDispatchRecordArgs struct {
	Dispatch     validatedDispatch
	ResultRecord *scriptrt.File
}

type preparedDispatchRecord struct {
	Record         *scriptrt.File
	RecordIdentity sharedresultstore.DocumentIdentity
}

type dispatchDocumentActivities struct {
	publisher *sharedresultstore.Publisher
	getRun    func(context.Context, string) (*ScreenTestRun, error)
}

// Match the receiver's default bound without allowing one result to exhaust a worker.
const dispatchMaxDocumentBytes = 16 * 1024 * 1024

const dispatchPublicationAttemptTimeout = 10 * time.Second

var dispatchDocumentSchema = validator.NewValidator(validator.NewEmbeddedDispatchSchemaLoader())

var errDispatchDocumentTooLarge = errors.New("document exceeds publication size limit")

func (a *dispatchDocumentActivities) loadDispatchContract(ctx context.Context, runID string) (string, error) {
	if contextErr := ctx.Err(); contextErr != nil {
		return "", contextErr
	}
	if runID == "" {
		return "", invalidDispatchPublication(fmt.Errorf("dispatch validation requires a screentest run ID"))
	}
	run, err := a.getRun(ctx, runID)
	if err != nil {
		return "", fmt.Errorf("read dispatch run: %w", err)
	}
	contract, ok := run.LaunchArgs[sharedresultstore.DispatchContractLaunchArg].(string)
	if !ok {
		return "", invalidDispatchPublication(fmt.Errorf("stored dispatch run requires a string dispatch_contract launch argument"))
	}
	return contract, nil
}

func (a *dispatchDocumentActivities) validateDispatchContract(ctx context.Context, args validateDispatchContractArgs) (*validatedDispatch, error) {
	contract, err := a.loadDispatchContract(ctx, args.RunID)
	if err != nil {
		return nil, err
	}
	doc, err := decodeDispatchContract(contract)
	if err != nil {
		return nil, invalidDispatchPublication(err)
	}
	var message v3.TestInvocationMessage
	// Schema and receiver field names are exact; differently cased extension
	// fields must not replace the targets checked against the node locks.
	if decodeErr := jsonv2.Unmarshal([]byte(contract), &message); decodeErr != nil {
		return nil, invalidDispatchPublication(fmt.Errorf("read dispatch message: %w", decodeErr))
	}
	if framework := message.Framework; args.ExpectedFramework != "" && framework != nil && framework.Name != args.ExpectedFramework {
		return nil, invalidDispatchPublication(fmt.Errorf("dispatch framework.name %q must match the validator framework %q", framework.Name, args.ExpectedFramework))
	}
	if targetsErr := matchDispatchTargets(message.TestInvocation.Invocations, args.Nodes); targetsErr != nil {
		return nil, invalidDispatchPublication(targetsErr)
	}
	correlationID, _ := dispatchDocumentID(doc, "correlation_id")
	return &validatedDispatch{CorrelationID: correlationID}, nil
}

func (a *dispatchDocumentActivities) publishDispatch(ctx context.Context, args publishDispatchArgs) (*struct{}, error) {
	contract, err := a.loadDispatchContract(ctx, args.RunID)
	if err != nil {
		return nil, err
	}
	var doc map[string]json.RawMessage
	if decodeErr := json.Unmarshal([]byte(contract), &doc); decodeErr != nil {
		return nil, invalidDispatchPublication(fmt.Errorf("read dispatch document identity: %w", decodeErr))
	}
	identity := sharedresultstore.DocumentIdentity{}
	identity.ID, err = dispatchDocumentID(doc, "message_id")
	if err != nil {
		return nil, invalidDispatchPublication(err)
	}
	identity.ContentHash, err = sharedresultstore.DocumentHash([]byte(contract))
	if err != nil {
		return nil, invalidDispatchPublication(err)
	}
	if a.publisher == nil {
		return nil, temporal.NewNonRetryableApplicationError("shared result-store publisher is unavailable", "ResultStoreInvalidConfiguration", nil)
	}
	err = a.publisher.PublishVerifiedDispatchInActivity(ctx, args.Publication, contract, identity)
	if err != nil {
		var applicationErr *temporal.ApplicationError
		if errors.As(err, &applicationErr) && applicationErr.NextRetryDelay() > dispatchPublicationAttemptTimeout {
			// Do not retry before the server permits or hold test execution for
			// a delay longer than one upload attempt's budget.
			return nil, temporal.NewNonRetryableApplicationError(applicationErr.Message(), applicationErr.Type(), nil)
		}
		return nil, err
	}
	return &struct{}{}, nil
}

func decodeDispatchContract(contract string) (map[string]json.RawMessage, error) {
	if len(contract) > dispatchMaxDocumentBytes {
		return nil, fmt.Errorf("dispatch contract exceeds %d bytes", dispatchMaxDocumentBytes)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(contract), &doc); err != nil {
		return nil, fmt.Errorf("decode dispatch contract JSON: %w", err)
	}
	version, versionErr := dispatchDocumentVersion(doc, "dispatch contract")
	if versionErr != nil {
		return nil, versionErr
	}
	var kind string
	if err := json.Unmarshal(doc["kind"], &kind); err != nil || kind != v3.DispatchKindTestInvocation {
		return nil, fmt.Errorf("dispatch execution requires kind TEST_INVOCATION")
	}
	for _, name := range []string{"message_id", "correlation_id"} {
		if _, err := dispatchDocumentID(doc, name); err != nil {
			return nil, err
		}
	}
	if _, err := sharedresultstore.DocumentHash([]byte(contract)); err != nil {
		return nil, fmt.Errorf("validate dispatch JSON: %w", err)
	}
	violations, err := dispatchDocumentSchema.SchemaErrors([]byte(contract), version)
	if err != nil {
		return nil, fmt.Errorf("validate dispatch contract: %w", err)
	}
	if len(violations) > 0 {
		// Activity failures also enter history; do not include unbounded document values.
		return nil, fmt.Errorf("dispatch schema validation failed with %d violations; first at %.256s: %.256s", len(violations), violations[0].Path, violations[0].Message)
	}
	return doc, nil
}

func dispatchDocumentVersion(doc map[string]json.RawMessage, name string) (string, error) {
	var version string
	if err := json.Unmarshal(doc["schema_version"], &version); err != nil {
		return "", fmt.Errorf("read %s schema version: %w", name, err)
	}
	if version != v3.SchemaVersion300 {
		return "", fmt.Errorf("%s: unsupported schema_version (supported: %s)", name, v3.SchemaVersion300)
	}
	return version, nil
}

func matchDispatchTargets(invocations []v3.Invocation, locked []string) error {
	actual := make(map[string]bool, len(locked))
	for _, hostname := range locked {
		if strings.TrimSpace(hostname) == "" || actual[hostname] {
			return fmt.Errorf("locked nodes contain an empty or duplicate hostname")
		}
		actual[hostname] = true
	}
	requested := make(map[string]bool, len(locked))
	invocationIDs := make(map[string]bool, len(invocations))
	for _, invocation := range invocations {
		if invocation.InvocationID == "" || invocationIDs[invocation.InvocationID] {
			return fmt.Errorf("dispatch contains an empty or duplicate invocation_id")
		}
		invocationIDs[invocation.InvocationID] = true
		seen := make(map[string]bool, len(invocation.Targets))
		for _, target := range invocation.Targets {
			if target.TargetType != v3.TargetTypeNode {
				return fmt.Errorf("dispatch execution only supports NODE targets")
			}
			var hostname string
			hostnameCount := 0
			for _, identifier := range target.TargetIdentifiers {
				if identifier.TargetIDType == v3.TargetIDTypeHostname {
					hostname = identifier.TargetID
					hostnameCount++
				}
			}
			if hostnameCount != 1 || strings.TrimSpace(hostname) == "" {
				return fmt.Errorf("each dispatch NODE target requires exactly one non-empty HOSTNAME identifier")
			}
			if seen[hostname] {
				return fmt.Errorf("dispatch invocation repeats a hostname target")
			}
			seen[hostname], requested[hostname] = true, true
		}
	}
	if len(requested) == 0 || !maps.Equal(requested, actual) {
		return fmt.Errorf("dispatch targets do not match locked nodes (requested %d distinct hostnames, locked %d)", len(requested), len(actual))
	}
	return nil
}

func (a *dispatchDocumentActivities) prepareDispatchRecord(ctx context.Context, args prepareDispatchRecordArgs) (*preparedDispatchRecord, error) {
	if contextErr := ctx.Err(); contextErr != nil {
		return nil, contextErr
	}
	if !sharedresultstore.ValidDocumentID(args.Dispatch.CorrelationID) {
		return nil, invalidDispatchPublication(fmt.Errorf("validated dispatch requires a correlation_id"))
	}
	if args.ResultRecord == nil {
		return nil, invalidDispatchPublication(fmt.Errorf("dispatch validator returned no result_record file"))
	}
	data, err := readDispatchDocument(ctx, args.ResultRecord, "result_record")
	if err != nil {
		if errors.Is(err, errDispatchDocumentTooLarge) {
			return nil, invalidDispatchPublication(err)
		}
		return nil, err
	}
	var record map[string]json.RawMessage
	if decodeErr := json.Unmarshal(data, &record); decodeErr != nil || record == nil {
		return nil, invalidDispatchPublication(fmt.Errorf("result_record must be a JSON object"))
	}
	if _, versionErr := dispatchDocumentVersion(record, "result_record"); versionErr != nil {
		return nil, invalidDispatchPublication(versionErr)
	}
	recordID, err := dispatchDocumentID(record, "record_id")
	if err != nil {
		return nil, invalidDispatchPublication(fmt.Errorf("result_record: %w", err))
	}
	recordCorrelation, err := dispatchDocumentID(record, "correlation_id")
	if err != nil {
		return nil, invalidDispatchPublication(fmt.Errorf("result_record: %w", err))
	}
	if recordCorrelation != args.Dispatch.CorrelationID {
		return nil, invalidDispatchPublication(fmt.Errorf("result_record correlation_id does not match dispatch"))
	}
	recordHash, err := sharedresultstore.DocumentHash(data)
	if err != nil {
		return nil, invalidDispatchPublication(fmt.Errorf("hash result_record: %w", err))
	}
	return &preparedDispatchRecord{
		Record:         args.ResultRecord,
		RecordIdentity: sharedresultstore.DocumentIdentity{ID: recordID, ContentHash: recordHash},
	}, nil
}

func invalidDispatchPublication(err error) error {
	// An invalid immutable document will not heal on retry, and errors enter history too.
	return temporal.NewNonRetryableApplicationError(fmt.Sprintf("%.1024s", err.Error()), "InvalidDispatchPublication", nil)
}

func dispatchDocumentID(doc map[string]json.RawMessage, name string) (string, error) {
	var value string
	if err := json.Unmarshal(doc[name], &value); err != nil || !sharedresultstore.ValidDocumentID(value) {
		return "", fmt.Errorf("%s must be a non-empty string of at most 256 bytes without NUL", name)
	}
	return value, nil
}

func readDispatchDocument(ctx context.Context, file *scriptrt.File, name string) ([]byte, error) {
	if file == nil {
		return nil, invalidDispatchPublication(fmt.Errorf("missing %s file reference", name))
	}
	if file.Size > dispatchMaxDocumentBytes {
		return nil, fmt.Errorf("%s exceeds %d bytes: %w", name, dispatchMaxDocumentBytes, errDispatchDocumentTooLarge)
	}
	reader, err := file.Open(ctx)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", name, err)
	}
	data, readErr := io.ReadAll(io.LimitReader(dispatchContextReader{ctx: ctx, reader: reader}, dispatchMaxDocumentBytes+1))
	closeErr := reader.Close()
	if readErr != nil {
		return nil, fmt.Errorf("read %s: %w", name, readErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("close %s: %w", name, closeErr)
	}
	if len(data) > dispatchMaxDocumentBytes {
		return nil, fmt.Errorf("%s exceeds %d bytes: %w", name, dispatchMaxDocumentBytes, errDispatchDocumentTooLarge)
	}
	return data, nil
}

type dispatchContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r dispatchContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
