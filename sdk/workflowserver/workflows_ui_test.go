// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workflowserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	"golang.org/x/net/html"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/mockstore"
)

func TestRunFormTreatsArgumentMetadataAsText(t *testing.T) {
	for _, tc := range []struct {
		name string
		arg  scriptrt.ArgType
	}{
		{name: "ordinary", arg: scriptrt.ArgType{Name: "message", Type: "string", Doc: "A message", Positional: true}},
		{name: "markup", arg: scriptrt.ArgType{
			Name:     `value"><img src=x onerror="alert(1)">`,
			Type:     `list[string]"><svg onload="alert(2)">`,
			Doc:      `Help <img src=x onerror="alert(3)"> & "quotes"`,
			Optional: true,
		}},
		{name: "type as help", arg: scriptrt.ArgType{Name: `a'&"b`, Type: `list[string]<b>`, Positional: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := scriptrt.Script{ID: uuid.New(), Name: "example.star"}
			entrypoint := scriptrt.NewTestEntrypoint("run", scriptrt.EntrypointTypeHTTP, script.ID, script.Name)
			entrypoint.ArgTypes().Args[tc.arg.Name] = tc.arg
			if tc.arg.Positional {
				entrypoint.ArgTypes().PositionalArgsOrder = []string{tc.arg.Name}
			}
			ms := mockstore.NewMockStore(mockstore.MockStoreData{Scripts: []scriptrt.Script{script}})
			if err := ms.AddOrUpdateEntrypoint(t.Context(), entrypoint); err != nil {
				t.Fatal(err)
			}
			server := NewServer(ms, nil, slogt.New(t), nil)
			r := httptest.NewRequest(http.MethodGet, "/run/form", nil)
			r.SetPathValue("script_name", script.Name)
			r.SetPathValue("workflow_name", "run")
			w := httptest.NewRecorder()
			server.getRunForm(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", w.Code, w.Body.String())
			}
			doc, err := html.Parse(strings.NewReader(w.Body.String()))
			if err != nil {
				t.Fatal(err)
			}
			var inputCount, helpCount int
			var visibleText strings.Builder
			var visit func(*html.Node)
			visit = func(n *html.Node) {
				if n.Type == html.TextNode {
					visibleText.WriteString(n.Data)
				}
				if n.Type == html.ElementNode {
					if n.Data == "img" || n.Data == "svg" || n.Data == "script" || n.Data == "b" {
						t.Errorf("metadata created an element: %s", n.Data)
					}
					attrs := make(map[string]string)
					for _, attr := range n.Attr {
						attrs[attr.Key] = attr.Val
						if strings.HasPrefix(attr.Key, "on") {
							t.Errorf("metadata created an event handler: %s", attr.Key)
						}
					}
					if _, ok := attrs["data-arg-type"]; n.Data == "input" && ok {
						inputCount++
						for key, want := range map[string]string{"name": tc.arg.Name, "data-arg-type": tc.arg.Type, "placeholder": tc.arg.Type} {
							if attrs[key] != want {
								t.Errorf("%s = %q, want %q", key, attrs[key], want)
							}
						}
						if _, required := attrs["required"]; required == tc.arg.Optional {
							t.Errorf("required = %v, optional = %v", required, tc.arg.Optional)
						}
					}
					if help, ok := attrs["data-tooltip-content"]; ok {
						helpCount++
						want := tc.arg.Doc
						if want == "" {
							want = tc.arg.Type
						}
						if help != want {
							t.Errorf("help = %q, want %q", help, want)
						}
					}
				}
				for child := n.FirstChild; child != nil; child = child.NextSibling {
					visit(child)
				}
			}
			visit(doc)
			if inputCount != 1 || helpCount != 1 {
				t.Errorf("got %d argument inputs and %d help attributes, want one each", inputCount, helpCount)
			}
			if !strings.Contains(visibleText.String(), tc.arg.Name) || !strings.Contains(visibleText.String(), tc.arg.Type) {
				t.Errorf("argument label did not preserve literal metadata: %q", visibleText.String())
			}
		})
	}
}

func enabledWorkflow() workflowWithStatus {
	return workflowWithStatus{
		Workflow:  &store.Workflow{ScriptName: "breakfix.star", WorkflowName: "triage"},
		IsEnabled: true,
	}
}

func TestFormatStatusWithActions_Admin(t *testing.T) {
	ws := enabledWorkflow()

	withAdmin := string(formatStatusWithActions(workflowCaps{canAdmin: true})(ws))
	if !strings.Contains(withAdmin, `data-action="disable"`) {
		t.Errorf("admin user should get an active disable button, got: %s", withAdmin)
	}
	if strings.Contains(withAdmin, "disabled") {
		t.Errorf("admin user button should not be disabled, got: %s", withAdmin)
	}

	withoutAdmin := string(formatStatusWithActions(workflowCaps{canAdmin: false})(ws))
	if strings.Contains(withoutAdmin, "data-action") {
		t.Errorf("non-admin user should not see action buttons, got: %s", withoutAdmin)
	}
	if strings.Contains(withoutAdmin, "nve-icon-button") {
		t.Errorf("non-admin user should not see action buttons, got: %s", withoutAdmin)
	}
	if !strings.Contains(withoutAdmin, "Enabled") {
		t.Errorf("non-admin user should still see status badge, got: %s", withoutAdmin)
	}
	if !strings.Contains(withoutAdmin, `<nve-badge status="success">Enabled</nve-badge>`) {
		t.Errorf("non-admin user should see status badge without action buttons, got: %s", withoutAdmin)
	}
}

func TestFormatStatusWithActions_MaintenanceDisabledWorkflow(t *testing.T) {
	now := time.Now()
	ws := workflowWithStatus{
		Workflow: &store.Workflow{
			ScriptName:            "breakfix.star",
			WorkflowName:          "triage",
			MaintenanceDisabledAt: &now,
		},
		IsEnabled: false,
	}

	html := string(formatStatusWithActions(workflowCaps{canAdmin: true})(ws))

	if strings.Contains(html, `data-action="enable"`) {
		t.Errorf("maintenance-paused workflow should not have an active enable button, got: %s", html)
	}
	if !strings.Contains(html, "disabled") {
		t.Errorf("enable button should be disabled during maintenance pause, got: %s", html)
	}
	if !strings.Contains(html, "Cannot enable while paused for maintenance") {
		t.Errorf("disabled enable button should explain why, got: %s", html)
	}
}

func TestFormatCircuitBreakerActions_Admin(t *testing.T) {
	ws := enabledWorkflow()

	withAdmin := string(formatCircuitBreakerActions(workflowCaps{canAdmin: true})(ws))
	if !strings.Contains(withAdmin, `data-action="breaker-config"`) {
		t.Errorf("admin user should get an active add-breaker button, got: %s", withAdmin)
	}

	withoutAdmin := string(formatCircuitBreakerActions(workflowCaps{canAdmin: false})(ws))
	if strings.Contains(withoutAdmin, "data-action") {
		t.Errorf("non-admin user should not see circuit breaker buttons, got: %s", withoutAdmin)
	}
	if !strings.Contains(withoutAdmin, "—") {
		t.Errorf("non-admin user should see placeholder when actions are unavailable, got: %s", withoutAdmin)
	}
}

func TestFormatPauseOnMaintenance(t *testing.T) {
	ws := enabledWorkflow()

	withAdmin := string(formatPauseOnMaintenance(workflowCaps{canAdmin: true}, false)(ws))
	if strings.Contains(withAdmin, " disabled") {
		t.Errorf("admin user toggle should not be disabled, got: %s", withAdmin)
	}
	if !strings.Contains(withAdmin, "data-pause-on-maintenance") {
		t.Errorf("admin user should see pause-on-maintenance toggle, got: %s", withAdmin)
	}

	withoutAdmin := string(formatPauseOnMaintenance(workflowCaps{canAdmin: false}, false)(ws))
	if strings.Contains(withoutAdmin, "nve-switch") {
		t.Errorf("non-admin user should not see a switch, got: %s", withoutAdmin)
	}
	if !strings.Contains(withoutAdmin, `<nve-badge>Off</nve-badge>`) {
		t.Errorf("non-admin user should see Off badge when pause-on-maintenance is false, got: %s", withoutAdmin)
	}

	wsChecked := enabledWorkflow()
	wsChecked.Workflow.PauseOnMaintenance = true
	withoutAdminOn := string(formatPauseOnMaintenance(workflowCaps{canAdmin: false}, false)(wsChecked))
	if !strings.Contains(withoutAdminOn, `<nve-badge status="success">On</nve-badge>`) {
		t.Errorf("non-admin user should see On badge when pause-on-maintenance is true, got: %s", withoutAdminOn)
	}

	checkedHTML := string(formatPauseOnMaintenance(workflowCaps{canAdmin: true}, false)(wsChecked))
	if !strings.Contains(checkedHTML, " checked") {
		t.Errorf("toggle should be checked when PauseOnMaintenance is true, got: %s", checkedHTML)
	}

	uncheckedHTML := string(formatPauseOnMaintenance(workflowCaps{canAdmin: true}, false)(ws))
	if strings.Contains(uncheckedHTML, " checked") {
		t.Errorf("toggle should not be checked when PauseOnMaintenance is false, got: %s", uncheckedHTML)
	}
}

func TestFormatPauseOnMaintenance_GrayedOutDuringMaintenance(t *testing.T) {
	ws := enabledWorkflow()

	html := string(formatPauseOnMaintenance(workflowCaps{canAdmin: true}, true)(ws))
	if !strings.Contains(html, "disabled") {
		t.Errorf("toggle should be disabled during active maintenance, got: %s", html)
	}
	if !strings.Contains(html, "Cannot change while maintenance pause is active") {
		t.Errorf("toggle should explain why it's disabled, got: %s", html)
	}
}

func TestFormatRunAction_Operate(t *testing.T) {
	ws := enabledWorkflow()

	withOperate := string(formatRunAction(workflowCaps{canOperate: true})(ws))
	if !strings.Contains(withOperate, `data-action="run"`) {
		t.Errorf("operator should get an active run button, got: %s", withOperate)
	}
	if strings.Contains(withOperate, "disabled") {
		t.Errorf("operator run button should not be disabled, got: %s", withOperate)
	}

	withoutOperate := string(formatRunAction(workflowCaps{canOperate: false})(ws))
	if strings.Contains(withoutOperate, "data-action") {
		t.Errorf("non-operator should not see run button, got: %s", withoutOperate)
	}
	if !strings.Contains(withoutOperate, "—") {
		t.Errorf("non-operator should see placeholder when run is unavailable, got: %s", withoutOperate)
	}
}

func TestSplitArgExamples(t *testing.T) {
	for _, tc := range []struct {
		doc         string
		description string
		examples    []string
	}{
		{doc: "A message", description: "A message"},
		{doc: "", description: ""},
		{doc: "The node. Example: gpu-node-02", description: "The node.", examples: []string{"gpu-node-02"}},
		{
			doc:         "What to wait for. Example: Tell me when it is drained. Example: Let me know once job 7 has started. Give it 12 hours.",
			description: "What to wait for.",
			examples:    []string{"Tell me when it is drained.", "Let me know once job 7 has started. Give it 12 hours."},
		},
		{doc: "Example: only an example", description: "", examples: []string{"only an example"}},
		{doc: "Counterexample: not a marker", description: "Counterexample: not a marker"},
	} {
		description, examples := splitArgExamples(tc.doc)
		if description != tc.description || strings.Join(examples, "|") != strings.Join(tc.examples, "|") {
			t.Errorf("splitArgExamples(%q) = %q, %q, want %q, %q", tc.doc, description, examples, tc.description, tc.examples)
		}
	}
}

func TestRunFormShowsExamplesUnderTheBox(t *testing.T) {
	short := "gpu-node-02"
	long := `Tell me when gpu-node-07 is drained & has "no jobs" left. Check every 2 minutes, stop after 6 hours.`
	script := scriptrt.Script{ID: uuid.New(), Name: "example.star"}
	entrypoint := scriptrt.NewTestEntrypoint("run", scriptrt.EntrypointTypeHTTP, script.ID, script.Name)
	entrypoint.ArgTypes().Args["node"] = scriptrt.ArgType{Name: "node", Type: "string", Doc: "The node. Example: " + short, Positional: true}
	entrypoint.ArgTypes().Args["conditions"] = scriptrt.ArgType{Name: "conditions", Type: "string", Doc: "What to wait for. Example: " + long + " Example: <b>second</b>", Positional: true}
	entrypoint.ArgTypes().PositionalArgsOrder = []string{"node", "conditions"}
	ms := mockstore.NewMockStore(mockstore.MockStoreData{Scripts: []scriptrt.Script{script}})
	if err := ms.AddOrUpdateEntrypoint(t.Context(), entrypoint); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ms, nil, slogt.New(t), nil)
	r := httptest.NewRequest(http.MethodGet, "/run/form", nil)
	r.SetPathValue("script_name", script.Name)
	r.SetPathValue("workflow_name", "run")
	w := httptest.NewRecorder()
	server.getRunForm(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	doc, err := html.Parse(strings.NewReader(w.Body.String()))
	if err != nil {
		t.Fatal(err)
	}
	boxes := map[string]string{}   // argument name -> element that takes its value
	fills := map[string][]string{} // argument name -> values its example buttons carry
	var shown, help []string
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if n.Data == "b" {
				t.Errorf("an example created an element: %s", n.Data)
			}
			attrs := make(map[string]string)
			for _, attr := range n.Attr {
				attrs[attr.Key] = attr.Val
			}
			if _, ok := attrs["data-arg-type"]; ok {
				boxes[attrs["name"]] = n.Data
			}
			if name, ok := attrs["data-fill-arg"]; ok {
				fills[name] = append(fills[name], attrs["data-fill-value"])
			}
			if _, ok := attrs["data-arg-example"]; ok && n.FirstChild != nil {
				shown = append(shown, n.FirstChild.Data)
			}
			if tooltip, ok := attrs["data-tooltip-content"]; ok {
				help = append(help, tooltip)
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	visit(doc)
	if boxes["node"] != "input" || boxes["conditions"] != "textarea" {
		t.Errorf("boxes = %v, want a one-line input for the short example and a multi-line box for the long one", boxes)
	}
	if got := strings.Join(fills["node"], "|"); got != short {
		t.Errorf("node example buttons carry %q, want %q", got, short)
	}
	if got := strings.Join(fills["conditions"], "|"); got != long+"|<b>second</b>" {
		t.Errorf("conditions example buttons carry %q, want both examples word for word", got)
	}
	if got := strings.Join(shown, "|"); got != short+"|"+long+"|<b>second</b>" {
		t.Errorf("examples shown under the boxes = %q, want each one word for word", got)
	}
	if got := strings.Join(help, "|"); got != "The node.|What to wait for." {
		t.Errorf("help texts = %q, want the descriptions without their examples", got)
	}
}
