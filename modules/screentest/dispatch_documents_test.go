// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/sharedresultstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	v3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

func testDispatchDocument(t *testing.T, change func(*v3.TestInvocationMessage)) string {
	t.Helper()
	message := v3.TestInvocationMessage{
		SchemaVersion: v3.SchemaVersion300,
		MessageID:     "message-1",
		CorrelationID: "correlation-1",
		Kind:          v3.DispatchKindTestInvocation,
		Sender:        "example/orchestrator",
		SentAt:        "2026-10-20T12:00:00Z",
		TestInvocation: v3.TestInvocationBody{Invocations: []v3.Invocation{{
			InvocationID:   "invocation-1",
			TestEntryPoint: v3.TestEntryPoint{Reference: "example-test:smoke", TestType: "EXAMPLE"},
			Targets: []v3.Target{{TargetType: v3.TargetTypeNode, TargetIdentifiers: []v3.TargetIdentifier{
				{TargetID: "node-1", TargetIDType: v3.TargetIDTypeHostname},
				{TargetID: "registry-1", TargetIDType: v3.TargetIDTypeRegistryID},
			}}},
		}}},
	}
	if change != nil {
		change(&message)
	}
	data, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func dispatchValidationTestArgs(nodes []string) validateDispatchContractArgs {
	return validateDispatchContractArgs{RunID: "dispatch-run", Nodes: nodes}
}

func dispatchValidationTestActivities(contract string) *dispatchDocumentActivities {
	return &dispatchDocumentActivities{getRun: func(_ context.Context, runID string) (*ScreenTestRun, error) {
		if runID != "dispatch-run" {
			return nil, fmt.Errorf("unexpected dispatch run ID %q", runID)
		}
		return &ScreenTestRun{LaunchArgs: map[string]any{sharedresultstore.DispatchContractLaunchArg: contract}}, nil
	}}
}

func TestValidateDispatchContractRequiresStoredContract(t *testing.T) {
	contract := testDispatchDocument(t, nil)
	for _, test := range []struct {
		name      string
		change    func(*validateDispatchContractArgs, *ScreenTestRun)
		readErr   error
		want      string
		retryable bool
	}{
		{name: "missing run ID", change: func(args *validateDispatchContractArgs, _ *ScreenTestRun) { args.RunID = "" }, want: "requires a screentest run ID"},
		{name: "missing stored argument", change: func(_ *validateDispatchContractArgs, run *ScreenTestRun) { run.LaunchArgs = nil }, want: "requires a string dispatch_contract"},
		{name: "wrong stored argument type", change: func(_ *validateDispatchContractArgs, run *ScreenTestRun) {
			run.LaunchArgs[sharedresultstore.DispatchContractLaunchArg] = 97
		}, want: "requires a string dispatch_contract"},
		{name: "database unavailable", readErr: errors.New("database unavailable"), want: "read dispatch run", retryable: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := dispatchValidationTestArgs([]string{"node-1"})
			run := &ScreenTestRun{LaunchArgs: map[string]any{sharedresultstore.DispatchContractLaunchArg: contract}}
			if test.change != nil {
				test.change(&args, run)
			}
			reads := 0
			activities := &dispatchDocumentActivities{getRun: func(_ context.Context, runID string) (*ScreenTestRun, error) {
				reads++
				if runID != "dispatch-run" {
					t.Fatalf("read run %q, want dispatch-run", runID)
				}
				return run, test.readErr
			}}
			validated, err := activities.validateDispatchContract(t.Context(), args)
			if err == nil || !strings.Contains(err.Error(), test.want) || validated != nil {
				t.Fatalf("validation = %+v, %v, want %q", validated, err, test.want)
			}
			var applicationErr *temporal.ApplicationError
			nonRetryable := errors.As(err, &applicationErr) && applicationErr.NonRetryable()
			if nonRetryable == test.retryable {
				t.Fatalf("non-retryable = %t, want %t", nonRetryable, !test.retryable)
			}
			if args.RunID == "" && reads != 0 {
				t.Fatal("missing run ID caused a database read")
			}
		})
	}
}

func TestValidateDispatchContractLoadsTenantScopedRun(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	contractA := testDispatchDocument(t, nil)
	contractB := strings.Replace(contractA, "correlation-1", "correlation-2", 1)
	ctxA, ctxB := ctxForTenant(t, uuid.New()), ctxForTenant(t, uuid.New())
	for _, run := range []struct {
		ctx      context.Context
		contract string
	}{{ctxA, contractA}, {ctxB, contractB}} {
		if err := Insert(run.ctx, db, &ScreenTestRun{
			RunID: "dispatch-run", WorkflowID: "dispatch-workflow",
			NodeSelection: &NodeSelectionConfig{ExplicitNodes: []string{"node-1"}},
			LaunchArgs:    map[string]any{sharedresultstore.DispatchContractLaunchArg: run.contract},
		}); err != nil {
			t.Fatal(err)
		}
	}
	activities := &dispatchDocumentActivities{getRun: func(ctx context.Context, runID string) (*ScreenTestRun, error) {
		return GetScreenTestRun(ctx, db, runID)
	}}
	for _, test := range []struct {
		ctx         context.Context
		correlation string
	}{{ctxA, "correlation-1"}, {ctxB, "correlation-2"}} {
		validated, err := activities.validateDispatchContract(test.ctx, dispatchValidationTestArgs([]string{"node-1"}))
		if err != nil || validated == nil || validated.CorrelationID != test.correlation {
			t.Fatalf("tenant validation = %+v, %v, want %q", validated, err, test.correlation)
		}
	}
}

func TestValidateDispatchContractTargetsAndSchema(t *testing.T) {
	valid := testDispatchDocument(t, nil)
	tests := []struct {
		name      string
		contract  string
		nodes     []string
		wantError string
	}{
		{name: "hostname and registry ID", contract: valid, nodes: []string{"node-1"}},
		{name: "empty contract", wantError: "decode dispatch contract JSON"},
		{name: "non-JSON contract", contract: "[invocation]\n", wantError: "decode dispatch contract JSON"},
		{name: "old version", contract: `{"schema_version":"2.1.0"}`, wantError: "unsupported schema_version"},
		{name: "missing version", contract: `{"kind":"TEST_INVOCATION"}`, wantError: "read dispatch contract schema version"},
		{name: "wrong version type", contract: `{"schema_version":3}`, wantError: "read dispatch contract schema version"},
		{name: "version key is case sensitive", contract: strings.Replace(valid, "schema_version", "SCHEMA_VERSION", 1), wantError: "read dispatch contract schema version"},
		{name: "oversized contract", contract: strings.Repeat(" ", dispatchMaxDocumentBytes+1), wantError: "exceeds"},
		{name: "unknown 3.x version", contract: strings.Replace(valid, "3.0.0", "3.9.0", 1), nodes: []string{"node-1"}, wantError: "unsupported schema_version"},
		{name: "missing target", contract: valid, nodes: []string{"node-1", "node-2"}, wantError: "do not match locked nodes"},
		{name: "wrong target", contract: valid, nodes: []string{"node-2"}, wantError: "do not match locked nodes"},
		{name: "no locked nodes", contract: valid, wantError: "do not match locked nodes"},
		{name: "duplicate locked nodes", contract: valid, nodes: []string{"node-1", "node-1"}, wantError: "duplicate hostname"},
		{name: "schema violation", contract: strings.Replace(valid, `"sender":"example/orchestrator",`, "", 1), nodes: []string{"node-1"}, wantError: "schema validation"},
		{name: "duplicate JSON key", contract: strings.Replace(valid, `"message_id":"message-1"`, `"message_id":"message-1","message_id":"message-2"`, 1), wantError: "validate dispatch JSON"},
		{name: "unsupported dispatch kind", contract: strings.Replace(valid, "TEST_INVOCATION", "TEST_STATUS", 1), wantError: "requires kind TEST_INVOCATION"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file, err := dispatchValidationTestActivities(tt.contract).validateDispatchContract(t.Context(), dispatchValidationTestArgs(tt.nodes))
			if tt.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("validateDispatchContract() = %v; want %q", err, tt.wantError)
				}
				if file != nil {
					t.Fatalf("invalid dispatch returned validation metadata: %+v", file)
				}
				return
			}
			if err != nil || file == nil || file.CorrelationID != "correlation-1" {
				t.Fatalf("validateDispatchContract() = %v, %v", file, err)
			}
		})
	}
}

func TestValidateDispatchContractFramework(t *testing.T) {
	for _, test := range []struct {
		name     string
		expected string
		declared string
		wantErr  bool
	}{
		{name: "optional field omitted", expected: "sample-framework"},
		{name: "validator accepts any framework", declared: "sample-framework"},
		{name: "matching name", expected: "sample-framework", declared: "sample-framework"},
		{name: "mismatched name", expected: "sample-framework", declared: "other-framework", wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			contract := testDispatchDocument(t, func(message *v3.TestInvocationMessage) {
				if test.declared != "" {
					message.Framework = &v3.Framework{Name: test.declared}
				}
			})
			args := dispatchValidationTestArgs([]string{"node-1"})
			args.ExpectedFramework = test.expected
			_, err := dispatchValidationTestActivities(contract).validateDispatchContract(t.Context(), args)
			if test.wantErr {
				if err == nil || !strings.Contains(err.Error(), "must match the validator framework") {
					t.Fatalf("framework mismatch error = %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestValidateDispatchContractRejectsAmbiguousTargets(t *testing.T) {
	tests := []struct {
		name   string
		change func(*v3.TestInvocationMessage)
		want   string
	}{
		{name: "no hostname", change: func(m *v3.TestInvocationMessage) {
			m.TestInvocation.Invocations[0].Targets[0].TargetIdentifiers = []v3.TargetIdentifier{{TargetID: "registry-1", TargetIDType: v3.TargetIDTypeRegistryID}}
		}, want: "exactly one non-empty HOSTNAME"},
		{name: "two hostname identifiers", change: func(m *v3.TestInvocationMessage) {
			target := &m.TestInvocation.Invocations[0].Targets[0]
			target.TargetIdentifiers = append(target.TargetIdentifiers, v3.TargetIdentifier{TargetID: "node-2", TargetIDType: v3.TargetIDTypeHostname})
		}, want: "exactly one non-empty HOSTNAME"},
		{name: "duplicate target", change: func(m *v3.TestInvocationMessage) {
			invocation := &m.TestInvocation.Invocations[0]
			invocation.Targets = append(invocation.Targets, invocation.Targets[0])
		}, want: "repeats a hostname"},
		{name: "non node target", change: func(m *v3.TestInvocationMessage) {
			m.TestInvocation.Invocations[0].Targets[0].TargetType = "RACK"
		}, want: "only supports NODE"},
		{name: "duplicate invocation", change: func(m *v3.TestInvocationMessage) {
			m.TestInvocation.Invocations = append(m.TestInvocation.Invocations, m.TestInvocation.Invocations[0])
		}, want: "duplicate invocation_id"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			contract := testDispatchDocument(t, tt.change)
			_, err := dispatchValidationTestActivities(contract).validateDispatchContract(t.Context(), dispatchValidationTestArgs([]string{"node-1"}))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("validateDispatchContract() = %v; want %q", err, tt.want)
			}
		})
	}
}

func TestValidateDispatchContractMatchesUnionAcrossInvocations(t *testing.T) {
	contract := testDispatchDocument(t, func(m *v3.TestInvocationMessage) {
		second := m.TestInvocation.Invocations[0]
		second.InvocationID = "invocation-2"
		second.Targets = []v3.Target{{TargetType: v3.TargetTypeNode, TargetIdentifiers: []v3.TargetIdentifier{{TargetID: "node-2", TargetIDType: v3.TargetIDTypeHostname}}}}
		m.TestInvocation.Invocations = append(m.TestInvocation.Invocations, second)
	})
	if _, err := dispatchValidationTestActivities(contract).validateDispatchContract(t.Context(), dispatchValidationTestArgs([]string{"node-2", "node-1"})); err != nil {
		t.Fatalf("validateDispatchContract() = %v", err)
	}
}

func TestValidateAndPublishDispatchMatchesExactTargetFields(t *testing.T) {
	valid := testDispatchDocument(t, nil)
	var message v3.TestInvocationMessage
	if err := json.Unmarshal([]byte(valid), &message); err != nil {
		t.Fatal(err)
	}
	invocation := message.TestInvocation.Invocations[0]
	target := invocation.Targets[0]
	unlocked := strings.Replace(valid, `"target_id":"node-1"`, `"target_id":"unlocked-node"`, 1)
	for _, test := range []struct {
		field string
		value any
	}{
		{field: "test_invocation", value: message.TestInvocation},
		{field: "invocations", value: message.TestInvocation.Invocations},
		{field: "targets", value: invocation.Targets},
		{field: "target_identifiers", value: target.TargetIdentifiers},
		{field: "target_id", value: "node-1"},
	} {
		t.Run(test.field, func(t *testing.T) {
			value, err := json.Marshal(test.value)
			if err != nil {
				t.Fatal(err)
			}
			original := fmt.Sprintf("%q:%s", test.field, strings.Replace(string(value), `"node-1"`, `"unlocked-node"`, 1))
			shadow := original + fmt.Sprintf(",%q:%s", strings.ToUpper(test.field), value)
			contract := strings.Replace(unlocked, original, shadow, 1)
			if contract == unlocked {
				t.Fatal("fixture did not add the differently cased field")
			}
			if _, err := decodeDispatchContract(contract); err != nil {
				t.Fatalf("extension field must remain schema-valid: %v", err)
			}
			activities := dispatchValidationTestActivities(contract)
			if _, err := activities.validateDispatchContract(t.Context(), dispatchValidationTestArgs([]string{"node-1"})); err == nil || !strings.Contains(err.Error(), "do not match locked nodes") {
				t.Fatalf("target check = %v, want lowercase target_id to fail the node lock check", err)
			}
			if _, err := activities.validateDispatchContract(t.Context(), dispatchValidationTestArgs([]string{"unlocked-node"})); err != nil {
				t.Fatalf("matching exact target_id failed: %v", err)
			}
		})
	}
}

type dispatchDocumentTestSource struct {
	data   string
	closed int
	err    error
}

func (s *dispatchDocumentTestSource) OpenFile(context.Context, string, string) (io.ReadCloser, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &dispatchDocumentTestReader{Reader: strings.NewReader(s.data), source: s}, nil
}

type dispatchDocumentTestReader struct {
	*strings.Reader
	source *dispatchDocumentTestSource
}

func (r *dispatchDocumentTestReader) Close() error {
	r.source.closed++
	return nil
}

func dispatchDocumentTestContext(t *testing.T, source *dispatchDocumentTestSource) context.Context {
	t.Helper()
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("records", source)
	return scriptrt.WithFileSourceRegistry(t.Context(), registry)
}

func testValidatedDispatch() validatedDispatch {
	return validatedDispatch{CorrelationID: "correlation-1"}
}

const testDispatchRecord = `{"schema_version":"3.0.0","record_id":"record-1","correlation_id":"correlation-1","extra":"__body_sentinel__"}`

func TestPrepareDispatchRecordReturnsOriginalReferencesWithoutWriting(t *testing.T) {
	source := &dispatchDocumentTestSource{data: testDispatchRecord}
	activities := &dispatchDocumentActivities{}
	args := prepareDispatchRecordArgs{Dispatch: testValidatedDispatch(), ResultRecord: scriptrt.NewFile("record.json", "records", "results/run-1.json")}
	ctx := dispatchDocumentTestContext(t, source)
	first, err := activities.prepareDispatchRecord(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	again, err := activities.prepareDispatchRecord(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, again) {
		t.Fatalf("preparation changed references: first %+v; again %+v", first, again)
	}
	if first.Record != args.ResultRecord {
		t.Error("preparation changed a document reference")
	}
	if first.RecordIdentity.ID != "record-1" || !sharedresultstore.ValidContentHash(first.RecordIdentity.ContentHash) {
		t.Errorf("unexpected document identities: %+v", first)
	}
	for _, value := range []any{args, first} {
		metadata, marshalErr := json.Marshal(value)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		if strings.Contains(string(metadata), "__body_sentinel__") || strings.Contains(string(metadata), "example-test:smoke") {
			t.Error("document bytes entered preparation input or result metadata")
		}
	}
	if source.closed != 2 {
		t.Errorf("closed result readers %d times, want 2", source.closed)
	}
}

func TestPrepareDispatchRecordRejectsBadRecord(t *testing.T) {
	tests := []struct {
		name string
		data string
		want string
	}{
		{name: "malformed", data: "not JSON", want: "JSON object"},
		{name: "null", data: "null", want: "JSON object"},
		{name: "old version", data: strings.Replace(testDispatchRecord, "3.0.0", "2.1.0", 1), want: "unsupported schema_version"},
		{name: "unknown 3.x version", data: strings.Replace(testDispatchRecord, "3.0.0", "3.9.0", 1), want: "unsupported schema_version"},
		{name: "missing version", data: `{"record_id":"record-1","correlation_id":"correlation-1"}`, want: "read result_record schema version"},
		{name: "wrong version type", data: strings.Replace(testDispatchRecord, `"3.0.0"`, "3", 1), want: "read result_record schema version"},
		{name: "missing ID", data: `{"schema_version":"3.0.0","correlation_id":"correlation-1"}`, want: "record_id"},
		{name: "invalid ID", data: strings.Replace(testDispatchRecord, "record-1", `record\u0000`, 1), want: "record_id"},
		{name: "wrong correlation", data: strings.Replace(testDispatchRecord, "correlation-1", "correlation-2", 1), want: "does not match dispatch"},
		{name: "duplicate key", data: strings.Replace(testDispatchRecord, `"record_id":"record-1"`, `"record_id":"record-1","record_id":"record-2"`, 1), want: "hash result_record"},
		{name: "nonfinite number", data: strings.Replace(testDispatchRecord, `"__body_sentinel__"`, "1e10000", 1), want: "hash result_record"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			source := &dispatchDocumentTestSource{data: tt.data}
			_, err := (&dispatchDocumentActivities{}).prepareDispatchRecord(dispatchDocumentTestContext(t, source), prepareDispatchRecordArgs{Dispatch: testValidatedDispatch(), ResultRecord: scriptrt.NewFile("record.json", "records", "record-1")})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("prepareDispatchRecord() = %v; want %q", err, tt.want)
			}
			var applicationErr *temporal.ApplicationError
			if !errors.As(err, &applicationErr) || !applicationErr.NonRetryable() || applicationErr.Type() != "InvalidDispatchPublication" {
				t.Errorf("invalid immutable record must not retry: %v", err)
			}
			if source.closed != 1 {
				t.Errorf("bad record closed %d readers, want 1", source.closed)
			}
		})
	}
}

func TestPrepareDispatchRecordRequiresReadableRecordReference(t *testing.T) {
	for _, tt := range []struct {
		name   string
		file   *scriptrt.File
		source *dispatchDocumentTestSource
		want   string
	}{
		{name: "missing reference", source: &dispatchDocumentTestSource{}, want: "returned no result_record"},
		{name: "unknown source", file: scriptrt.NewFile("record.json", "unknown", "record-1"), source: &dispatchDocumentTestSource{}, want: "open result_record"},
		{name: "storage read failure", file: scriptrt.NewFile("record.json", "records", "record-1"), source: &dispatchDocumentTestSource{err: errors.New("record unavailable")}, want: "record unavailable"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := (&dispatchDocumentActivities{}).prepareDispatchRecord(dispatchDocumentTestContext(t, tt.source), prepareDispatchRecordArgs{Dispatch: testValidatedDispatch(), ResultRecord: tt.file})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("prepareDispatchRecord() = %v; want %q", err, tt.want)
			}
		})
	}
}

func TestDocumentHashMatchesCanonicalJSON(t *testing.T) {
	first, err := sharedresultstore.DocumentHash([]byte(`{"z":1.0,"a":false}`))
	if err != nil {
		t.Fatal(err)
	}
	second, err := sharedresultstore.DocumentHash([]byte("{\n\"a\":false,\"z\":1}"))
	if err != nil {
		t.Fatal(err)
	}
	if first != second || first != "sha256:3cbc8ef3c50c327a0937768ad6dafc1f573a8ce2c9bdeeacc36d9b53d7601cea" {
		t.Errorf("canonical hashes = %q and %q", first, second)
	}
}

func TestDispatchDocumentActivitiesRespectCancellationAndBounds(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	activities := &dispatchDocumentActivities{}
	if _, err := activities.validateDispatchContract(ctx, dispatchValidationTestArgs(nil)); !errors.Is(err, context.Canceled) {
		t.Errorf("validate canceled contract: %v", err)
	}
	if _, err := activities.prepareDispatchRecord(ctx, prepareDispatchRecordArgs{}); !errors.Is(err, context.Canceled) {
		t.Errorf("prepare canceled documents: %v", err)
	}
	source := &dispatchDocumentTestSource{data: strings.Repeat(" ", dispatchMaxDocumentBytes+1)}
	_, err := readDispatchDocument(dispatchDocumentTestContext(t, source), scriptrt.NewFile("record.json", "records", "oversize"), "result_record")
	if err == nil || !strings.Contains(err.Error(), "exceeds") || source.closed != 1 {
		t.Errorf("read oversized record: %v, closes %d", err, source.closed)
	}
}
