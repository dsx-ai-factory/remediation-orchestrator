// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package v3 provides Go types for the 3.0.0 test decision record and dispatch
// contracts.
//
// 3.0.0 is a rewrite rather than an increment on 2.x, and the shape reflects its
// organising idea: evidence and conclusions stay apart. A Result records what it
// measured (Metrics) over which units (Targets); a Verdict separately records what came
// of judging that, on two axes — Status is whether the test met its bar, ExecutionState
// is whether the infrastructure ran at all. Neither is inferred from the other.
//
// Metrics describe the set a Result ran over, never one member of it. A framework with
// something to say about one unit gives that unit a Result of its own.
//
// Pointer and omitempty usage is deliberate. The contract distinguishes "absent" from
// "zero" in places where it matters: a Result with no Verdict is still running, which is
// not the same as one that ran and concluded nothing; a Verdict with no Status means
// nothing was evaluated, which is not the same as a failure; and a Criterion's Limit of 0
// is a real threshold. Fields the contract carries but never interprets (Extension,
// FrameworkConfig, FrameworkOptions) stay json.RawMessage so they round-trip untouched.
//
// The package also types the 3.0.0 fitness policy and fitness decision record, which
// read test decision records to decide whether a subject is fit for a purpose.
//
// The package name is version-agnostic so a later 3.x could reuse it; the import path
// carries the version.
package v3

import (
	"encoding/json"
	"time"
)

// Schema version, and the closed vocabularies the contract defines.
const (
	SchemaVersion300 = "3.0.0"

	// DispatchKindTestInvocation commissions tests; other dispatch kinds carry
	// different bodies and are not represented by TestInvocationMessage.
	DispatchKindTestInvocation = "TEST_INVOCATION"

	// Verdict.Status — did the test meet its bar. Absent when nothing was evaluated.
	StatusPass = "PASS"
	StatusFail = "FAIL"

	// Verdict.ExecutionState — did the infrastructure run at all. Anything other than
	// COMPLETED means nothing was measured, so Status is absent.
	ExecutionStateCompleted = "COMPLETED"
	ExecutionStateErrored   = "ERRORED"
	ExecutionStateSkipped   = "SKIPPED"
	ExecutionStateCancelled = "CANCELLED"

	// Evaluation.Outcome — what one criterion concluded, which is its own and not the
	// result's: a failing test can hold criteria that individually held.
	OutcomePass = "PASS"
	OutcomeFail = "FAIL"

	// Criterion.Level — how much a failure matters. Absent means BLOCKING.
	LevelBlocking = "BLOCKING"
	LevelWarning  = "WARNING"
	LevelInfo     = "INFO"

	// Target.TargetType — not fixed to nodes, because a framework may measure a single
	// GPU, a DPU, a link, an NVLink domain, or a whole fabric.
	TargetTypeNode    = "NODE"
	TargetTypeGPU     = "GPU"
	TargetTypeDPU     = "DPU"
	TargetTypeLink    = "LINK"
	TargetTypeRack    = "RACK"
	TargetTypeDomain  = "DOMAIN"
	TargetTypeCluster = "CLUSTER"
	TargetTypeSite    = "SITE"
	TargetTypeFabric  = "FABRIC"
	TargetTypeOther   = "OTHER"

	// TargetIdentifier.TargetIDType — the namespace a TargetID belongs to, because one
	// unit goes by several names and a consumer keys on the ones it can resolve.
	TargetIDTypeHostname     = "HOSTNAME"
	TargetIDTypeSerialNumber = "SERIAL_NUMBER"
	TargetIDTypeAssetTag     = "ASSET_TAG"
	TargetIDTypeRegistryID   = "REGISTRY_ID"
	TargetIDTypeUUID         = "UUID"
	TargetIDTypeFWClass      = "FW_CLASS"
	TargetIDTypeMACAddress   = "MAC_ADDRESS"
	TargetIDTypeIPAddress    = "IP_ADDRESS"
	TargetIDTypePCIBusID     = "PCI_BUS_ID"
	TargetIDTypeInstanceID   = "INSTANCE_ID"
	TargetIDTypeName         = "NAME"
	TargetIDTypeOther        = "OTHER"

	// FirmwareEntry.Component — closed so consumers can group units by component.
	// GPU firmware components, NIC, DPU, NVSWITCH and NVME must name their instance, because a node
	// carries several of each.
	FirmwareComponentBIOS          = "BIOS"
	FirmwareComponentBMC           = "BMC"
	FirmwareComponentCPLD          = "CPLD"
	FirmwareComponentGPUVBIOS      = "GPU_VBIOS"
	FirmwareComponentGPUGSP        = "GPU_GSP"
	FirmwareComponentGPUInfoROMIMG = "GPU_INFOROM_IMG"
	FirmwareComponentGPUInfoROMOEM = "GPU_INFOROM_OEM"
	FirmwareComponentGPUInfoROMECC = "GPU_INFOROM_ECC"
	FirmwareComponentGPUInfoROMPWR = "GPU_INFOROM_PWR"
	FirmwareComponentNIC           = "NIC"
	FirmwareComponentDPU           = "DPU"
	FirmwareComponentNVSwitch      = "NVSWITCH"
	FirmwareComponentNVMe          = "NVME"
	FirmwareComponentOther         = "OTHER"
)

// Comparison operators a Criterion may apply. GE/LE/GT/LT/EQ/NE read Limit; IN/OUT read
// Min and Max.
const (
	OperationGE = "GE"
	OperationLE = "LE"
	OperationGT = "GT"
	OperationLT = "LT"
	OperationEQ = "EQ"
	OperationNE = "NE"
	OperationIN = "IN"
	OperationOU = "OUT"
)

// TestInvocationMessage is the TEST_INVOCATION branch of the dispatch contract.
// Producers and readers share these types so requests and their result records
// use the same definitions for tests, targets and criteria.
type TestInvocationMessage struct {
	Metadata       *Metadata          `json:"metadata,omitempty"`
	SchemaVersion  string             `json:"schema_version"`
	MessageID      string             `json:"message_id"`
	CorrelationID  string             `json:"correlation_id"`
	Framework      *Framework         `json:"framework,omitempty"`
	Kind           string             `json:"kind"`
	Sender         string             `json:"sender"`
	SentAt         string             `json:"sent_at"`
	TestInvocation TestInvocationBody `json:"test_invocation"`
}

// TestInvocationBody commissions one or more tests. Capture and framework
// configuration belong to the run, while each Invocation has its own targets.
type TestInvocationBody struct {
	Invocations     []Invocation    `json:"invocations"`
	Capture         *Capture        `json:"capture,omitempty"`
	FrameworkConfig json.RawMessage `json:"framework_config,omitempty"`
}

// Invocation identifies one requested test so returned records can be matched
// even when the same reference runs multiple times under different criteria.
// Dispatch criteria name a metric; Metric and ResolvedFrom are response-only.
type Invocation struct {
	InvocationID     string          `json:"invocation_id"`
	TestEntryPoint   TestEntryPoint  `json:"test_entry_point"`
	Targets          []Target        `json:"targets"`
	Criteria         []Criterion     `json:"criteria,omitempty"`
	FrameworkOptions json.RawMessage `json:"framework_options,omitempty"`
}

// Capture overrides a framework's own artifact destination or delivery policy.
// OutputSink is required when Capture is present; absent Delivery leaves the
// choice to the framework.
type Capture struct {
	OutputSink string `json:"output_sink"`
	Delivery   string `json:"delivery,omitempty"`
}

// RawResult is the root of a 3.0.0 document: identity and execution context carrying the
// results. Most of it has no home in the current screentest tables and is preserved here
// so the parser drops it deliberately rather than by omission.
type RawResult struct {
	Metadata      *Metadata `json:"metadata,omitempty"`
	SchemaVersion string    `json:"schema_version"`
	RecordID      string    `json:"record_id"`
	// CorrelationID threads a commissioned run across layers — minted by the
	// orchestration layer, echoed here unchanged. Required by the contract.
	CorrelationID string    `json:"correlation_id"`
	Framework     Framework `json:"framework"`
	StartedAt     string    `json:"started_at"`

	RunID          string   `json:"run_id,omitempty"`
	ParentRunID    string   `json:"parent_run_id,omitempty"`
	RetryRecordIDs []string `json:"retry_record_ids,omitempty"`
	ContentHash    string   `json:"content_hash,omitempty"`
	EndedAt        string   `json:"ended_at,omitempty"`
	Environment    string   `json:"environment,omitempty"`
	Hardware       string   `json:"hardware,omitempty"`
	Topology       string   `json:"topology,omitempty"`

	Location  *Location  `json:"location,omitempty"`
	Execution *Execution `json:"execution,omitempty"`

	TestDefinition *TestDefinition `json:"test_definition,omitempty"`

	Results   []Result   `json:"results"`
	Artifacts []Artifact `json:"artifacts,omitempty"`

	// OutputLocation is the root the framework put its output under. It may hold files
	// beyond the listed Artifacts, and it carries no credentials.
	OutputLocation string `json:"output_location,omitempty"`

	// Opaque by contract: carried, never interpreted.
	FrameworkConfig json.RawMessage `json:"framework_config,omitempty"`
	Extension       json.RawMessage `json:"extension,omitempty"`
}

// Framework is the producer of the record, and Version is the version that ran.
// Load-bearing: it is the provenance of every conclusion in the record, and it names the
// capability schema the opaque payloads validate against. A dispatch may name the
// framework it expects, by name only; a record says what actually ran, version included.
type Framework struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// Location is where the tested hardware physically sits. Unrelated to an Artifact's
// LocationURI, which is a storage address.
type Location struct {
	Site             string `json:"site,omitempty"`
	Region           string `json:"region,omitempty"`
	Datacenter       string `json:"datacenter,omitempty"`
	AvailabilityZone string `json:"availability_zone,omitempty"`
	Pool             *Pool  `json:"pool,omitempty"`
}

// Pool is the named group of machines the tests were scheduled onto: a Slurm cluster, or a
// Kubernetes node pool named <cluster>/<node pool>.
type Pool struct {
	Type string `json:"type"`
	Name string `json:"name"`
}

// Execution is where the framework itself ran — deliberately distinct from a Result's
// Targets, since the machine driving a test is usually not under test.
type Execution struct {
	Host   string `json:"host,omitempty"`
	Method string `json:"method,omitempty"`
}

// TestDefinition is what was asked for, as distinct from what ran.
type TestDefinition struct {
	Reference string `json:"reference,omitempty"`
	Version   string `json:"version,omitempty"`
	TestName  string `json:"test_name,omitempty"`
}

// Result is what a single test measured, over which units, and what was concluded. Pass
// or fail lives only in the Verdict — a reader never infers it from the metrics. Its
// Metrics belong to its Targets as a set, so a statement about one unit is a Result
// whose Targets are that unit alone.
type Result struct {
	// ResultID is unique within its record, nested results included, so a result is
	// cited as its record's RecordID and this.
	ResultID   string   `json:"result_id"`
	TestName   string   `json:"test_name"`
	Targets    []Target `json:"targets"`
	Metrics    []Metric `json:"metrics"`
	IsComplete bool     `json:"is_complete"`
	Verdict    *Verdict `json:"verdict,omitempty"`

	// TestEntryPoint is what was actually invoked, and carries the test category.
	// Optional, but both its fields are required when present.
	TestEntryPoint *TestEntryPoint `json:"test_entry_point,omitempty"`

	// StartedAt and EndedAt bound this one test, not the record. EndedAt is absent while
	// the test is still in flight.
	StartedAt string `json:"started_at,omitempty"`
	EndedAt   string `json:"ended_at,omitempty"`

	TestCase     string   `json:"test_case,omitempty"`
	InvocationID string   `json:"invocation_id,omitempty"`
	Tags         []string `json:"tags,omitempty"`
	Note         string   `json:"note,omitempty"`
	ArtifactIDs  []string `json:"artifact_ids,omitempty"`

	TestExecutionParameters *TestExecutionParameters `json:"test_execution_parameters,omitempty"`

	// NestedTestResults is grouping only: a parent's verdict follows from its own
	// evaluations, never from arithmetic over its children. Recursive — a bisection run
	// nests each narrowing under the group whose failure prompted it.
	NestedTestResults []Result `json:"nested_test_results,omitempty"`

	FrameworkOptions json.RawMessage `json:"framework_options,omitempty"`
	Extension        json.RawMessage `json:"extension,omitempty"`
}

// TestEntryPoint is the test as invoked, plus its category. TestType is an OPEN
// vocabulary — the categories a framework reports are its own, and a consumer needing a
// closed set folds them itself.
type TestEntryPoint struct {
	Reference string `json:"reference"`
	TestType  string `json:"test_type"`
}

// TestExecutionParameters is closed by the contract: these are the parameters consumers
// group and compare results by, so the vocabulary must not drift. Anything else a
// framework wants to record belongs in FrameworkOptions.
type TestExecutionParameters struct {
	Topology         string `json:"topology,omitempty"`
	MessageSizeBytes *int64 `json:"message_size_bytes,omitempty"`
	Iterations       *int64 `json:"iterations,omitempty"`
	Precision        string `json:"precision,omitempty"`
	TensorParallel   *int64 `json:"tensor_parallel,omitempty"`
}

// Target is one entity a test ran over. Declarative: it records that this unit took part.
// What a Result implies about a unit follows from the Targets it ran over — a Result
// naming this unit alone speaks about it, one naming it among others does not.
type Target struct {
	TargetIdentifiers      []TargetIdentifier `json:"target_identifiers"`
	TargetType             string             `json:"target_type"`
	ParentTargetIdentifier *TargetIdentifier  `json:"parent_target_identifier,omitempty"`
}

type Metadata struct {
	Snapshots []MetadataSnapshot `json:"snapshots"`
}

// MetadataSnapshot contains observations gathered together by a producer.
type MetadataSnapshot struct {
	Collector   *MetadataCollector `json:"collector,omitempty"`
	CollectedAt string             `json:"collected_at"`
	Execution   *ExecutionMetadata `json:"execution,omitempty"`
	Targets     []TargetMetadata   `json:"targets,omitempty"`
}

// MetadataCollector identifies the tool that gathered a snapshot.
type MetadataCollector struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type ExecutionMetadata struct {
	Software []SoftwareEntry `json:"software,omitempty"`
}

type SoftwareEntry struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type TargetMetadata struct {
	Target   Target          `json:"target"`
	Software []SoftwareEntry `json:"software,omitempty"`
	Firmware []FirmwareEntry `json:"firmware,omitempty"`
}

// FirmwareEntry is one firmware component of a Target and the version it runs. A nil
// ComponentIdentifier means the entry describes the Target itself.
type FirmwareEntry struct {
	Component           string            `json:"component"`
	Version             string            `json:"version"`
	ComponentIdentifier *TargetIdentifier `json:"component_identifier,omitempty"`
}

// TargetIdentifier is one name a Target goes by, typed with the namespace it belongs to.
// A framework may know a node by hostname while an inventory knows it by serial number,
// so a Target carries every name it has and a consumer matches on the one it holds.
type TargetIdentifier struct {
	TargetID     string `json:"target_id"`
	TargetIDType string `json:"target_id_type"`
}

// Metric is one measured signal. Value is always a single comparable scalar — number,
// bool or string — so a criterion never has to guess which number was meant; anything
// supporting it lives in Stats and Evidence.
//
// A signal need not be a raw measurement: a framework's own view of the unit it ran over
// is reported here too, as a value like any other, so a Criterion can read it and a
// Verdict can carry it.
type Metric struct {
	Name     string    `json:"name"`
	Value    any       `json:"value"`
	Unit     string    `json:"unit,omitempty"`
	Stats    *Stats    `json:"stats,omitempty"`
	Evidence *Evidence `json:"evidence,omitempty"`
}

// Stats are descriptive statistics for a numeric value sampled many times — how a
// consumer tells a stable measurement from a noisy one that landed in the right place.
type Stats struct {
	Count  *int64   `json:"count,omitempty"`
	Min    *float64 `json:"min,omitempty"`
	Max    *float64 `json:"max,omitempty"`
	Mean   *float64 `json:"mean,omitempty"`
	StdDev *float64 `json:"stddev,omitempty"`
	P50    *float64 `json:"p50,omitempty"`
	P95    *float64 `json:"p95,omitempty"`
	P99    *float64 `json:"p99,omitempty"`
}

// Evidence is the raw data behind a numeric value, in exactly one of three forms. Kept
// apart from Metric.Value so the number a criterion compares against is never in doubt.
type Evidence struct {
	Series      []SeriesPoint `json:"series,omitempty"`
	Buckets     []Bucket      `json:"buckets,omitempty"`
	ArtifactIDs []string      `json:"artifact_ids,omitempty"`
}

// SeriesPoint is one timestamped sample, for a signal whose shape over time matters.
type SeriesPoint struct {
	OccurredAt string   `json:"occurred_at"`
	Value      *float64 `json:"value"`
}

// Bucket is one half-open histogram interval [Ge, Lt) with a count. Lt is omitted on the
// final unbounded bucket, which is why it is a pointer.
type Bucket struct {
	Ge    *float64 `json:"ge"`
	Lt    *float64 `json:"lt,omitempty"`
	Count *int64   `json:"count"`
}

// Verdict is what came of evaluating a Result against its criteria. It is about the test
// rather than about an entity: it says a measurement over these targets held or did not,
// and a test spanning five nodes yields one verdict that cannot be divided among them.
// On a Result whose Targets are one unit, it is as close as the contract comes to a
// statement about that unit.
//
// A Verdict exists only once a run has ended, which is why ExecutionState and DecidedAt
// are always set. A Result still in flight carries no Verdict at all, so the pointer
// being nil is the in-flight signal — there is no such thing as an empty verdict.
type Verdict struct {
	// Status is absent when nothing was evaluated; ExecutionState says why.
	Status         string       `json:"status,omitempty"`
	ExecutionState string       `json:"execution_state"`
	Evaluations    []Evaluation `json:"evaluations,omitempty"`
	ReasonCode     string       `json:"reason_code,omitempty"`
	Note           string       `json:"note,omitempty"`
	DecidedAt      string       `json:"decided_at"`
	// IsRetryable is absent when the framework has no view, which is not the same as false.
	IsRetryable *bool  `json:"is_retryable,omitempty"`
	Error       *Error `json:"error,omitempty"`
}

// Evaluation is one criterion applied to one result, with what IT concluded — not the
// result's overall status, which a failing test with a passing bar would misreport.
type Evaluation struct {
	Criterion Criterion `json:"criterion"`
	Outcome   string    `json:"outcome"`
	Note      string    `json:"note,omitempty"`
}

// Criterion is one pass/fail check: a comparison, its thresholds, how much a failure
// matters, and where the rule came from. Carried in full by the evaluation it produced,
// so an evaluation can be read without resolving anything elsewhere.
//
// Exactly one of MetricName and Metric is set, and which one says which direction the
// criterion is travelling. Going down in a dispatch, naming the metric is all that can
// be done, because nothing has been measured. Coming back in a record, the criterion
// carries the measurement it read, so the rule and the number cannot come apart.
type Criterion struct {
	CriterionID string  `json:"criterion_id"`
	MetricName  string  `json:"metric_name,omitempty"`
	Metric      *Metric `json:"metric,omitempty"`
	Operation   string  `json:"operation"`

	// Limit is the single threshold for every operator except IN/OUT. Typed as any
	// because EQ/NE may compare a string or bool, not just a number.
	Limit any      `json:"limit,omitempty"`
	Min   *float64 `json:"min,omitempty"`
	Max   *float64 `json:"max,omitempty"`

	// Level absent means BLOCKING — a criterion cannot become non-gating by omission.
	Level        string `json:"level,omitempty"`
	Source       string `json:"source,omitempty"`
	Version      string `json:"version,omitempty"`
	ResolvedFrom string `json:"resolved_from,omitempty"`
}

// Error describes how execution broke — a different question from whether it ran, which
// Verdict.ExecutionState answers. An error may accompany a run that otherwise completed.
type Error struct {
	Category    string          `json:"category"`
	Message     string          `json:"message"`
	Subcategory string          `json:"subcategory,omitempty"`
	Severity    string          `json:"severity,omitempty"`
	Code        string          `json:"code,omitempty"`
	ExitCode    *int64          `json:"exit_code,omitempty"`
	IsRetryable *bool           `json:"is_retryable,omitempty"`
	Remediation string          `json:"remediation,omitempty"`
	OccurredAt  string          `json:"occurred_at,omitempty"`
	Extension   json.RawMessage `json:"extension,omitempty"`
}

// Artifact is where a linked artifact lives, described once at record level and
// referenced by ArtifactID — so a log cited by many results is described once.
type Artifact struct {
	ArtifactID   string    `json:"artifact_id"`
	Name         string    `json:"name"`
	LocationURI  string    `json:"location_uri"`
	ArtifactType string    `json:"artifact_type,omitempty"`
	MediaType    string    `json:"media_type,omitempty"`
	Encoding     string    `json:"encoding,omitempty"`
	SizeBytes    *int64    `json:"size_bytes,omitempty"`
	Checksum     *Checksum `json:"checksum,omitempty"`
	ExpiresAt    string    `json:"expires_at,omitempty"`
	AccessRoles  []string  `json:"access_roles,omitempty"`
}

// Checksum is the integrity check a consumer verifies before parsing.
type Checksum struct {
	Algorithm string `json:"algorithm"`
	Value     string `json:"value"`
}

// Fitness policy and fitness decision record: the rules applied to test decision records
// to decide whether a subject is fit for a purpose, and what applying them concluded.
const (
	// Requirement.Level absent means BLOCKING, as for a Criterion.

	// Rule.Kind — how the selected entries add up.
	RuleKindAllPass = "ALL_PASS"
	RuleKindAnyPass = "ANY_PASS"
	RuleKindAtLeast = "AT_LEAST"

	// Requirement.TargetMatch — how a result's targets relate to the unit judged.
	TargetMatchSubjectIncluded = "SUBJECT_INCLUDED"
	TargetMatchSubjectAlone    = "SUBJECT_ALONE"

	// Requirement.Select — which selected results count. Absent means LATEST.
	SelectLatest = "LATEST"
	SelectAll    = "ALL"

	// Assessment.RequirementOutcome — what the rule made of the evidence.
	RequirementOutcomeMet          = "MET"
	RequirementOutcomeNotMet       = "NOT_MET"
	RequirementOutcomeInsufficient = "INSUFFICIENT"

	// FitnessDecisionRecord.FitnessVerdict — the decision, from BLOCKING requirements alone.
	FitnessVerdictFit     = "FIT"
	FitnessVerdictNotFit  = "NOT_FIT"
	FitnessVerdictUnknown = "UNKNOWN"

	// ResultEvidence.CountedAs and MemberEvidence.CountedAs — what an entry counts as in
	// the vocabulary every rule reads.
	CountedAsPass         = "PASS"
	CountedAsFail         = "FAIL"
	CountedAsInconclusive = "INCONCLUSIVE"
)

// FitnessPolicy is the root of a fitness policy: the requirements a subject of
// SubjectType must show to be fit for Purpose. A published PolicyVersion is never edited.
type FitnessPolicy struct {
	SchemaVersion string        `json:"schema_version"`
	PolicyID      string        `json:"policy_id"`
	PolicyVersion string        `json:"policy_version"`
	Purpose       string        `json:"purpose"`
	SubjectType   string        `json:"subject_type"`
	Source        string        `json:"source,omitempty"`
	Description   string        `json:"description,omitempty"`
	Requirements  []Requirement `json:"requirements"`
}

// Requirement is one rule of a policy. A test requirement sets Test and TargetMatch and
// reads test results; a member requirement sets Members and judges each member instead.
type Requirement struct {
	RequirementID string `json:"requirement_id"`
	Description   string `json:"description,omitempty"`
	Level         string `json:"level,omitempty"`
	Rule          Rule   `json:"rule"`

	Test        *RequirementTest `json:"test,omitempty"`
	TargetMatch string           `json:"target_match,omitempty"`
	Select      string           `json:"select,omitempty"`
	MinTargets  *int             `json:"min_targets,omitempty"`
	// Criteria are sent to the framework with a dispatch and never applied by the
	// deciding layer, which reads verdicts alone.
	Criteria []Criterion `json:"criteria,omitempty"`

	Members *RequirementMembers `json:"members,omitempty"`
}

// RequirementTest names the results a test requirement selects. An empty TestCase
// matches every case of the test.
type RequirementTest struct {
	CatalogID string `json:"catalog_id,omitempty"`
	TestName  string `json:"test_name"`
	TestCase  string `json:"test_case,omitempty"`
}

// RequirementMembers is the requirements each member of the unit judged is held to,
// written inline.
type RequirementMembers struct {
	MemberType   string        `json:"member_type"`
	Requirements []Requirement `json:"requirements"`
}

// Rule is how the selected entries add up. MinResults is a pointer because absent means
// 1 and 0 is a real value: it accepts the absence of results.
type Rule struct {
	Kind       string `json:"kind"`
	MinResults *int   `json:"min_results,omitempty"`
	MinPass    *int   `json:"min_pass,omitempty"`
}

// FitnessDecisionRecord is whether one subject is fit under a named policy, with one
// Assessment per requirement saying why.
type FitnessDecisionRecord struct {
	SchemaVersion string       `json:"schema_version"`
	RecordID      string       `json:"record_id"`
	ContentHash   string       `json:"content_hash,omitempty"`
	Subject       Target       `json:"subject"`
	PolicyID      string       `json:"fitness_policy_schema_policy_id"`
	PolicyVersion string       `json:"fitness_policy_schema_policy_version"`
	DecidedBy     DecidedBy    `json:"decided_by"`
	DecidedAt     time.Time    `json:"decided_at"`
	Verdict       string       `json:"fitness_verdict"`
	Assessments   []Assessment `json:"assessments"`
	Artifacts     []Artifact   `json:"artifacts,omitempty"`
}

// DecidedBy is the component that reached a decision, and its version.
type DecidedBy struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Assessment is one requirement applied to the unit judged. Exactly one of
// ResultEvidence and MemberEvidence is set. omitzero keeps a non-nil empty
// ResultEvidence, because an empty list of evidence is meaningful.
type Assessment struct {
	RequirementID      string           `json:"requirement_id"`
	RequirementOutcome string           `json:"requirement_outcome"`
	ResultEvidence     []ResultEvidence `json:"result_evidence,omitzero"`
	MemberEvidence     []MemberEvidence `json:"member_evidence,omitzero"`
}

// ResultEvidence is one test result a requirement selected, cited by its record and
// result_id and pinned by the record's content hash.
type ResultEvidence struct {
	RecordID    string   `json:"test_results_record_id"`
	ContentHash string   `json:"test_results_content_hash"`
	ResultID    string   `json:"test_results_result_id"`
	CountedAs   string   `json:"counted_as"`
	Targets     []Target `json:"targets,omitempty"`
}

// MemberEvidence is one member of the unit judged, with its own assessments and the
// verdict they give, as PASS, FAIL or INCONCLUSIVE.
type MemberEvidence struct {
	Member      Target       `json:"member"`
	Assessments []Assessment `json:"assessments"`
	CountedAs   string       `json:"counted_as"`
}
