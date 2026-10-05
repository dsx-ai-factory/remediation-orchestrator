// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package atlassian

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

// reconcileInWorkflow runs ReconcileFieldValue inside a test workflow so it
// has a workflow.Context. Use setup to mock GetVersion.
func reconcileInWorkflow(t *testing.T, setup func(env *testsuite.TestWorkflowEnvironment), value any, schema *models.RequestTypeJiraSchema, validValues []any) (any, error) {
	t.Helper()
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	if setup != nil {
		setup(env)
	}
	var got any
	var reconcileErr error
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		got, reconcileErr = ReconcileFieldValue(ctx, value, schema, validValues)
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("test workflow failed: %v", err)
	}
	return got, reconcileErr
}

func TestApplyAttributionParsesNestedLink(t *testing.T) {
	body, err := WikiMarkupToCommentNode("Original comment")
	if err != nil {
		t.Fatalf("failed to create comment body: %v", err)
	}
	got, err := ApplyAttribution(body, "_(synced from [DEMO-123|https://jira.example.com/browse/DEMO-123])_")
	if err != nil {
		t.Fatalf("failed to apply attribution: %v", err)
	}
	gotMap, err := CoerceToMap(got)
	if err != nil {
		t.Fatalf("failed to coerce attributed body: %v", err)
	}
	content := gotMap["content"].([]any)
	attrParagraph := content[0].(map[string]any)
	nodes := attrParagraph["content"].([]any)
	if len(nodes) != 3 {
		t.Fatalf("expected 3 attribution nodes, got %d", len(nodes))
	}
	linkNode := nodes[1].(map[string]any)
	if linkNode["text"] != "DEMO-123" {
		t.Fatalf("expected linked ticket key, got %q", linkNode["text"])
	}
	markTypes := map[string]bool{}
	linkHref := ""
	for _, rawMark := range linkNode["marks"].([]any) {
		mark := rawMark.(map[string]any)
		markType := mark["type"].(string)
		markTypes[markType] = true
		if markType == "link" {
			linkHref = mark["attrs"].(map[string]any)["href"].(string)
		}
	}
	if !markTypes["em"] {
		t.Error("expected attribution link node to keep outer italic mark")
	}
	if linkHref != "https://jira.example.com/browse/DEMO-123" {
		t.Errorf("expected attribution link href, got %q", linkHref)
	}
}

func TestReconcileField(t *testing.T) {
	for _, testcase := range []struct {
		value       any
		schema      *models.RequestTypeJiraSchema
		validValues []any
		want        any
	}{
		{
			value: "this is just some text",
			schema: &models.RequestTypeJiraSchema{
				Type:     "string",
				Custom:   "com.atlassian.jira.plugin.system.customfieldtypes:textfield",
				CustomID: 1234,
			},
			want: "this is just some text",
		},
		{
			value: "this is just some text",
			schema: &models.RequestTypeJiraSchema{
				Type:     "array",
				Items:    "string",
				Custom:   "com.atlassian.jira.plugin.system.customfieldtypes:textfields",
				CustomID: 1234,
			},
			want: []any{"this is just some text"},
		},
		{
			value: "someone",
			schema: &models.RequestTypeJiraSchema{
				Type:     "array",
				Items:    "user",
				Custom:   "com.atlassian.jira.plugin.system.customfieldtypes:watchers",
				CustomID: 1234,
			},
			want: []any{map[string]any{"name": "someone"}},
		},
		{
			value: []string{"someone", "someone_else"},
			schema: &models.RequestTypeJiraSchema{
				Type:     "array",
				Items:    "user",
				Custom:   "com.atlassian.jira.plugin.system.customfieldtypes:watchers",
				CustomID: 1234,
			},
			want: []any{map[string]any{"name": "someone"}, map[string]any{"name": "someone_else"}},
		},
		{
			value: "1234",
			schema: &models.RequestTypeJiraSchema{
				Type: "number",
			},
			want: float64(1234.0),
		},
		{
			value: "February 28, 1998",
			schema: &models.RequestTypeJiraSchema{
				Type: "date",
			},
			want: "1998-02-28",
		},
		{
			value: "Example Cloud - Region Whiskey",
			schema: &models.RequestTypeJiraSchema{
				Type:     "array",
				Items:    "option",
				Custom:   "com.atlassian.jira.plugin.system.customfieldtypes:multiselect",
				CustomID: 20009,
			},
			validValues: []any{
				&models.RequestTypeFieldValueScheme{Value: "21001", Label: "Example Cloud - Region Alpha"},
				&models.RequestTypeFieldValueScheme{Value: "21002", Label: "Example Cloud - Region Bravo"},
				&models.RequestTypeFieldValueScheme{Value: "21003", Label: "Example Cloud - Region Charlie"},
				&models.RequestTypeFieldValueScheme{Value: "21004", Label: "Example Cloud - Region Delta"},
				&models.RequestTypeFieldValueScheme{Value: "21005", Label: "Example Cloud - Region Echo"},
				&models.RequestTypeFieldValueScheme{Value: "21006", Label: "Example Cloud - Region Foxtrot"},
				&models.RequestTypeFieldValueScheme{Value: "21007", Label: "Example Cloud - Region Golf"},
				&models.RequestTypeFieldValueScheme{Value: "21008", Label: "Example Cloud - Region Hotel"},
				&models.RequestTypeFieldValueScheme{Value: "21009", Label: "Example Cloud - Region India"},
				&models.RequestTypeFieldValueScheme{Value: "21010", Label: "Example Cloud - Region Juliett"},
				&models.RequestTypeFieldValueScheme{Value: "21011", Label: "Example Cloud - Region Kilo"},
				&models.RequestTypeFieldValueScheme{Value: "21012", Label: "Example Cloud - Region Lima"},
				&models.RequestTypeFieldValueScheme{Value: "21013", Label: "Example Cloud - Region Mike"},
				&models.RequestTypeFieldValueScheme{Value: "21014", Label: "Example Cloud - Region November"},
				&models.RequestTypeFieldValueScheme{Value: "21015", Label: "Example Cloud - Region Oscar"},
				&models.RequestTypeFieldValueScheme{Value: "21016", Label: "Example Cloud - Region Papa"},
				&models.RequestTypeFieldValueScheme{Value: "21017", Label: "Example Cloud - Region Quebec"},
				&models.RequestTypeFieldValueScheme{Value: "21018", Label: "Example Cloud - Region Romeo"},
				&models.RequestTypeFieldValueScheme{Value: "21019", Label: "Example Cloud - Region Sierra"},
				&models.RequestTypeFieldValueScheme{Value: "21020", Label: "Example Cloud - Region Tango"},
				&models.RequestTypeFieldValueScheme{Value: "21021", Label: "Example Cloud - Region Uniform"},
				&models.RequestTypeFieldValueScheme{Value: "21022", Label: "Example Cloud - Region Victor"},
				&models.RequestTypeFieldValueScheme{Value: "21023", Label: "Example Cloud - Region Whiskey"},
				&models.RequestTypeFieldValueScheme{Value: "21024", Label: "Example Cloud - Region X-ray"},
				&models.RequestTypeFieldValueScheme{Value: "21025", Label: "Example Cloud - Region Yankee"},
				&models.RequestTypeFieldValueScheme{Value: "21026", Label: "Example Cloud - Region Zulu"},
			},
			want: []interface{}{map[string]interface{}{"value": "Example Cloud - Region Whiskey", "id": "21023"}},
		},
		{
			value: "Example Component B",
			schema: &models.RequestTypeJiraSchema{
				Type:   "array",
				Items:  "component",
				System: "components",
			},
			validValues: []any{
				&models.RequestTypeFieldValueScheme{Value: "31001", Label: "Example Component A"},
				&models.RequestTypeFieldValueScheme{Value: "31002", Label: "Example Component B"},
			},
			want: []any{map[string]any{"value": "Example Component B", "id": "31002"}},
		},
		{
			value: "Example Component C",
			schema: &models.RequestTypeJiraSchema{
				Type:   "array",
				Items:  "component",
				System: "components",
			},
			want: []any{map[string]any{"name": "Example Component C"}},
		},
	} {
		t.Run(fmt.Sprint(testcase.value), func(t *testing.T) {
			got, err := reconcileInWorkflow(t, nil, testcase.value, testcase.schema, testcase.validValues)
			if wantErr, ok := testcase.want.(error); ok {
				if err.Error() != wantErr.Error() {
					t.Errorf("error was not of the expected value. Wanted %v, got %v", wantErr, err)
				}
			} else {
				if !reflect.DeepEqual(got, testcase.want) {
					t.Errorf("unexpected value. Wanted %#v, got %#v", testcase.want, got)
				}
			}
		})
	}
}

func TestReconcileFieldComponentBeforeVersion(t *testing.T) {
	setup := func(env *testsuite.TestWorkflowEnvironment) {
		env.OnGetVersion(reconcileComponentFieldVersion, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	}
	schema := &models.RequestTypeJiraSchema{
		Type:   "array",
		Items:  "component",
		System: "components",
	}
	got, err := reconcileInWorkflow(t, setup, "Example Component A", schema, nil)
	if err == nil {
		t.Fatalf("expected an error for histories recorded before %s, got %#v", reconcileComponentFieldVersion, got)
	}
	if want := `could not reconcile schema type "component"`; err.Error() != want {
		t.Errorf("unexpected error. Wanted %q, got %q", want, err.Error())
	}
}
