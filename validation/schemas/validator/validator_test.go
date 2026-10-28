// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validator

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/bazelbuild/rules_go/go/runfiles"
)

func TestEmbeddedSchemaLoader_LoadsAllVersions(t *testing.T) {
	loader := NewEmbeddedSchemaLoader()
	versions := []string{"1.0.1", "1.0.2", "2.0.0", "2.1.0", "3.0.0"}

	for _, version := range versions {
		t.Run(version, func(t *testing.T) {
			schema, defs, err := loader.LoadSchema(version)
			if err != nil {
				t.Fatalf("LoadSchema(%q) failed: %v", version, err)
			}
			if len(schema) == 0 {
				t.Errorf("LoadSchema(%q) returned empty schema", version)
			}
			// 2.x and 3.x use a single bundled schema (no separate definitions).
			if (strings.HasPrefix(version, "2.") || strings.HasPrefix(version, "3.")) && defs != nil {
				t.Errorf("LoadSchema(%q) should return nil definitions (bundled)", version)
			}
		})
	}
}

func TestValidate_AllVersions_ValidExamples(t *testing.T) {
	v := NewValidator(NewEmbeddedSchemaLoader())

	examples := map[string][]string{
		"1.0.1": {
			"validation/schemas/1.0.1/examples/snst_passed.json",
			"validation/schemas/1.0.1/examples/mnst_failed.json",
		},
		"1.0.2": {
			"validation/schemas/1.0.2/examples/snst_passed.json",
			"validation/schemas/1.0.2/examples/mnst_failed.json",
		},
		"2.0.0": {
			"validation/schemas/2.0.0/examples/snst/single_node_pass.json",
			"validation/schemas/2.0.0/examples/snst/single_node_fail.json",
			"validation/schemas/2.0.0/examples/mnst/multi_node_pass.json",
			"validation/schemas/2.0.0/examples/mnst/multi_node_network_failure.json",
			"validation/schemas/2.0.0/examples/mrst/multi_rack_with_filtering.json",
			"validation/schemas/2.0.0/examples/wlst/workload_pass.json",
			"validation/schemas/2.0.0/examples/wlst/workload_fail.json",
		},
		// 2.1.0 examples omit cluster_id, pinning that it is no longer required.
		"2.1.0": {
			"validation/schemas/2.1.0/examples/snst/single_node_pass.json",
			"validation/schemas/2.1.0/examples/snst/single_node_fail.json",
			"validation/schemas/2.1.0/examples/mnst/multi_node_pass.json",
			"validation/schemas/2.1.0/examples/mnst/multi_node_network_failure.json",
			"validation/schemas/2.1.0/examples/mrst/multi_rack_with_filtering.json",
			"validation/schemas/2.1.0/examples/wlst/workload_pass.json",
			"validation/schemas/2.1.0/examples/wlst/workload_fail.json",
		},
		// 3.0.0 is the test decision record: an in-flight result, a single-node run, a
		// bisection, and a framework whose test categories are its own.
		"3.0.0": {
			"validation/schemas/3.0.0/examples/results/minimal.json",
			"validation/schemas/3.0.0/examples/results/veracity_snst.json",
			"validation/schemas/3.0.0/examples/results/veracity_mnst_bisection.json",
			"validation/schemas/3.0.0/examples/results/valid8.json",
		},
	}

	for version, paths := range examples {
		for _, path := range paths {
			t.Run(version+"/"+path, func(t *testing.T) {
				data := loadFixture(t, path)
				if version == "2.1.0" {
					var doc map[string]json.RawMessage
					if err := json.Unmarshal(data, &doc); err != nil {
						t.Fatal(err)
					}
					if _, exists := doc["cluster_id"]; exists {
						t.Error("2.1.0 examples must validate without the deprecated cluster_id field")
					}
				}
				err := v.Validate(data, version)
				if err != nil {
					t.Errorf("Validate() failed: %v", err)
				}
			})
		}
	}
}

// TestValidate_210_ClusterIDStillAccepted pins the 2.1.0 deprecation
// contract: cluster_id is no longer required, but producers that still
// emit it must validate cleanly.
func TestValidate_210_ClusterIDStillAccepted(t *testing.T) {
	v := NewValidator(NewEmbeddedSchemaLoader())

	data := loadFixture(t, "validation/schemas/2.1.0/examples/snst/single_node_pass.json")
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("unmarshal example: %v", err)
	}
	doc["cluster_id"] = "example-cluster-001"
	withClusterID, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal example with cluster_id: %v", err)
	}

	if err := v.Validate(withClusterID, "2.1.0"); err != nil {
		t.Errorf("Validate() failed for 2.1.0 payload with cluster_id: %v", err)
	}
}

// TestValidate_300_VerdictPresentExactlyWhenComplete pins the rule a 3.0.0 parser leans
// on to tell a result still in flight from one that finished: a verdict is a finished
// statement, so it is forbidden while is_complete is false and required once it is true.
func TestValidate_300_VerdictPresentExactlyWhenComplete(t *testing.T) {
	v := NewValidator(NewEmbeddedSchemaLoader())
	// SKIPPED is the smallest finished statement: nothing was measured, so it carries no
	// status, evaluations, or metrics, which a PASS or FAIL would require.
	verdict := map[string]any{
		"execution_state": "SKIPPED",
		"decided_at":      "2026-09-04T08:00:00Z",
	}

	tests := []struct {
		name       string
		isComplete bool
		verdict    map[string]any
		wantValid  bool
	}{
		{name: "in flight without a verdict", isComplete: false, wantValid: true},
		{name: "in flight with a verdict", isComplete: false, verdict: verdict},
		{name: "complete without a verdict", isComplete: true},
		{name: "complete with a verdict", isComplete: true, verdict: verdict, wantValid: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var doc map[string]any
			if err := json.Unmarshal(loadFixture(t, "validation/schemas/3.0.0/examples/results/minimal.json"), &doc); err != nil {
				t.Fatalf("unmarshal example: %v", err)
			}
			result := doc["results"].([]any)[0].(map[string]any)
			result["is_complete"] = tc.isComplete
			if tc.verdict != nil {
				result["verdict"] = tc.verdict
			}
			data, err := json.Marshal(doc)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}

			err = v.Validate(data, "3.0.0")
			if tc.wantValid && err != nil {
				t.Errorf("Validate() = %v, want valid", err)
			}
			if !tc.wantValid && err == nil {
				t.Error("Validate() = nil, want a schema violation")
			}
		})
	}
}

func TestSchemaErrors(t *testing.T) {
	v := NewValidator(NewEmbeddedSchemaLoader())
	example := loadFixture(t, "validation/schemas/3.0.0/examples/results/veracity_snst.json")

	errs, err := v.SchemaErrors(example, "3.0.0")
	if err != nil || len(errs) != 0 {
		t.Fatalf("SchemaErrors(valid example) = %+v, %v; want none", errs, err)
	}

	var doc map[string]any
	if err = json.Unmarshal(example, &doc); err != nil {
		t.Fatal(err)
	}
	delete(doc, "correlation_id")
	doc["results"].([]any)[0].(map[string]any)["test_name"] = 7
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}

	errs, err = v.SchemaErrors(data, "3.0.0")
	if err != nil {
		t.Fatalf("SchemaErrors() error = %v", err)
	}
	got := map[string]string{}
	for _, e := range errs {
		got[e.Path] = e.Type
		if e.Message == "" {
			t.Errorf("error at %s has no message", e.Path)
		}
	}
	// A missing member is reported where it belongs, so each path addresses the value it
	// names.
	for path, wantType := range map[string]string{
		"/correlation_id":      "required",
		"/results/0/test_name": "invalid_type",
	} {
		if got[path] != wantType {
			t.Errorf("error at %s = %q, want %q; all errors: %+v", path, got[path], wantType, errs)
		}
	}

	if _, err := v.SchemaErrors(example, "3.9.9"); err == nil {
		t.Error("SchemaErrors() for a version with no schema should fail, not report errors")
	}
}

func TestSchemaErrors_EmptyData(t *testing.T) {
	v := NewValidator(NewEmbeddedSchemaLoader())
	for name, data := range map[string][]byte{"nil": nil, "empty": {}} {
		t.Run(name, func(t *testing.T) {
			errs, err := v.SchemaErrors(data, "3.0.0")
			if err == nil || !strings.Contains(err.Error(), "data cannot be nil or empty") || errs != nil {
				t.Errorf("SchemaErrors() = %+v, %v; want an empty-data error and no schema errors", errs, err)
			}
		})
	}
}

func TestSchemaErrors_NotJSON(t *testing.T) {
	v := NewValidator(NewEmbeddedSchemaLoader())
	errs, err := v.SchemaErrors([]byte(`this string is definitely not JSON yo`), "3.0.0")
	if err == nil || !strings.Contains(err.Error(), "validation error") || errs != nil {
		t.Errorf("SchemaErrors() = %+v, %v; want a validation error and no schema errors", errs, err)
	}
}

func TestDefinitionErrors(t *testing.T) {
	v := NewValidator(NewEmbeddedSchemaLoader())
	tests := []struct {
		name string
		data string
		// want lists each error as type@path.
		want []string
	}{
		{"a valid target", `{"target_type": "NODE", "target_identifiers": [{"target_id": "n-01", "target_id_type": "HOSTNAME"}]}`, nil},
		{"no target_type", `{"target_identifiers": [{"target_id": "n-01", "target_id_type": "HOSTNAME"}]}`, []string{"required@/target_type"}},
		{
			"an identifier type the schema does not define", `{"target_type": "NODE", "target_identifiers": [{"target_id": "n-01", "target_id_type": "hostname"}]}`,
			[]string{"enum@/target_identifiers/0/target_id_type"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			errs, err := v.DefinitionErrors([]byte(tc.data), "3.0.0", "target")
			if err != nil {
				t.Fatalf("DefinitionErrors() error = %v", err)
			}
			var got []string
			for _, e := range errs {
				got = append(got, e.Type+"@"+e.Path)
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Errorf("DefinitionErrors() = %v, want %v", got, tc.want)
			}
		})
	}

	if _, err := v.DefinitionErrors([]byte(`{}`), "3.0.0", "no_such_definition"); err == nil || !strings.Contains(err.Error(), "no definition") {
		t.Errorf("an unknown definition: error = %v, want one naming the missing definition", err)
	}
}

func TestJSONPointerEscapesKeys(t *testing.T) {
	if got := escapePointerToken("a/b~c"); got != "a~1b~0c" {
		t.Errorf("escapePointerToken = %q, want a~1b~0c", got)
	}
}

func TestValidate_InvalidSchemaVersion(t *testing.T) {
	v := NewValidator(NewEmbeddedSchemaLoader())

	// Data with wrong schema version (1.0.0 when we validate against 2.0.0)
	data := []byte(`{
		"schema_version": "1.0.0",
		"test_id": "550e8400-e29b-41d4-a716-446655440000",
		"cluster_id": "test-cluster",
		"test_type": "SNST",
		"timestamp": "2025-01-15T10:00:00Z",
		"result_summary": {"overall_status": "PASS"},
		"execution_summary": {"hosts_targeted": 1, "hosts_tested": 1},
		"environment": {"hosts": [{"hostname": "node1"}]},
		"results": {"tests": []}
	}`)

	err := v.Validate(data, "2.0.0")
	if err == nil {
		t.Error("Validate() should fail for wrong schema_version")
	}
}

func TestValidate_MissingRequiredField(t *testing.T) {
	v := NewValidator(NewEmbeddedSchemaLoader())

	// Missing many required fields
	data := []byte(`{
		"schema_version": "2.0.0",
		"test_id": "550e8400-e29b-41d4-a716-446655440000"
	}`)

	err := v.Validate(data, "2.0.0")
	if err == nil {
		t.Error("Validate() should fail for missing required fields")
	}
}

func loadFixture(t *testing.T, path string) []byte {
	t.Helper()
	loc, err := runfiles.Rlocation("nv_maestro/" + path)
	if err != nil {
		t.Fatalf("locate fixture %s: %v", path, err)
	}
	data, err := os.ReadFile(loc)
	if err != nil {
		t.Fatalf("read fixture %s: %v", path, err)
	}
	return data
}

func TestValidate_Caching(t *testing.T) {
	v := NewValidator(NewEmbeddedSchemaLoader())

	// Load valid example data
	data := loadFixture(t, "validation/schemas/2.0.0/examples/snst/single_node_pass.json")

	// First call - compiles schema
	if err := v.Validate(data, "2.0.0"); err != nil {
		t.Fatalf("First Validate() failed: %v", err)
	}

	// Second call - should use cached schema
	if err := v.Validate(data, "2.0.0"); err != nil {
		t.Fatalf("Second Validate() failed: %v", err)
	}
}

func TestValidate_InvalidEnum(t *testing.T) {
	v := NewValidator(NewEmbeddedSchemaLoader())

	// Invalid test_type enum value
	data := []byte(`{
		"schema_version": "2.0.0",
		"test_id": "550e8400-e29b-41d4-a716-446655440000",
		"cluster_id": "test-cluster",
		"test_type": "INVALID_TYPE",
		"timestamp": "2025-01-15T10:00:00Z",
		"result_summary": {"overall_status": "PASS"},
		"execution_summary": {"hosts_targeted": 1, "hosts_tested": 1},
		"environment": {"hosts": [{"hostname": "node1"}]},
		"results": {"tests": []}
	}`)

	err := v.Validate(data, "2.0.0")
	if err == nil {
		t.Error("Validate() should fail for invalid enum value")
	}
	if !strings.Contains(err.Error(), "test_type") {
		t.Errorf("Expected error to mention test_type field, got: %v", err)
	}
}

func TestValidate_V1Schema_ValidData(t *testing.T) {
	v := NewValidator(NewEmbeddedSchemaLoader())

	// Valid 1.0.1 format data
	data := []byte(`{
		"id": "550e8400-e29b-41d4-a716-446655440000",
		"date_time": 1705315200,
		"name": "test-workflow",
		"passed": true,
		"workflow": "validation/test",
		"results": {
			"artifacts/test/output.json": {
				"result": "PASS",
				"category": "test",
				"message": "Test passed"
			}
		}
	}`)

	err := v.Validate(data, "1.0.1")
	if err != nil {
		t.Errorf("Validate() failed for valid 1.0.1 data: %v", err)
	}
}

// TestValidate_DispatchExamples runs every dispatch example through the embedded dispatch
// schema, so the bundle and its embedding are tested, not only the source schema.
func TestValidate_DispatchExamples(t *testing.T) {
	v := NewValidator(NewEmbeddedDispatchSchemaLoader())
	for _, name := range []string{"command", "test_cancel", "test_invocation", "test_invocation_minimal", "test_status"} {
		t.Run(name, func(t *testing.T) {
			data := loadFixture(t, "validation/schemas/3.0.0/examples/dispatch/"+name+".json")
			if err := v.Validate(data, "3.0.0"); err != nil {
				t.Errorf("Validate(%s) = %v, want valid", name, err)
			}
		})
	}
}

// TestDispatchLoader_IsNotTheResultsSchema checks a record against the dispatch schema. If
// the loader fell back to the results bundle, the record would pass.
func TestDispatchLoader_IsNotTheResultsSchema(t *testing.T) {
	v := NewValidator(NewEmbeddedDispatchSchemaLoader())
	record := loadFixture(t, "validation/schemas/3.0.0/examples/results/minimal.json")
	errs, err := v.SchemaErrors(record, "3.0.0")
	if err != nil {
		t.Fatalf("SchemaErrors() error = %v", err)
	}
	if len(errs) == 0 {
		t.Error("a test decision record matched the dispatch schema")
	}
}

// TestValidate_300_FrameworkVersionOnRecordOnly pins where the framework version lives:
// a record reports the version that ran, and a dispatch names the framework only.
func TestValidate_300_FrameworkVersionOnRecordOnly(t *testing.T) {
	tests := []struct {
		name        string
		loader      SchemaLoader
		fixture     string
		withVersion bool
		wantValid   bool
	}{
		{name: "record with version", loader: NewEmbeddedSchemaLoader(), fixture: "results/minimal.json", withVersion: true, wantValid: true},
		{name: "record without version", loader: NewEmbeddedSchemaLoader(), fixture: "results/minimal.json"},
		{name: "dispatch with version", loader: NewEmbeddedDispatchSchemaLoader(), fixture: "dispatch/test_status.json", withVersion: true},
		{name: "dispatch without version", loader: NewEmbeddedDispatchSchemaLoader(), fixture: "dispatch/test_status.json", wantValid: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var doc map[string]any
			if err := json.Unmarshal(loadFixture(t, "validation/schemas/3.0.0/examples/"+tc.fixture), &doc); err != nil {
				t.Fatalf("unmarshal example: %v", err)
			}
			framework := map[string]any{"name": "veracity"}
			if tc.withVersion {
				framework["version"] = "0.2.0"
			}
			doc["framework"] = framework
			data, err := json.Marshal(doc)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}

			err = NewValidator(tc.loader).Validate(data, "3.0.0")
			if tc.wantValid && err != nil {
				t.Errorf("Validate() = %v, want valid", err)
			}
			if !tc.wantValid && err == nil {
				t.Error("Validate() = nil, want a schema violation")
			}
		})
	}
}

// TestValidate_FitnessPolicyExamples runs every policy example through the embedded
// fitness policy schema, so the bundle and its embedding are tested, not only the source
// schema.
func TestValidate_FitnessPolicyExamples(t *testing.T) {
	v := NewValidator(NewEmbeddedFitnessPolicySchemaLoader())
	for _, name := range []string{"domain_screen", "domain_screen_pair", "domain_screen_racks", "node_acceptance", "node_return_to_service"} {
		t.Run(name, func(t *testing.T) {
			data := loadFixture(t, "validation/schemas/3.0.0/examples/policy/"+name+".json")
			if err := v.Validate(data, "3.0.0"); err != nil {
				t.Errorf("Validate(%s) = %v, want valid", name, err)
			}
		})
	}
}

// TestValidate_FitnessDecisionExamples runs every fitness decision example through the
// embedded fitness decision record schema, so the bundle and its embedding are tested,
// not only the source schema.
func TestValidate_FitnessDecisionExamples(t *testing.T) {
	v := NewValidator(NewEmbeddedFitnessDecisionSchemaLoader())
	for _, name := range []string{
		"domain_fit", "domain_not_fit", "domain_racks_fit", "domain_unknown", "fit", "fit_after_retry",
		"not_fit", "not_fit_isolated", "pair_domain_fit", "unknown",
	} {
		t.Run(name, func(t *testing.T) {
			data := loadFixture(t, "validation/schemas/3.0.0/examples/fitness/"+name+".json")
			if err := v.Validate(data, "3.0.0"); err != nil {
				t.Errorf("Validate(%s) = %v, want valid", name, err)
			}
		})
	}
}

// TestFitnessPolicyLoader_IsNotTheResultsSchema checks a record against the policy schema.
// If the loader fell back to the results bundle, the record would pass.
func TestFitnessPolicyLoader_IsNotTheResultsSchema(t *testing.T) {
	v := NewValidator(NewEmbeddedFitnessPolicySchemaLoader())
	record := loadFixture(t, "validation/schemas/3.0.0/examples/results/minimal.json")
	errs, err := v.SchemaErrors(record, "3.0.0")
	if err != nil {
		t.Fatalf("SchemaErrors() error = %v", err)
	}
	if len(errs) == 0 {
		t.Error("a test decision record matched the fitness policy schema")
	}
}

func TestDispatchLoader_UnknownVersion(t *testing.T) {
	if _, _, err := NewEmbeddedDispatchSchemaLoader().LoadSchema("2.1.0"); err == nil {
		t.Error("LoadSchema(2.1.0) succeeded; the dispatch contract starts at 3.0.0")
	}
}
