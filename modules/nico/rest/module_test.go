// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nicorest_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/secrets"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

func TestRESTCatalogAndDocumentation(t *testing.T) {
	rt, worker := runtimeWithREST(t, testConfig("https://nico.example.test"))
	count := 0
	for name := range worker.Activities {
		if strings.HasPrefix(name, "nico/rest/") {
			count++
		}
	}
	if got := count; got != 218 {
		t.Fatalf("registered %d activities, want 218", got)
	}
	docs, err := scriptrt.GenerateModuleDocs(rt, scriptrt.MarkdownDocGenerator())
	if err != nil {
		t.Fatal(err)
	}
	text := fmt.Sprint(docs)
	for _, expected := range []string{"nico.rest.get_all_machine", "nico.rest.get_all_site", "nico.rest.Machine", "nico.rest.GetAllMachineRequest", "pageNumber", "pageSize", "orderBy", "page_number", "has_next", "machineCapabilities", "data_hall"} {
		if !strings.Contains(text, expected) {
			t.Errorf("documentation missing %s", expected)
		}
	}
	for _, unexpected := range []string{"nico.rest.pagination", "nico.rest.GetAllMachineParams", "nico.rest.retry_policy", "nico.rest.no_retry", "nico.grpc."} {
		if strings.Contains(text, unexpected) {
			t.Errorf("unexpected binding %s", unexpected)
		}
	}
}

func TestRESTConstructorsPreserveTypesNullAndIntegers(t *testing.T) {
	rt, _ := runtimeWithREST(t, testConfig("https://nico.example.test"))
	repl := scriptrt.NewREPLSession(rt, nil)
	_, _, err := repl.Execute(`machine = nico.rest.Machine(id="machine-1", labels={"rack": "rack-1"})
request = nico.rest.UpdateMachineRequest(machineId=machine.id, body=nico.rest.MachineUpdateRequest(maintenanceMessage=None, labels=machine.labels))`)
	if err != nil {
		t.Fatal(err)
	}
	value, _, err := repl.Execute(`request`)
	if err != nil {
		t.Fatal(err)
	}
	converted, err := scriptrt.FromStarValue(value)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(converted)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"maintenanceMessage":null`) || strings.Contains(string(data), `"setMaintenanceMode"`) {
		t.Fatalf("JSON loses omitted/null distinction: %s", data)
	}
	value, _, err = repl.Execute(`request.body.maintenanceMessage == None and machine.labels["rack"] == "rack-1"`)
	if err != nil || value != starlark.True {
		t.Fatalf("typed nested attributes = %v, %v", value, err)
	}
}

func TestRESTRejectsInvalidArgumentsBeforeScheduling(t *testing.T) {
	rt, _ := runtimeWithREST(t, testConfig("https://nico.example.test"))
	for _, tc := range []struct{ script, want string }{
		{`nico.rest.GetAllMachineRequest(pageNumber=0)`, "outside the allowed range"},
		{`nico.rest.GetAllMachineRequest(pageNumber=21474837)`, "outside the allowed range"},
		{`nico.rest.GetAllMachineRequest(pageSize=0)`, "outside the allowed range"},
		{`nico.rest.GetAllMachineRequest(pageSize=101)`, "outside the allowed range"},
		{`nico.rest.GetAllMachineRequest(orderBy="INVALID")`, "expected one of"},
		{`nico.rest.GetMachineRequest()`, "missing argument"},
		{`nico.rest.GetAllMachineRequest(unknown=True)`, "unexpected keyword"},
		{`nico.rest.get_all_machine(request=nico.rest.GetAllMachineRequest(), pagination={})`, `unknown kwarg "pagination"`},
		{`nico.rest.get_machine(request=nico.rest.GetAllMachineRequest())`, "request must be"},
		{`nico.rest.get_all_machine(request=None)`, "request cannot be None"},
		{`nico.rest.GetAllMachineRequest(includeMetadata="true")`, "expected a bool"},
		{`nico.rest.get_machine(request=nico.rest.GetMachineRequest(machineId="{secret:UNCLOSED"))`, "malformed secret"},
	} {
		t.Run(tc.script, func(t *testing.T) {
			var suite testsuite.WorkflowTestSuite
			suite.SetLogger(temporallog.NewStructuredLogger(slogt.New(t)))
			env := suite.NewTestWorkflowEnvironment()
			attempts := 0
			env.SetOnActivityStartedListener(func(_ *activity.Info, _ context.Context, _ converter.EncodedValues) { attempts++ })
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				_, _, err := scriptrt.NewREPLSession(rt, nil, scriptrt.WithTemporalThreadModifier(ctx)).Execute(tc.script)
				return err
			})
			if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error=%v, want %q", err, tc.want)
			}
			if attempts != 0 {
				t.Fatalf("scheduled %d activities", attempts)
			}
		})
	}
}

func TestRESTWorkflowPaginationAndDirectAuthentication(t *testing.T) {
	for _, count := range []int{0, 1, 5} {
		t.Run(fmt.Sprintf("machines_%d", count), func(t *testing.T) { testRESTWorkflowPagination(t, count) })
	}
}

func TestRESTWorkflowBodySecretsAndNoAutomaticRetries(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/token" {
			fmt.Fprint(w, `{"access_token":"test-token","expires_in":3600}`)
			return
		}
		attempts.Add(1)
		if r.Method != "PATCH" || r.URL.Path != "/v2/org/test-org/nico/machine/machine-1" {
			t.Errorf("wrong method or route")
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body["maintenanceMessage"] != "test-secret-value" {
			t.Errorf("activity did not resolve request secret")
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprint(w, `{"message":"temporarily unavailable"}`)
	}))
	defer server.Close()
	rt, worker := runtimeWithREST(t, testConfig(server.URL))
	logger := slogt.New(t)
	var suite testsuite.WorkflowTestSuite
	suite.SetLogger(temporallog.NewStructuredLogger(logger))
	env := suite.NewTestWorkflowEnvironment()
	manager := secrets.NewManager(map[string]string{"TEST_CREDENTIAL": "test-secret-value"}, logger)
	env.SetContextPropagators([]workflow.ContextPropagator{manager.NewContextPropagator()})
	env.RegisterActivityWithOptions(worker.Activities["nico/rest/update_machine"], activity.RegisterOptions{Name: "nico/rest/update_machine"})
	env.SetOnActivityStartedListener(func(_ *activity.Info, _ context.Context, args converter.EncodedValues) {
		var request struct{ Request map[string]any }
		if err := args.Get(&request); err != nil {
			t.Error(err)
		}
		if request.Request["body"].(map[string]any)["maintenanceMessage"] != "{secret:TEST_CREDENTIAL}" {
			t.Error("resolved secret appeared in activity input")
		}
	})
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		_, _, err := scriptrt.NewREPLSession(rt, nil, scriptrt.WithTemporalThreadModifier(ctx)).Execute(`nico.rest.update_machine(request=nico.rest.UpdateMachineRequest(machineId="machine-1", body=nico.rest.MachineUpdateRequest(maintenanceMessage="{secret:TEST_CREDENTIAL}")))`)
		return err
	})
	if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("error=%v, want HTTP 503", err)
	}
	if attempts.Load() != 1 {
		t.Fatalf("HTTP attempts=%d, want one", attempts.Load())
	}
}

func TestRESTQueuedWriteKeepsSelectedDataHall(t *testing.T) {
	for _, dataHall := range []string{"", "test-hall"} {
		t.Run(fmt.Sprintf("data_hall_%q", dataHall), func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/token" {
					fmt.Fprint(w, `{"access_token":"test-token","expires_in":3600}`)
					return
				}
				fmt.Fprint(w, `{"id":"machine-1"}`)
			}))
			defer server.Close()

			rt, _ := runtimeWithREST(t, testConfig(server.URL))
			changedConfig := testConfig(server.URL)
			changedConfig.DataHalls[0].Cluster = "other-hall"
			_, changedWorker := runtimeWithREST(t, changedConfig)

			var suite testsuite.WorkflowTestSuite
			suite.SetLogger(temporallog.NewStructuredLogger(slogt.New(t)))
			env := suite.NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(changedWorker.Activities["nico/rest/update_machine"], activity.RegisterOptions{Name: "nico/rest/update_machine"})
			attempts := 0
			env.SetOnActivityStartedListener(func(_ *activity.Info, _ context.Context, args converter.EncodedValues) {
				attempts++
				var request struct {
					DataHall string `json:"data_hall"`
				}
				if err := args.Get(&request); err != nil {
					t.Error(err)
				}
				if request.DataHall != "test-hall" {
					t.Errorf("scheduled data hall = %q, want test-hall", request.DataHall)
				}
			})
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				routeArgument := ""
				if dataHall != "" {
					routeArgument = fmt.Sprintf(", data_hall=%q", dataHall)
				}
				script := `nico.rest.update_machine(request=nico.rest.UpdateMachineRequest(machineId="machine-1", body=nico.rest.MachineUpdateRequest(maintenanceMessage="maintenance"))` + routeArgument + `)`
				_, _, err := scriptrt.NewREPLSession(rt, nil, scriptrt.WithTemporalThreadModifier(ctx)).Execute(script)
				return err
			})
			if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), `unknown data hall "test-hall"`) {
				t.Fatalf("error = %v, want rejection of the removed connection", err)
			}
			if attempts != 1 || requests.Load() != 0 {
				t.Fatalf("activity attempts = %d, HTTP requests = %d; want one attempt without contacting the replacement connection", attempts, requests.Load())
			}
		})
	}
}

func TestRESTCompletionPages(t *testing.T) {
	runtime, _ := runtimeWithREST(t, testConfig("https://nico.example.test"))
	docs, err := scriptrt.GenerateModuleDocs(runtime, scriptrt.JSONDocGenerator())
	if err != nil {
		t.Fatalf("GenerateModuleDocs() error = %v", err)
	}
	// Use the same encoding as REPL query results, including JSON string escaping.
	const maximumBytes = 2_000_000
	payloadSize := func(raw string) int {
		t.Helper()
		payloads, payloadErr := converter.GetDefaultDataConverter().ToPayloads(raw)
		if payloadErr != nil {
			t.Fatalf("ToPayloads() error = %v", payloadErr)
		}
		return payloads.Size()
	}
	t.Logf("Unpaginated NICo completion payload: %d bytes", payloadSize(docs))
	var expected scriptrt.StarDocs
	if decodeErr := json.Unmarshal([]byte(docs), &expected); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	repl := scriptrt.NewREPLSession(runtime, nil)
	index, err := repl.GetCompletions()
	if err != nil {
		t.Fatalf("GetCompletions() error = %v", err)
	}
	if size := payloadSize(index); size > maximumBytes {
		t.Errorf("completion index is %d bytes, exceeds budget of %d", size, maximumBytes)
	}
	for _, want := range expected {
		if want.Name == "" {
			continue
		}
		var got scriptrt.StarModuleDoc
		cursor, pages := 0, 0
		for {
			raw, err := repl.GetModuleCompletions(want.Name, cursor)
			if err != nil {
				t.Fatalf("GetModuleCompletions(%q, %d) error = %v", want.Name, cursor, err)
			}
			size := payloadSize(raw)
			t.Logf("%s completion page %d: %d bytes", want.Name, pages+1, size)
			if size > maximumBytes {
				t.Errorf("%s page %d is %d bytes, exceeds budget of %d", want.Name, pages+1, size, maximumBytes)
			}
			var page scriptrt.StarModuleDocPage
			if err := json.Unmarshal([]byte(raw), &page); err != nil {
				t.Fatal(err)
			}
			if pages == 0 {
				got = page.StarModuleDoc
			} else {
				got.Constants = append(got.Constants, page.Constants...)
				got.Functions = append(got.Functions, page.Functions...)
				got.Types = append(got.Types, page.Types...)
			}
			pages++
			if page.NextCursor == nil {
				break
			}
			if *page.NextCursor <= cursor {
				t.Fatalf("%s cursor did not advance: %d -> %d", want.Name, cursor, *page.NextCursor)
			}
			cursor = *page.NextCursor
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s completion pages differ from the full documentation", want.Name)
		}
		if want.Name == "nico" && payloadSize(docs) > maximumBytes && pages < 2 {
			t.Error("full REST documentation did not exercise multiple completion pages")
		}
	}
}

func TestRESTCoexistsWithLegacyAndGRPCBindings(t *testing.T) {
	worker := workertest.NewRecordingWorker()
	cfg := &nico.ModuleConfig{
		Org:                 "test-org",
		SSATokenURL:         "https://auth.example.test/token",
		ClientID:            "test-client",
		ClientSecret:        "test-credential",
		AdminGRPCAuthority:  "core.example.test",
		AdminClientCertPath: "/run/secrets/client.crt",
		AdminClientKeyPath:  "/run/secrets/client.key",
		AdminRootCAPath:     "/run/secrets/ca.crt",
		DataHalls:           []nico.DataHallConfig{{Cluster: "test-hall", RESTBaseURL: "https://nico.example.test", AdminGRPCAddr: "core.example.test:443"}},
	}
	module, err := nico.NewModule(cfg, worker)
	if err != nil {
		t.Fatal(err)
	}
	defer module.Close()
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(scriptrt.WithModule("nico", module)))
	repl := scriptrt.NewREPLSession(rt, nil)
	value, _, err := repl.Execute(`type(nico.grpc.Machine()) == "nico.grpc.Machine" and type(nico.rest.Machine()) == "nico.rest.Machine"`)
	if err != nil || value != starlark.True {
		t.Fatalf("independent namespaces=%v, %v", value, err)
	}
	for _, name := range []string{"nico/rest/get_all_machine", "nico/grpc/version", "nico/list_machines"} {
		if _, ok := worker.Activities[name]; !ok {
			t.Errorf("missing activity %s", name)
		}
	}
}

func testConfig(baseURL string) *nico.ModuleConfig {
	return &nico.ModuleConfig{
		Org:          "test-org",
		SSATokenURL:  baseURL + "/token",
		ClientID:     "test-client",
		ClientSecret: "test-credential",
		DataHalls:    []nico.DataHallConfig{{Cluster: "test-hall", RESTBaseURL: baseURL}},
	}
}

func runtimeWithREST(t *testing.T, cfg *nico.ModuleConfig) (*scriptrt.Runtime, *workertest.RecordingWorker) {
	t.Helper()
	worker := workertest.NewRecordingWorker()
	module, err := nico.NewModule(cfg, worker)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := module.Close(); err != nil {
			t.Error(err)
		}
	})
	return scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(scriptrt.WithModule("nico", module))), worker
}

func testRESTWorkflowPagination(t *testing.T, machineCount int) {
	t.Helper()
	var mints, calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/token" {
			user, password, ok := r.BasicAuth()
			if !ok || user != "test-client" || password != "test-credential" {
				t.Errorf("invalid OAuth credentials")
			}
			mints.Add(1)
			fmt.Fprint(w, `{"access_token":"test-token","token_type":"Bearer","expires_in":3600}`)
			return
		}
		calls.Add(1)
		if r.URL.Path != "/v2/org/test-org/nico/machine" || r.Header.Get("Authorization") != "Bearer test-token" {
			http.Error(w, "invalid direct route or authorization", 400)
			return
		}
		if r.URL.Query().Get("siteId") != "site-1" || r.URL.Query().Get("includeMetadata") != "false" || r.URL.Query().Get("pageSize") != "1" || r.URL.Query().Get("orderBy") != "ID_ASC" {
			t.Errorf("unexpected query: %s", r.URL.RawQuery)
		}
		page := r.URL.Query().Get("pageNumber")
		w.Header().Set("X-Pagination", fmt.Sprintf(`{"pageNumber":%s,"pageSize":1,"total":%d,"orderBy":"ID_ASC"}`, page, machineCount))
		if machineCount == 0 {
			fmt.Fprint(w, `[]`)
			return
		}
		// This integer must survive HTTP decoding, Temporal conversion, and typed attribute access.
		fmt.Fprintf(w, `[{"id":"machine-%s","siteId":"site-1","machineCapabilities":[{"type":"CPU","count":9007199254740993}]}]`, page)
	}))
	defer server.Close()
	rt, worker := runtimeWithREST(t, testConfig(server.URL))
	var suite testsuite.WorkflowTestSuite
	suite.SetLogger(temporallog.NewStructuredLogger(slogt.New(t)))
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(worker.Activities["nico/rest/get_all_machine"], activity.RegisterOptions{Name: "nico/rest/get_all_machine"})
	env.ExecuteWorkflow(func(ctx workflow.Context) (string, error) {
		repl := scriptrt.NewREPLSession(rt, nil, scriptrt.WithTemporalThreadModifier(ctx))
		_, _, err := repl.Execute(`def list_ids():
    first_request = nico.rest.GetAllMachineRequest(
        siteId="site-1", includeMetadata=False, pageNumber=1, pageSize=1, orderBy="ID_ASC",
    )
    page = nico.rest.get_all_machine(request=first_request)
    machines = list(page.data)

    total_pages = (page.pagination.total + page.pagination.page_size - 1) // page.pagination.page_size
    for number in range(page.pagination.page_number + 1, total_pages + 1):
        if not page.pagination.has_next:
            break
        page = nico.rest.get_all_machine(
            request=nico.rest.GetAllMachineRequest(
                siteId="site-1", includeMetadata=False,
                pageNumber=number, pageSize=page.pagination.page_size, orderBy="ID_ASC",
            ),
        )
        machines.extend(page.data)

    if first_request.pageNumber != 1 or first_request.pageSize != 1 or first_request.orderBy != "ID_ASC":
        fail("pagination changed the original request")

    ids = []
    for machine in machines:
        if machine.machineCapabilities[0].count != 9007199254740993:
            fail("integer precision was lost")
        ids.append(machine.id)
    return ",".join(ids)
`)
		if err != nil {
			return "", err
		}
		value, _, err := repl.Execute(`list_ids()`)
		if err != nil {
			return "", err
		}
		result, _ := starlark.AsString(value)
		return result, nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var result string
	expectedIDs := make([]string, machineCount)
	for i := range machineCount {
		expectedIDs[i] = "machine-" + strconv.Itoa(i+1)
	}
	if err := env.GetWorkflowResult(&result); err != nil || result != strings.Join(expectedIDs, ",") {
		t.Fatalf("result=%s, %v; want %v", result, err, expectedIDs)
	}
	if calls.Load() != int32(max(1, machineCount)) || mints.Load() != 1 {
		t.Fatalf("REST calls=%d token mints=%d", calls.Load(), mints.Load())
	}
}
