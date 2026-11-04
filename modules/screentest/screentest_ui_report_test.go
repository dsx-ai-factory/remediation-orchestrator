// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	htmlparser "golang.org/x/net/html"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

type mockReportStore struct {
	result   *results.GetResultsBySummaryIDResult
	err      error
	lastOpts results.GetResultsBySummaryIDArgs
}

func (s *mockReportStore) GetResultsBySummaryIDPaginated(_ context.Context, opts results.GetResultsBySummaryIDArgs) (*results.GetResultsBySummaryIDResult, error) {
	s.lastOpts = opts
	return s.result, s.err
}

func TestReportTestDetailsProviderGetData(t *testing.T) {
	start := time.Now().Add(-90 * time.Second)
	end := time.Now()

	failedRow := &results.ScreentestRunResult{}
	failedRow.TestName = "failed-test"
	failedRow.Status = results.StatusFailed
	failedRow.RetryCount = 2
	failedRow.StartTime = &start
	failedRow.EndTime = &end

	passedRow := &results.ScreentestRunResult{}
	passedRow.TestName = "passed-test"
	passedRow.Status = results.StatusPassed

	erroredRow := &results.ScreentestRunResult{}
	erroredRow.TestName = "errored-test"
	erroredRow.Status = results.StatusErrored
	erroredRow.RetryCount = 1

	store := &mockReportStore{
		result: &results.GetResultsBySummaryIDResult{
			Rows:       []*results.ScreentestRunResult{failedRow, passedRow, erroredRow},
			TotalCount: 3,
		},
	}

	provider := &reportTestDetailsProvider{
		store:     store,
		summaryID: 42,
	}

	data, err := provider.GetData(context.Background(), htmlutil.TableRequest{
		Page:     1,
		PageSize: 25,
		Filters:  map[string]string{},
	})
	if err != nil {
		t.Fatalf("GetData returned error: %v", err)
	}

	if store.lastOpts.SummaryID != 42 {
		t.Fatalf("expected SummaryID=42, got %d", store.lastOpts.SummaryID)
	}
	if data.TotalItems != 3 {
		t.Fatalf("expected TotalItems=3, got %d", data.TotalItems)
	}
	if len(data.Rows) != 3 {
		t.Fatalf("expected 3 rows, got %d", len(data.Rows))
	}

	firstRow := data.Rows[0].(map[string]any)
	if firstRow[results.ColNotes] != reportFailureAnalysisText {
		t.Fatalf("expected notes %q, got %v", reportFailureAnalysisText, firstRow[results.ColNotes])
	}
	if firstRow[results.ColDuration] == "" {
		t.Fatalf("expected non-empty duration for row with start/end times")
	}

	secondRow := data.Rows[1].(map[string]any)
	if secondRow[results.ColNotes] != "" {
		t.Fatalf("expected empty notes for passed row, got %v", secondRow[results.ColNotes])
	}
	if secondRow[results.ColDuration] != "" {
		t.Fatalf("expected empty duration when start/end not set, got %v", secondRow[results.ColDuration])
	}

	thirdRow := data.Rows[2].(map[string]any)
	if thirdRow[results.ColNotes] != reportFailureAnalysisText {
		t.Fatalf("expected notes %q for errored row, got %v", reportFailureAnalysisText, thirdRow[results.ColNotes])
	}
}

func TestReportTestDetailsProviderGetDataReturnsWrappedError(t *testing.T) {
	store := &mockReportStore{err: fmt.Errorf("db unavailable")}

	provider := &reportTestDetailsProvider{
		store:     store,
		summaryID: 7,
	}

	_, err := provider.GetData(context.Background(), htmlutil.TableRequest{
		Page:     1,
		PageSize: 25,
		Filters:  map[string]string{},
	})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "summary 7: failed to get test results") {
		t.Fatalf("expected wrapped error message with summary ID, got: %v", err)
	}
}

func TestReportTestDetailsProviderSortAndFilterPassthrough(t *testing.T) {
	store := &mockReportStore{
		result: &results.GetResultsBySummaryIDResult{
			Rows:       []*results.ScreentestRunResult{},
			TotalCount: 0,
		},
	}

	provider := &reportTestDetailsProvider{
		store:     store,
		summaryID: 99,
	}

	_, err := provider.GetData(context.Background(), htmlutil.TableRequest{
		Page:       3,
		PageSize:   10,
		SortColumn: results.ColDuration,
		SortDir:    htmlutil.SortDesc,
		Filters: map[string]string{
			results.ColStatus:   "FAILED",
			results.ColTestName: "gpu_burn",
		},
	})
	if err != nil {
		t.Fatalf("GetData returned error: %v", err)
	}

	opts := store.lastOpts
	if opts.SummaryID != 99 {
		t.Errorf("SummaryID = %d, want 99", opts.SummaryID)
	}
	if opts.SortColumn != results.ColDuration {
		t.Errorf("SortColumn = %q, want %q", opts.SortColumn, results.ColDuration)
	}
	if opts.SortDir != "desc" {
		t.Errorf("SortDir = %q, want %q", opts.SortDir, "desc")
	}
	if opts.StatusFilter != "FAILED" {
		t.Errorf("StatusFilter = %q, want %q", opts.StatusFilter, "FAILED")
	}
	if opts.TestName != "gpu_burn" {
		t.Errorf("TestName = %q, want %q", opts.TestName, "gpu_burn")
	}
	if opts.Page != 3 {
		t.Errorf("Page = %d, want 3", opts.Page)
	}
	if opts.PageSize != 10 {
		t.Errorf("PageSize = %d, want 10", opts.PageSize)
	}
}

func TestReportTestDetailsProviderInvalidStatusFilterReturnsError(t *testing.T) {
	store := &mockReportStore{
		err: fmt.Errorf("%w: %q", results.ErrInvalidStatusFilter, "BOGUS"),
	}

	provider := &reportTestDetailsProvider{
		store:     store,
		summaryID: 1,
	}

	_, err := provider.GetData(context.Background(), htmlutil.TableRequest{
		Page:     1,
		PageSize: 25,
		Filters: map[string]string{
			results.ColStatus: "BOGUS",
		},
	})
	if err == nil {
		t.Fatal("expected error for invalid status filter, got nil")
	}
	if !strings.Contains(err.Error(), "BOGUS") {
		t.Errorf("error should mention invalid value, got: %v", err)
	}
}

// ---------------------------------------------------------------------------
// SNST matrix provider tests
// ---------------------------------------------------------------------------

func buildTestMatrix() *NodeTestMatrix {
	return &NodeTestMatrix{
		Nodes: []string{"node-001", "node-002", "node-003"},
		Tests: []string{"gpu_burn", "mem_check", "pcie_test"},
		Cells: map[string]map[string]CellData{
			"node-001": {
				"gpu_burn":  {HostStatus: results.StatusPassed},
				"mem_check": {HostStatus: results.StatusPassed},
				"pcie_test": {HostStatus: results.StatusPassed},
			},
			"node-002": {
				"gpu_burn":  {HostStatus: results.StatusPassed},
				"mem_check": {HostStatus: results.StatusFailed},
				"pcie_test": {HostStatus: results.StatusPassed},
			},
			"node-003": {
				"gpu_burn":  {HostStatus: results.StatusFailed},
				"mem_check": {HostStatus: results.StatusFailed},
				"pcie_test": {HostStatus: results.StatusSkipped},
			},
		},
		Runs: map[string]map[string][]CellData{
			"node-001": {
				"gpu_burn":  {{HostStatus: results.StatusPassed}},
				"mem_check": {{HostStatus: results.StatusPassed}},
				"pcie_test": {{HostStatus: results.StatusPassed}},
			},
			"node-002": {
				"gpu_burn":  {{HostStatus: results.StatusPassed}},
				"mem_check": {{HostStatus: results.StatusFailed}},
				"pcie_test": {{HostStatus: results.StatusPassed}},
			},
			"node-003": {
				"gpu_burn":  {{HostStatus: results.StatusFailed}},
				"mem_check": {{HostStatus: results.StatusFailed}},
				"pcie_test": {{HostStatus: results.StatusSkipped}},
			},
		},
		NodePassed: map[string]bool{
			"node-001": true,
			"node-002": false,
			"node-003": false,
		},
	}
}

func TestSNSTMatrixProviderGetData(t *testing.T) {
	matrix := buildTestMatrix()
	provider := &snstMatrixProvider{matrix: matrix}

	data, err := provider.GetData(context.Background(), htmlutil.TableRequest{
		Page: 1, PageSize: 25, Filters: map[string]string{},
	})
	if err != nil {
		t.Fatalf("GetData returned error: %v", err)
	}
	if data.TotalItems != 3 {
		t.Fatalf("expected TotalItems=3, got %d", data.TotalItems)
	}
	if len(data.Rows) != 3 {
		t.Fatalf("expected 3 rows, got %d", len(data.Rows))
	}

	row := data.Rows[0].(map[string]any)
	if row[snstColHostname] != "node-001" {
		t.Errorf("first row hostname = %v, want node-001", row[snstColHostname])
	}
	if cv, ok := row["gpu_burn"].(snstCellValue); !ok || len(cv.Runs) != 1 || cv.Runs[0].HostStatus != results.StatusPassed {
		t.Errorf("node-001 gpu_burn = %v, want single PASSED run", row["gpu_burn"])
	}
}

func TestSNSTMatrixProviderHostnameFilter(t *testing.T) {
	matrix := buildTestMatrix()
	provider := &snstMatrixProvider{matrix: matrix}

	data, err := provider.GetData(context.Background(), htmlutil.TableRequest{
		Page: 1, PageSize: 25,
		Filters: map[string]string{snstColHostname: "003"},
	})
	if err != nil {
		t.Fatalf("GetData returned error: %v", err)
	}
	if data.TotalItems != 1 {
		t.Fatalf("expected 1 filtered row, got %d", data.TotalItems)
	}
	row := data.Rows[0].(map[string]any)
	if row[snstColHostname] != "node-003" {
		t.Errorf("hostname = %v, want node-003", row[snstColHostname])
	}
}

func TestSNSTMatrixProviderNodeStatusFilter(t *testing.T) {
	matrix := buildTestMatrix()
	provider := &snstMatrixProvider{matrix: matrix}

	data, err := provider.GetData(context.Background(), htmlutil.TableRequest{
		Page: 1, PageSize: 25,
		Filters: map[string]string{snstColNodeStatus: "failed"},
	})
	if err != nil {
		t.Fatalf("GetData returned error: %v", err)
	}
	if data.TotalItems != 2 {
		t.Fatalf("expected 2 failed nodes, got %d", data.TotalItems)
	}
}

func TestSNSTMatrixProviderInvalidNodeStatusFilter(t *testing.T) {
	matrix := buildTestMatrix()
	provider := &snstMatrixProvider{matrix: matrix}

	_, err := provider.GetData(context.Background(), htmlutil.TableRequest{
		Page: 1, PageSize: 25,
		Filters: map[string]string{snstColNodeStatus: "BOGUS"},
	})
	if err == nil {
		t.Fatal("expected error for invalid node_status filter, got nil")
	}
	if !strings.Contains(err.Error(), "BOGUS") {
		t.Errorf("error should mention invalid value, got: %v", err)
	}
}

func TestSNSTMatrixProviderInvalidTestColumnFilter(t *testing.T) {
	matrix := buildTestMatrix()
	provider := &snstMatrixProvider{matrix: matrix}

	_, err := provider.GetData(context.Background(), htmlutil.TableRequest{
		Page: 1, PageSize: 25,
		Filters: map[string]string{"gpu_burn": "NOT_A_STATUS"},
	})
	if err == nil {
		t.Fatal("expected error for invalid test column filter, got nil")
	}
	if !strings.Contains(err.Error(), "NOT_A_STATUS") {
		t.Errorf("error should mention invalid value, got: %v", err)
	}
}

func TestSNSTMatrixProviderSortByTestColumn(t *testing.T) {
	matrix := buildTestMatrix()
	provider := &snstMatrixProvider{matrix: matrix}

	data, err := provider.GetData(context.Background(), htmlutil.TableRequest{
		Page: 1, PageSize: 25,
		SortColumn: "gpu_burn", SortDir: htmlutil.SortDesc,
		Filters: map[string]string{},
	})
	if err != nil {
		t.Fatalf("GetData returned error: %v", err)
	}
	firstRow := data.Rows[0].(map[string]any)
	if cv, ok := firstRow["gpu_burn"].(snstCellValue); !ok || len(cv.Runs) != 1 || cv.Runs[0].HostStatus != results.StatusPassed {
		t.Errorf("expected PASSED first when sorting gpu_burn desc, got %v", firstRow["gpu_burn"])
	}
}

func TestSNSTMatrixProviderPagination(t *testing.T) {
	matrix := buildTestMatrix()
	provider := &snstMatrixProvider{matrix: matrix}

	data, err := provider.GetData(context.Background(), htmlutil.TableRequest{
		Page: 2, PageSize: 2, Filters: map[string]string{},
	})
	if err != nil {
		t.Fatalf("GetData returned error: %v", err)
	}
	if data.TotalItems != 3 {
		t.Fatalf("expected TotalItems=3, got %d", data.TotalItems)
	}
	if len(data.Rows) != 1 {
		t.Fatalf("expected 1 row on page 2, got %d", len(data.Rows))
	}
}

func TestCreateSNSTMatrixTable(t *testing.T) {
	matrix := buildTestMatrix()
	m := &Module{logger: slogt.New(t), config: &ModuleConfig{CorrectionCaptureEnabled: true}}

	table, err := m.createSNSTMatrixTable("test-workflow-id", matrix, nil, nil)
	if err != nil {
		t.Fatalf("createSNSTMatrixTable returned error: %v", err)
	}
	if table == nil {
		t.Fatal("expected non-nil table")
	}
}

func TestRenderSNSTMatrixTableHTML(t *testing.T) {
	matrix := buildTestMatrix()
	m := &Module{logger: slogt.New(t), config: &ModuleConfig{CorrectionCaptureEnabled: true}}

	html, err := m.renderSNSTMatrixTableHTML(context.Background(), "test-wf", matrix, nil)
	if err != nil {
		t.Fatalf("renderSNSTMatrixTableHTML returned error: %v", err)
	}
	if html == "" {
		t.Fatal("expected non-empty HTML")
	}
	htmlStr := string(html)
	if !strings.Contains(htmlStr, "node-001") {
		t.Error("HTML should contain node-001")
	}
	if !strings.Contains(htmlStr, "gpu_burn") {
		t.Error("HTML should contain test name gpu_burn")
	}
	if !strings.Contains(htmlStr, "Node Health Matrix") {
		t.Error("HTML should contain table title")
	}
}

func TestSNSTMatrixMultiRunCollapsesAndExpands(t *testing.T) {
	matrix := &NodeTestMatrix{
		Nodes: []string{"node-001"},
		Tests: []string{"healthcheck"},
		Cells: map[string]map[string]CellData{
			"node-001": {"healthcheck": {HostStatus: results.StatusFailed}},
		},
		Runs: map[string]map[string][]CellData{
			"node-001": {"healthcheck": {
				{HostStatus: results.StatusPassed, ArtifactPath: "runs/x/logs-healthcheck/results.json", ResultID: 11},
				{HostStatus: results.StatusFailed, ArtifactPath: "runs/x/logs-healthcheck-final/results.json", ResultID: 22},
			}},
		},
		NodePassed: map[string]bool{"node-001": false},
	}

	m := &Module{logger: slogt.New(t), config: &ModuleConfig{CorrectionCaptureEnabled: true}}
	html, err := m.renderSNSTMatrixTableHTML(context.Background(), "wf-group", matrix, nil)
	if err != nil {
		t.Fatalf("renderSNSTMatrixTableHTML returned error: %v", err)
	}
	htmlStr := string(html)
	if !strings.Contains(htmlStr, "<nve-toggletip") || !strings.Contains(htmlStr, "popovertarget=") {
		t.Error("multi-run cell should use a toggletip popover")
	}
	if !strings.Contains(htmlStr, "healthcheck ×2") {
		t.Errorf("column header should show the group size, got: %s", htmlStr)
	}
	if !strings.Contains(htmlStr, ">Fail<") {
		t.Error("trigger badge should show worst status")
	}
	if !strings.Contains(htmlStr, `/screen-test/results/11/artifacts"`) || !strings.Contains(htmlStr, `/screen-test/results/22/artifacts"`) {
		t.Error("each run should have its own download link")
	}
	if !strings.Contains(htmlStr, "/screen-test/results/11/artifacts/view") || !strings.Contains(htmlStr, "/screen-test/results/22/artifacts/view") {
		t.Error("each run's badge should link to the inline view")
	}
	if !strings.Contains(htmlStr, ">healthcheck<") {
		t.Error("expanded rows should label each run with the test name")
	}
	if !strings.Contains(htmlStr, "2 test runs") {
		t.Error("subtitle should report total run count")
	}
}

func TestSNSTMatrixSingleRunArtifactLinks(t *testing.T) {
	matrix := &NodeTestMatrix{
		Nodes: []string{"node-001", "node-002"},
		Tests: []string{"gpu_burn"},
		Cells: map[string]map[string]CellData{
			"node-001": {"gpu_burn": {HostStatus: results.StatusPassed}},
			"node-002": {"gpu_burn": {HostStatus: results.StatusPassed}},
		},
		Runs: map[string]map[string][]CellData{
			"node-001": {"gpu_burn": {{HostStatus: results.StatusPassed, ArtifactPath: "runs/x/gpu_burn/results.json", ResultID: 7}}},
			"node-002": {"gpu_burn": {{HostStatus: results.StatusPassed}}},
		},
		NodePassed: map[string]bool{"node-001": true, "node-002": true},
	}

	m := &Module{logger: slogt.New(t), config: &ModuleConfig{CorrectionCaptureEnabled: true}}
	html, err := m.renderSNSTMatrixTableHTML(context.Background(), "wf-single", matrix, nil)
	if err != nil {
		t.Fatalf("renderSNSTMatrixTableHTML returned error: %v", err)
	}
	htmlStr := string(html)
	if !strings.Contains(htmlStr, "/screen-test/results/7/artifacts/view") {
		t.Error("single-run cell with an artifact should link its badge to the inline view")
	}
	if !strings.Contains(htmlStr, `/screen-test/results/7/artifacts"`) {
		t.Error("single-run cell with an artifact should keep the download icon")
	}
	if strings.Contains(htmlStr, "node-002") && strings.Count(htmlStr, "/artifacts/view") != 1 {
		t.Errorf("only the cell with an artifact should have a view link, got %d", strings.Count(htmlStr, "/artifacts/view"))
	}
}

func TestSNSTSubRowsRenderWithRequestedPage(t *testing.T) {
	matrix := &NodeTestMatrix{Tests: []string{"mem_check"}}
	analyses := make(map[string][]failureAnalysisView)
	for i := range 400 {
		matrix.Nodes = append(matrix.Nodes, fmt.Sprintf("node-%03d", i))
	}
	m := &Module{config: &ModuleConfig{}}
	table, err := m.createSNSTMatrixTable("wf-paged", matrix, nil, analyses)
	if err != nil {
		t.Fatal(err)
	}
	// Adding analysis after construction distinguishes lazy rendering from a cached subrow map.
	for i, hostname := range matrix.Nodes {
		analyses[hostname] = []failureAnalysisView{{FailureID: int64(i + 1), Pending: hostname}}
	}
	request := httptest.NewRequest(http.MethodGet, "/?page=2&page_size=25", nil)
	rendered, err := table.RenderWithRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	var got, want []string
	for _, slot := range reportElements(parseReportHTML(t, string(rendered)), "data-role", "prism-category") {
		id, _ := reportAttribute(slot, "data-failure-id")
		got = append(got, id)
	}
	for id := 26; id <= 50; id++ {
		want = append(want, fmt.Sprint(id))
	}
	if !slices.Equal(got, want) {
		t.Errorf("page 2 failure IDs = %v, want %v", got, want)
	}
}

func buildTestMatrixWithClassifications() (*NodeTestMatrix, map[string]map[string]failureCategoryDisplay) {
	return buildTestMatrix(), map[string]map[string]failureCategoryDisplay{
		"node-002": {"mem_check": {FailureID: 101, Category: ClassificationCategoryNetwork}},
		"node-003": {"gpu_burn": {FailureID: 102, Category: ClassificationCategoryGPU}},
	}
}

// TestSNSTMatrixProvider_ChipCategoryInCellValue asserts that snstMatrixProvider
// embeds the correct category string in the cell value for a classified failed cell.
func TestSNSTMatrixProvider_ChipCategoryInCellValue(t *testing.T) {
	matrix, classMap := buildTestMatrixWithClassifications()
	provider := &snstMatrixProvider{matrix: matrix, classifications: classMap}

	data, err := provider.GetData(context.Background(), htmlutil.TableRequest{
		Page: 1, PageSize: 25, Filters: map[string]string{},
	})
	if err != nil {
		t.Fatalf("GetData: %v", err)
	}

	var node002Row map[string]any
	for _, r := range data.Rows {
		row := r.(map[string]any)
		if row[snstColHostname] == "node-002" {
			node002Row = row
			break
		}
	}
	if node002Row == nil {
		t.Fatal("node-002 row not found")
	}

	cv, ok := node002Row["mem_check"].(snstCellValue)
	if !ok {
		t.Fatalf("mem_check value is %T, want snstCellValue", node002Row["mem_check"])
	}
	if want := (failureCategoryDisplay{FailureID: 101, Category: ClassificationCategoryNetwork}); cv.Classification != want {
		t.Errorf("mem_check classification = %+v, want %+v", cv.Classification, want)
	}
	cvPass, ok := node002Row["gpu_burn"].(snstCellValue)
	if !ok {
		t.Fatalf("gpu_burn value is %T, want snstCellValue", node002Row["gpu_burn"])
	}
	if cvPass.Classification.Category != "" {
		t.Errorf("passing cell gpu_burn Category = %q, want empty", cvPass.Classification.Category)
	}
}

// TestRenderSNSTMatrixTableHTML_ChipOnFailedCell verifies that the rendered HTML
// contains an nve-badge chip for a classified failed cell.
func TestRenderSNSTMatrixTableHTML_ChipOnFailedCell(t *testing.T) {
	matrix, classMap := buildTestMatrixWithClassifications()
	m := &Module{logger: slogt.New(t), config: &ModuleConfig{CorrectionCaptureEnabled: true}}

	html, err := m.renderSNSTMatrixTableHTML(context.Background(), "wf-chips", matrix, classMap)
	if err != nil {
		t.Fatalf("renderSNSTMatrixTableHTML: %v", err)
	}
	htmlStr := string(html)

	if !strings.Contains(htmlStr, ">NETWORK<") {
		t.Error("expected NETWORK chip in rendered HTML")
	}
	if !strings.Contains(htmlStr, ">GPU<") {
		t.Error("expected GPU chip in rendered HTML")
	}
	networkCount := strings.Count(htmlStr, ">NETWORK<")
	if networkCount != 1 {
		t.Errorf("expected exactly 1 NETWORK chip, got %d", networkCount)
	}
	gpuCount := strings.Count(htmlStr, ">GPU<")
	if gpuCount != 1 {
		t.Errorf("expected exactly 1 GPU chip, got %d", gpuCount)
	}
}

// TestRenderSNSTMatrixTableHTML_NoChipWithoutClassifications confirms that
// nil classifications produces valid output with no category chips.
func TestRenderSNSTMatrixTableHTML_NoChipWithoutClassifications(t *testing.T) {
	matrix := buildTestMatrix()
	m := &Module{logger: slogt.New(t), config: &ModuleConfig{CorrectionCaptureEnabled: true}}

	html, err := m.renderSNSTMatrixTableHTML(context.Background(), "wf-baseline", matrix, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if html == "" {
		t.Fatal("expected non-empty HTML")
	}
	htmlStr := string(html)
	for _, cat := range []string{"NETWORK", "GPU", "MEMORY", "HEALTH", "INFRA", "SW", "UNKNOWN"} {
		if strings.Contains(htmlStr, ">"+cat+"<") {
			t.Errorf("unexpected category chip %q in nil-classifications render", cat)
		}
	}
}

// TestSNSTMatrixMultiRun_ChipAppearsOnce confirms that a multi-run cell with a classification gets exactly one chip.
func TestSNSTMatrixMultiRun_ChipAppearsOnce(t *testing.T) {
	matrix := &NodeTestMatrix{
		Nodes: []string{"host-a01"},
		Tests: []string{"healthcheck"},
		Cells: map[string]map[string]CellData{
			"host-a01": {"healthcheck": {HostStatus: results.StatusFailed}},
		},
		Runs: map[string]map[string][]CellData{
			"host-a01": {"healthcheck": {
				{HostStatus: results.StatusPassed, ArtifactPath: "p1/results.json", ResultID: 11},
				{HostStatus: results.StatusFailed, ArtifactPath: "p2/results.json", ResultID: 22},
			}},
		},
		NodePassed: map[string]bool{"host-a01": false},
	}
	classMap := map[string]map[string]failureCategoryDisplay{
		"host-a01": {"healthcheck": {FailureID: 103, Category: ClassificationCategoryHealth}},
	}

	m := &Module{logger: slogt.New(t), config: &ModuleConfig{CorrectionCaptureEnabled: true}}
	html, err := m.renderSNSTMatrixTableHTML(context.Background(), "wf-multi", matrix, classMap)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	root := parseReportHTML(t, string(html))
	slot := reportElement(t, root, "data-testid", "prism-category-snst-matrix-103")
	label := reportElement(t, slot, "data-category-label", "")
	if got := reportText(label); got != "HEALTH" {
		t.Errorf("multi-run category = %q, want HEALTH", got)
	}
}

func TestRenderTestDetailsTableHTML(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	store := results.NewStore(db, nil)

	nodeStatus := results.StatusPassed
	parsed := &parser.ParsedResult{
		Summary: &parser.ParsedSummary{
			RunID:         "render-test-run",
			TestTimestamp: time.Now(),
			SchemaVersion: "1.0.1",
			TestType:      results.TestTypeSNST,
			ResultPath:    "s3://bucket/render-test/results.json",
			OverallPassed: false,
			TotalTests:    1,
			PassedTests:   0,
			FailedTests:   1,
		},
		Results: []*parser.ParsedTest{
			{
				TestName: "gpu_burn_check",
				Status:   results.StatusFailed,
				Nodes:    []parser.ParsedNode{{Hostname: "node-001", HostStatus: &nodeStatus}},
				Failures: []parser.ParsedFailure{{TestName: "gpu_burn_check", ErrorMessage: "GPU temp exceeded"}},
			},
		},
	}

	summaryID, err := store.StoreResult(context.Background(), parsed)
	if err != nil {
		t.Fatalf("StoreResult failed: %v", err)
	}

	m := &Module{
		logger:       slogt.New(t),
		resultsStore: store,
	}

	html, err := m.renderTestDetailsTableHTML(context.Background(), &reportTestDetailsTableParams{
		SummaryID:  summaryID,
		WorkflowID: "wf-seed-render-test",
		TestType:   results.TestTypeSNST,
	})
	if err != nil {
		t.Fatalf("renderTestDetailsTableHTML returned error: %v", err)
	}
	if html == "" {
		t.Fatal("expected non-empty HTML output")
	}
	if !strings.Contains(string(html), "gpu_burn_check") {
		t.Error("rendered HTML should contain the test name")
	}
	// Non-MNST summaries do not get Test Name column links yet.
	if strings.Contains(string(html), "/screen-test/report/wf-seed-render-test/"+results.TestTypeMNST+"/") {
		t.Error("SNST table should not link test names to MNST report paths")
	}
}

func TestBuildNodeDataSurfacesPrismProvenance(t *testing.T) {
	agent := results.ClassifierSourceAgent
	desc := "NCCL bandwidth below threshold"
	shadowCat := "GPU"
	report := &results.ScreenTestResultReport{
		Failures: []*results.ScreentestTestFailure{{ID: 1}, {ID: 2}},
	}
	classByID := map[int64]*results.FailureClassification{
		1: {FailureID: 1, Source: &agent, Description: &desc, ShadowAgentCategory: &shadowCat},
	}

	data := buildNodeData(report, classByID)
	if len(data.Failures) != 2 {
		t.Fatalf("expected 2 failure rows, got %d", len(data.Failures))
	}

	// Classified failure surfaces PRISM provenance.
	f0 := data.Failures[0]
	if f0.ClassifierSource != results.ClassifierSourceAgent {
		t.Errorf("ClassifierSource = %q, want agent", f0.ClassifierSource)
	}
	if f0.PrismReasoning != desc {
		t.Errorf("PrismReasoning = %q, want the evidence sentence", f0.PrismReasoning)
	}
	if f0.ShadowVerdict != shadowCat {
		t.Errorf("ShadowVerdict = %q, want GPU", f0.ShadowVerdict)
	}

	// Unclassified failure leaves the provenance columns at naDisplay.
	f1 := data.Failures[1]
	if f1.ClassifierSource != naDisplay || f1.ShadowVerdict != naDisplay || f1.PrismReasoning != naDisplay {
		t.Errorf("unclassified row should be naDisplay, got source=%q shadow=%q reasoning=%q",
			f1.ClassifierSource, f1.ShadowVerdict, f1.PrismReasoning)
	}
}

// TestFormatSingleNodeSubRowRendersProvenanceColumns guards the three PRISM
// provenance columns' field-to-column mapping against silent drift.
func TestFormatSingleNodeSubRowRendersProvenanceColumns(t *testing.T) {
	subRow := singleNodeData{
		Failures: []singleNodeFailureRow{{
			TestStep: "loopback_bw", FailureCategory: "NETWORK", FailureSeverity: "high",
			FailureReason: "bw asymmetry", LikelyRootCause: "nvlink", ErrorMessage: "loopback failed",
			ClassifierSource: "regex", ShadowVerdict: "GPU", PrismReasoning: "intra-node degradation",
		}},
	}
	got := string(formatSingleNodeSubRow(map[string]any{"_subRow": subRow}))

	for _, header := range []string{"Classifier", "Shadow verdict", "PRISM reasoning"} {
		if !strings.Contains(got, ">"+header+"</nve-grid-column>") {
			t.Errorf("missing provenance header %q in rendered sub-row", header)
		}
	}
	for _, val := range []string{"regex", "GPU", "intra-node degradation"} {
		if !strings.Contains(got, ">"+val+"</nve-grid-cell>") {
			t.Errorf("missing provenance value %q in rendered sub-row", val)
		}
	}
	if !strings.Contains(got, "<nve-grid ") {
		t.Errorf("expected the sub-row grid to render through htmlutil (nve-grid), got: %s", got)
	}
}

// TestFormatSingleNodeSubRowRendersMetricsGrid covers the Metrics grid the
// StaticGrid refactor rerouted: unlike the Failures grid it had no render test,
// so a swapped column or broken badge would have slipped through.
func TestFormatSingleNodeSubRowRendersMetricsGrid(t *testing.T) {
	subRow := singleNodeData{
		Metrics: []singleNodeMetricRow{{
			Name: "busbw", ValueWithUnit: "275 GB/s", ExpectedValue: "340 GB/s",
			Delta: "-65", ThresholdMin: "300", ThresholdMax: "400", Passed: "False",
		}},
	}
	got := string(formatSingleNodeSubRow(map[string]any{"_subRow": subRow}))

	for _, header := range []string{"Metric name", "Passed", "Value", "Expected value", "Delta", "Threshold min", "Threshold max"} {
		if !strings.Contains(got, ">"+header+"</nve-grid-column>") {
			t.Errorf("missing metrics header %q", header)
		}
	}

	// The full data row pins the mapping (order + the Passed badge) — a swapped
	// column would fail this even though every value is individually present.
	c := `<nve-grid-cell class="single-node-detail-text-cell">`
	wantRow := `<nve-grid-row>` +
		c + `busbw</nve-grid-cell>` +
		c + `<nve-badge status="failed" size="sm">False</nve-badge></nve-grid-cell>` +
		c + `275 GB/s</nve-grid-cell>` +
		c + `340 GB/s</nve-grid-cell>` +
		c + `-65</nve-grid-cell>` +
		c + `300</nve-grid-cell>` +
		c + `400</nve-grid-cell>` +
		`</nve-grid-row>`
	if !strings.Contains(got, wantRow) {
		t.Errorf("metrics data row mapping mismatch.\nwant substring: %s\ngot: %s", wantRow, got)
	}
}

func snstBlock(summaryID int64, hostname string) ReportBlockEnriched {
	return ReportBlockEnriched{
		ReportBlock: ReportBlock{Summary: &results.ScreentestRunSummary{ID: summaryID}},
		Nodes:       []results.NodeWithStatus{{Hostname: hostname}},
		FailedNodes: []string{hostname},
	}
}

// snstGroupBlock models an SNST summary covering a whole node group, where only some
// of its nodes carry a measured failure.
func snstGroupBlock(summaryID int64, hostnames []string, failed []string) ReportBlockEnriched {
	nodes := make([]results.NodeWithStatus, len(hostnames))
	for i, h := range hostnames {
		nodes[i] = results.NodeWithStatus{Hostname: h}
	}
	return ReportBlockEnriched{
		ReportBlock: ReportBlock{Summary: &results.ScreentestRunSummary{ID: summaryID}},
		Nodes:       nodes,
		FailedNodes: failed,
	}
}

// Every bucket must be reachable by key and distinct, since the derived rank map
// and the count summary are both keyed on it.
func TestRunRecBucketsKeysUniqueAndRanked(t *testing.T) {
	seen := map[string]bool{}
	for i, b := range runRecBuckets {
		if seen[b.key] {
			t.Errorf("duplicate bucket key %q — counts would be merged", b.key)
		}
		seen[b.key] = true
		if runRecRank[b.key] != i {
			t.Errorf("bucket %q rank = %d, want its slice position %d", b.key, runRecRank[b.key], i)
		}
	}
}

// A passing run also gets a recommendation written, but surfacing it would tell
// an operator to act on a healthy node.
func TestBuildRunRecommendationCard_SkipsPassingRuns(t *testing.T) {
	passing := snstBlock(1, "node-ok")
	passing.Summary.OverallPassed = true
	blocks := []ReportBlockEnriched{passing, snstBlock(2, "node-bad")}
	analyses := map[int64]*RunAnalysisRow{
		1: {SummaryID: 1, Status: "completed", Recommendation: ptr(RunRecommendationRetest)},
		2: {SummaryID: 2, Status: "completed", Recommendation: ptr(RunRecommendationEscalateHardware)},
	}
	got := string(buildRunRecommendationCard(blocks, analyses))

	if strings.Contains(got, "node-ok") {
		t.Errorf("a passing run must not appear on the card; got:\n%s", got)
	}
	if !strings.Contains(got, "node-bad") {
		t.Errorf("the failed run should still appear; got:\n%s", got)
	}
	if !strings.Contains(got, ">1 nodes with failures<") {
		t.Errorf("the passing node must not inflate the node count; got:\n%s", got)
	}
	if !strings.Contains(got, `<a href="/screen-test/prism-runs/2" nve-text="body sm link" style="white-space: nowrap">full trace #2</a>`) {
		t.Errorf("the failed run's row should link its full trace to the PRISM debug page; got:\n%s", got)
	}
	if strings.Contains(got, "/screen-test/prism-runs/1") {
		t.Errorf("the passing run's summary must not be linked; got:\n%s", got)
	}
}

// A card built only from passing runs has nothing to recommend, so no chrome.
func TestBuildRunRecommendationCard_AllPassingNoCard(t *testing.T) {
	b := snstBlock(1, "node-ok")
	b.Summary.OverallPassed = true
	analyses := map[int64]*RunAnalysisRow{1: {SummaryID: 1, Status: "completed", Recommendation: ptr(RunRecommendationRetest)}}
	if got := buildRunRecommendationCard([]ReportBlockEnriched{b}, analyses); got != "" {
		t.Errorf("all-passing report should render no card, got:\n%s", got)
	}
}

// The reasoning placeholder is derived from the same bucket as the chip, so no
// row can claim an outcome its chip contradicts.
func TestRunReasoningCellNeverContradictsChip(t *testing.T) {
	cases := []struct {
		name string
		row  *RunAnalysisRow
	}{
		{"no analysis row", nil},
		{"queued", &RunAnalysisRow{Status: "pending"}},
		{"in flight", &RunAnalysisRow{Status: "running"}},
		{"analysis errored", &RunAnalysisRow{Status: "failed"}},
		{"completed without a recommendation", &RunAnalysisRow{Status: "completed"}},
		{"unrecognised status", &RunAnalysisRow{Status: "cancelled"}},
		{"escalate with no description", &RunAnalysisRow{Status: "completed", Recommendation: ptr(RunRecommendationEscalateHardware)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := recBucketFor(tc.row)
			if got := string(runReasoningCell(tc.row)); !strings.Contains(got, want.reason) {
				t.Errorf("reasoning = %q, want the %q bucket reason %q", got, want.key, want.reason)
			}
			if got := string(runRecommendationChip(tc.row)); !strings.Contains(got, want.chipLabel) {
				t.Errorf("chip = %q, want label %q", got, want.chipLabel)
			}
		})
	}
}

// A failed analysis in one summary must not hide a real recommendation recorded
// in another for the same node.
func TestBuildRunRecommendationCard_RecommendationBeatsFailedAnalysis(t *testing.T) {
	blocks := []ReportBlockEnriched{snstBlock(1, "n"), snstBlock(2, "n")}
	analyses := map[int64]*RunAnalysisRow{
		1: {SummaryID: 1, Status: "failed", StatusReason: ptr("agent crashed")},
		2: {SummaryID: 2, Status: "completed", Recommendation: ptr(RunRecommendationEscalateHardware)},
	}
	got := string(buildRunRecommendationCard(blocks, analyses))
	if !strings.Contains(got, ">ESCALATE</nve-badge>") {
		t.Errorf("the recorded recommendation should win over a failed analysis; got:\n%s", got)
	}
	if strings.Contains(got, "Analysis failed") {
		t.Errorf("the failed-analysis row should not hide the recommendation; got:\n%s", got)
	}
}

// A node with no hostname cannot be acted on and would collapse every such node
// into one blank row.
func TestBuildRunRecommendationCard_SkipsEmptyHostname(t *testing.T) {
	blocks := []ReportBlockEnriched{snstBlock(1, ""), snstBlock(2, "real-node")}
	analyses := map[int64]*RunAnalysisRow{
		1: {SummaryID: 1, Status: "completed", Recommendation: ptr(RunRecommendationHold)},
		2: {SummaryID: 2, Status: "completed", Recommendation: ptr(RunRecommendationEscalateHardware)},
	}
	got := string(buildRunRecommendationCard(blocks, analyses))
	if !strings.Contains(got, ">1 nodes with failures<") {
		t.Errorf("an empty hostname must not produce a row; got:\n%s", got)
	}
	if strings.Contains(got, "HOLD") {
		t.Errorf("the empty-hostname row should be skipped entirely; got:\n%s", got)
	}
}

// DB-sourced text reaches the card through template.HTML, so escaping is the
// only thing preventing stored XSS.
func TestBuildRunRecommendationCardEscapesDBText(t *testing.T) {
	blocks := []ReportBlockEnriched{snstBlock(1, "<img src=x onerror=alert(1)>")}
	analyses := map[int64]*RunAnalysisRow{
		1: {SummaryID: 1, Status: "completed", Recommendation: ptr(RunRecommendationHold), SummaryText: ptr("<script>alert(2)</script>")},
	}
	got := string(buildRunRecommendationCard(blocks, analyses))
	if strings.Contains(got, "<img src=x") || strings.Contains(got, "<script>") {
		t.Errorf("DB text must be HTML-escaped; got:\n%s", got)
	}
}

// A node screened in more than one summary must render once, like the matrix
// above it, and the node count must not double-count it.
func TestBuildRunRecommendationCard_DedupesNodeAcrossSummaries(t *testing.T) {
	blocks := []ReportBlockEnriched{
		snstBlock(1, "dup-node"),
		snstBlock(2, "dup-node"),
	}
	analyses := map[int64]*RunAnalysisRow{
		1: {SummaryID: 1, Status: "completed", Recommendation: ptr(RunRecommendationRetest)},
		2: {SummaryID: 2, Status: "completed", Recommendation: ptr(RunRecommendationEscalateHardware)},
	}
	got := string(buildRunRecommendationCard(blocks, analyses))

	if n := strings.Count(got, "dup-node"); n != 1 {
		t.Errorf("node should render exactly one row, got %d; card:\n%s", n, got)
	}
	if !strings.Contains(got, ">1 nodes with failures<") {
		t.Errorf("count summary should report 1 distinct node; got:\n%s", got)
	}
	// The more urgent of the two analyses wins.
	if !strings.Contains(got, ">ESCALATE</nve-badge>") {
		t.Errorf("the most urgent analysis should win the collapsed row; got:\n%s", got)
	}
	if strings.Contains(got, ">RETEST</nve-badge>") {
		t.Errorf("the less urgent analysis should not also render; got:\n%s", got)
	}
}

func TestBuildRunRecommendationCard(t *testing.T) {
	blocks := []ReportBlockEnriched{
		snstBlock(1, "node-esc"),
		snstBlock(2, "node-hold"),
		snstBlock(3, "node-retest"),
		snstBlock(4, "node-pending"), // no analysis row
	}
	analyses := map[int64]*RunAnalysisRow{
		1: {SummaryID: 1, Status: "completed", Recommendation: ptr(RunRecommendationEscalateHardware), SummaryText: ptr("fabric fault suspected")},
		2: {SummaryID: 2, Status: "completed", Recommendation: ptr(RunRecommendationHold), StatusReason: ptr("regex disabled")},
		3: {SummaryID: 3, Status: "completed", Recommendation: ptr(RunRecommendationRetest)},
	}
	got := string(buildRunRecommendationCard(blocks, analyses))

	for _, want := range []string{
		`<nve-badge container="flat" status="danger"><nve-icon slot="prefix-icon" name="chip"></nve-icon>ESCALATE</nve-badge>`,
		`<nve-badge container="flat" status="warning"><nve-icon slot="prefix-icon" name="search"></nve-icon>HOLD</nve-badge>`,
		`<nve-badge container="flat" color="blue-cobalt"><nve-icon slot="prefix-icon" name="refresh"></nve-icon>RETEST</nve-badge>`,
		`<nve-badge container="flat" status="pending"><nve-icon slot="prefix-icon" name="clock"></nve-icon>pending</nve-badge>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("card missing chip %q", want)
		}
	}
	// No outcome is green: every row is a failed run, so the success (pass)
	// palette must never appear on this card.
	if strings.Contains(got, `status="success"`) {
		t.Errorf("no run recommendation should use the success (green) palette; got:\n%s", got)
	}
	// Reasoning fallback chain: summary_text, then status_reason, then placeholder.
	if !strings.Contains(got, "fabric fault suspected") {
		t.Error("missing agent summary_text reasoning")
	}
	if !strings.Contains(got, "regex disabled") {
		t.Error("missing status_reason reasoning")
	}
	// A row with no text takes its placeholder from its own bucket, so the
	// reasoning can never contradict the chip beside it.
	if !strings.Contains(got, bucketRetest.reason) {
		t.Errorf("bare retest row should show its bucket reason; got:\n%s", got)
	}
	for _, want := range []string{">4 nodes with failures<", ">1 escalate<", ">1 hold<", ">1 retest<"} {
		if !strings.Contains(got, want) {
			t.Errorf("count summary missing %q; got:\n%s", want, got)
		}
	}
	// Severity order: the escalate row sorts above the retest row.
	if strings.Index(got, "node-esc") > strings.Index(got, "node-retest") {
		t.Errorf("escalate row should sort above retest row; got:\n%s", got)
	}
	for _, host := range []string{"node-esc", "node-hold", "node-retest", "node-pending"} {
		if !strings.Contains(got, host) {
			t.Errorf("missing node row %q", host)
		}
	}
	// Every cell stays well-formed: the un-analysed node gets a dash, not a blank.
	if strings.Contains(got, "<nve-grid-cell></nve-grid-cell>") {
		t.Errorf("no cell should render empty; got:\n%s", got)
	}
}

func TestBuildRunRecommendationCard_GroupAttributesOnlyFailedNodes(t *testing.T) {
	// An SNST summary can span a whole group, so the run analysis must reach only the
	// nodes the data marks as failed. Fanning it across the group tells an operator to
	// act on hardware that was never implicated.
	blocks := []ReportBlockEnriched{
		snstGroupBlock(1, []string{"grp-01", "grp-02", "grp-03"}, []string{"grp-02"}),
	}
	analyses := map[int64]*RunAnalysisRow{
		1: {SummaryID: 1, Status: "completed", Recommendation: ptr(RunRecommendationEscalateHardware), SummaryText: ptr("illegal memory access on the node")},
	}
	got := string(buildRunRecommendationCard(blocks, analyses))

	if !strings.Contains(got, "grp-02") {
		t.Errorf("the failed node must have a row; got:\n%s", got)
	}
	for _, host := range []string{"grp-01", "grp-03"} {
		if strings.Contains(got, host) {
			t.Errorf("node %q was not implicated and must not appear; got:\n%s", host, got)
		}
	}
	if n := strings.Count(got, ">ESCALATE</nve-badge>"); n != 1 {
		t.Errorf("escalation should render once, got %d; card:\n%s", n, got)
	}
	if !strings.Contains(got, ">1 nodes with failures<") {
		t.Errorf("count summary should report 1 node, not the group size; got:\n%s", got)
	}
}

func TestBuildRunRecommendationCard_UnattributedGroupRendersNoCard(t *testing.T) {
	// When every failing test in a group lacks per-host attribution there is no node to
	// act on, so the whole card is withheld rather than pinned to an arbitrary host.
	// Asserting emptiness rather than the absence of each hostname stops a future
	// gap-row rendering from passing this test without naming anyone.
	blocks := []ReportBlockEnriched{
		snstGroupBlock(1, []string{"unattr-01", "unattr-02", "unattr-03"}, nil),
	}
	analyses := map[int64]*RunAnalysisRow{
		1: {SummaryID: 1, Status: "completed", Recommendation: ptr(RunRecommendationEscalateHardware), SummaryText: ptr("fabric fault suspected")},
	}

	if got := string(buildRunRecommendationCard(blocks, analyses)); got != "" {
		t.Errorf("card should be empty when no node is attributed; got:\n%s", got)
	}
}

func TestBuildRunRecommendationCard_UnattributedGroupDoesNotAbsorbAnother(t *testing.T) {
	// Two groups that name no node must not share a row. Collapsing them would drop one
	// group's recommendation entirely, which is how the first attempt at this fix failed.
	blocks := []ReportBlockEnriched{
		snstGroupBlock(1, []string{"a-01", "a-02", "a-03"}, nil),
		snstGroupBlock(2, []string{"b-01", "b-02", "b-03"}, []string{"b-02"}),
	}
	analyses := map[int64]*RunAnalysisRow{
		1: {SummaryID: 1, Status: "completed", Recommendation: ptr(RunRecommendationEscalateHardware), SummaryText: ptr("group A fabric fault")},
		2: {SummaryID: 2, Status: "completed", Recommendation: ptr(RunRecommendationHold), SummaryText: ptr("group B needs investigation")},
	}
	got := string(buildRunRecommendationCard(blocks, analyses))

	if !strings.Contains(got, "group B needs investigation") {
		t.Errorf("the attributable group's recommendation must survive; got:\n%s", got)
	}
	if !strings.Contains(got, "b-02") {
		t.Errorf("the attributed node must have a row; got:\n%s", got)
	}
	for _, host := range []string{"a-01", "a-02", "a-03"} {
		if strings.Contains(got, host) {
			t.Errorf("group A named no failed node, so %q must not appear; got:\n%s", host, got)
		}
	}
	if !strings.Contains(got, ">1 nodes with failures<") {
		t.Errorf("the count must reflect attributed nodes only; got:\n%s", got)
	}
}

func TestBuildRunRecommendationCard_NoAnalysesNoCard(t *testing.T) {
	blocks := []ReportBlockEnriched{snstBlock(1, "n1")}
	if got := buildRunRecommendationCard(blocks, map[int64]*RunAnalysisRow{}); got != "" {
		t.Errorf("expected no card when no analysis rows exist, got:\n%s", got)
	}
}

func TestBuildRunRecommendationCard_FailedAndRunning(t *testing.T) {
	blocks := []ReportBlockEnriched{snstBlock(1, "n-failed"), snstBlock(2, "n-running"), snstBlock(3, "n-failed-bare")}
	analyses := map[int64]*RunAnalysisRow{
		1: {SummaryID: 1, Status: "failed", StatusReason: ptr("agent crashed")},
		2: {SummaryID: 2, Status: "running"},
		3: {SummaryID: 3, Status: "failed"}, // no status_reason
	}
	got := string(buildRunRecommendationCard(blocks, analyses))
	// An analysis error is demoted to a neutral categorical colour, off the
	// severity palette, so it never reads as a hardware fault (no red, no danger).
	if !strings.Contains(got, `<nve-badge container="flat" color="gray-slate"><nve-icon slot="prefix-icon" name="exclamation-circle-solid"></nve-icon>Analysis failed</nve-badge>`) {
		t.Errorf("failed row should render a demoted Analysis failed chip; got:\n%s", got)
	}
	if strings.Contains(got, `status="danger"`) || strings.Contains(got, `status="failed"`) {
		t.Errorf("an analysis error must not use a red/severity palette; got:\n%s", got)
	}
	if !strings.Contains(got, `<nve-badge container="flat" status="running"><nve-icon slot="prefix-icon" name="arrow-cycle"></nve-icon>analyzing…</nve-badge>`) {
		t.Errorf("running row should render an analyzing chip; got:\n%s", got)
	}
	if !strings.Contains(got, "agent crashed") {
		t.Error("failed row should surface its status_reason")
	}
	if !strings.Contains(got, bucketRunning.reason) {
		t.Errorf("running row with no text should read as in progress; got:\n%s", got)
	}
	if !strings.Contains(got, bucketFailed.reason) {
		t.Errorf("failed row with no status_reason should say so; got:\n%s", got)
	}
}

func TestBuildRunRecommendationCard_PendingAndUnknownConsistency(t *testing.T) {
	blocks := []ReportBlockEnriched{snstBlock(1, "n-queued"), snstBlock(2, "n-norec")}
	analyses := map[int64]*RunAnalysisRow{
		1: {SummaryID: 1, Status: "pending"},   // queued, no recommendation yet
		2: {SummaryID: 2, Status: "completed"}, // completed with no recommendation
	}
	got := string(buildRunRecommendationCard(blocks, analyses))

	// A queued row's chip and its count must agree on "pending" (the chip must
	// not fall through to the unknown "—" while the header counts it as pending).
	if !strings.Contains(got, `<nve-badge container="flat" status="pending"><nve-icon slot="prefix-icon" name="clock"></nve-icon>pending</nve-badge>`) {
		t.Errorf("status=pending row should render a pending chip; got:\n%s", got)
	}
	if !strings.Contains(got, ">1 pending<") {
		t.Errorf("count summary should show 1 pending; got:\n%s", got)
	}
	// A completed-with-no-recommendation row is the unknown bucket: "—" chip AND
	// an unknown count, so chip and count agree there too.
	if !strings.Contains(got, `<nve-badge container="flat" color="gray-slate"><nve-icon slot="prefix-icon" name="question-mark-circle"></nve-icon>—</nve-badge>`) {
		t.Errorf("completed-no-recommendation row should render the — chip; got:\n%s", got)
	}
	if !strings.Contains(got, ">1 unknown<") {
		t.Errorf("count summary should show 1 unknown; got:\n%s", got)
	}
}

// TestRunRecBucketSemanticOrder locks the triage order itself, not just that the
// ranks match slice positions. Reordering runRecBuckets stays self-consistent, so
// only an explicit assertion catches a reorder that silently re-triages the card.
func TestRunRecBucketSemanticOrder(t *testing.T) {
	want := []string{"escalate", "hold", "failed", "retest", "running", "pending", "unknown"}
	if len(runRecBuckets) != len(want) {
		t.Fatalf("runRecBuckets has %d buckets, want %d", len(runRecBuckets), len(want))
	}
	for i, key := range want {
		if got := runRecBuckets[i].key; got != key {
			t.Errorf("runRecBuckets[%d] = %q, want %q — triage order changed", i, got, key)
		}
	}
}

// An unrecognised recommendation buckets as unknown (the least urgent rank), so
// it must not outrank a failed analysis the way a real recommendation does.
// Testing Recommendation != nil alone would invert the declared triage order.
func TestOutranksIgnoresUnrecognisedRecommendation(t *testing.T) {
	failed := &RunAnalysisRow{SummaryID: 1, Status: runAnalysisStatusFailed, StatusReason: ptr("agent crashed")}
	garbage := &RunAnalysisRow{SummaryID: 2, Status: "completed", Recommendation: ptr("NOT_A_REAL_RECOMMENDATION")}

	if outranks(garbage, failed) {
		t.Error("an unrecognised recommendation must not outrank a failed analysis")
	}
	if !outranks(failed, garbage) {
		t.Error("a failed analysis should outrank an unrecognised recommendation")
	}
	// A recognised recommendation still wins, which is the intended behaviour.
	retest := &RunAnalysisRow{SummaryID: 3, Status: "completed", Recommendation: ptr(RunRecommendationRetest)}
	if !outranks(retest, failed) {
		t.Error("a recorded recommendation should still outrank a failed analysis")
	}
}

// TestSNSTSubRowAnalysis covers the per-node analysis subrow end to end at the
// render level: a node with one regex failure (rule fields) and one agent
// failure (description) plus one unclassified
// failure, and the all-pass case that must render no subrow (hence no toggle).
func TestSNSTSubRowAnalysis(t *testing.T) {
	const host = "gpu-rack-b155-t07"
	classifications := []*FailureSummaryClassification{
		{
			FailureID: 1, SummaryID: 10, TestName: "multinccl", Hostname: host,
			Category: ptr("NETWORK"), ClassifierSource: ptr(results.ClassifierSourceRegex),
			NormalizedReason: ptr("nccl harness exit"), LikelyRootCause: ptr("fabric degradation"),
		},
		{
			FailureID: 2, SummaryID: 10, TestName: "gpu_burn", Hostname: host,
			Category: ptr("GPU"), ClassifierSource: ptr(results.ClassifierSourceAgent),
			Description: ptr("GPU hang detected during diagnostic"),
		},
		{FailureID: 3, SummaryID: 10, TestName: "healthcheck", Hostname: host}, // unclassified
		{ // operator correction wins over the classifier category
			FailureID: 5, SummaryID: 10, TestName: "dcgmi", Hostname: host,
			Category: ptr("SOFTWARE"), OperatorCategory: ptr("MEMORY"),
			ClassifierSource: ptr(results.ClassifierSourceAgent), Description: ptr("operator recategorized"),
		},
		{ // no hostname — cannot attach to a matrix row, must be dropped
			FailureID: 4, SummaryID: 10, TestName: "orphan", Hostname: "",
			Category: ptr("MEMORY"), ClassifierSource: ptr(results.ClassifierSourceRegex),
		},
	}

	byHost, noHostname := buildNodeSubrowAnalysis(classifications, classifierFlags{}, true)
	if noHostname != 1 {
		t.Errorf("noHostname = %d, want 1 (the orphan)", noHostname)
	}
	analyses := byHost[host]
	if len(analyses) != 4 {
		t.Fatalf("analyses for %s = %d, want 4", host, len(analyses))
	}

	root := parseReportHTML(t, string(renderSNSTSubRow(analyses, true)))
	var headers []string
	for node := range root.Descendants() {
		if node.Data == "nve-grid-column" {
			headers = append(headers, reportText(node))
		}
	}
	if want := []string{"Diagnosis", "Category", "Test", "Source", "Category review"}; !slices.Equal(headers, want) {
		t.Errorf("subrow headers = %q, want %q", headers, want)
	}
	for _, tc := range []struct {
		id   string
		want []string
	}{
		{"1", []string{"nccl harness exit · fabric degradation", "NETWORK", "multinccl", "REGEX"}},
		{"2", []string{"GPU hang detected during diagnostic", "GPU", "gpu_burn", "AGENT"}},
		{"3", []string{"—", "Unclassified", "healthcheck", "—"}},
		{"5", []string{"operator recategorized", "MEMORY", "dcgmi", "AGENT"}},
	} {
		category := reportElement(t, root, "data-testid", "prism-category-snst-analysis-"+tc.id)
		row := category.Parent
		for row != nil && row.Data != "nve-grid-row" {
			row = row.Parent
		}
		if row == nil {
			t.Fatalf("failure %s category is outside a grid row", tc.id)
		}
		var cells []string
		for cell := row.FirstChild; cell != nil; cell = cell.NextSibling {
			if cell.Data == "nve-grid-cell" {
				cells = append(cells, reportText(cell))
			}
		}
		if len(cells) != len(headers) {
			t.Fatalf("failure %s has %d cells for %d headers", tc.id, len(cells), len(headers))
		}
		if !slices.Equal(cells[:4], tc.want) {
			t.Errorf("failure %s diagnosis/category/test/source = %q, want %q", tc.id, cells[:4], tc.want)
		}
	}

	// All-pass node (no failed-test analyses) renders no subrow, so the accordion
	// shows no caret for it (table.html gates the toggle on non-empty content).
	if got := renderSNSTSubRow(nil, true); got != "" {
		t.Errorf("empty analyses must render no subrow, got %q", got)
	}
}

// TestCategoryChipSubrowToggle covers the chip-click contract: a cell chip
// (rowID set) carries data-role="subrow-toggle" so the shared table handler
// toggles that node's subrow; the in-subrow chip (no rowID) is a plain badge.
func TestCategoryChipSubrowToggle(t *testing.T) {
	withID := categoryChip("NETWORK", "node-7")
	for _, want := range []string{`data-role="subrow-toggle"`, `data-row-id="node-7"`, "cursor: pointer", ">NETWORK<"} {
		if !strings.Contains(withID, want) {
			t.Errorf("cell chip missing %q; got: %s", want, withID)
		}
	}
	plain := categoryChip("GPU", "")
	if strings.Contains(plain, "subrow-toggle") {
		t.Errorf("in-subrow chip must not be a toggle; got: %s", plain)
	}
	if !strings.Contains(plain, ">GPU<") {
		t.Errorf("plain chip missing label; got: %s", plain)
	}
	// data-row-id is an HTML-attribute sink; a hostile rowID must be escaped.
	if esc := categoryChip("NETWORK", `x"><script`); strings.Contains(esc, `"><script`) {
		t.Errorf("data-row-id not escaped — attribute breakout possible; got: %s", esc)
	}
}

// TestDefaultOpenFailure pins which accordion row opens. Failure order is by ID
// and says nothing about how much a row explains, so the pick has to be by
// content, not position.
func TestDefaultOpenFailure(t *testing.T) {
	f := func(id int64) *results.ScreentestTestFailure {
		return &results.ScreentestTestFailure{ID: id}
	}
	classified := failureAnalysisView{Category: "NETWORK", Classified: true}
	pending := failureAnalysisView{Pending: "not classified yet"}

	t.Run("skips leading unclassified rows", func(t *testing.T) {
		got := defaultOpenFailure(
			[]*results.ScreentestTestFailure{f(1), f(2), f(3)},
			map[int64]failureAnalysisView{1: pending, 2: classified, 3: classified})
		if got != 2 {
			t.Errorf("opened failure %d, want 2 (the first with a diagnosis)", got)
		}
	})

	t.Run("falls back to the first when nothing is classified", func(t *testing.T) {
		got := defaultOpenFailure(
			[]*results.ScreentestTestFailure{f(4), f(5)},
			map[int64]failureAnalysisView{4: pending, 5: pending})
		if got != 4 {
			t.Errorf("opened failure %d, want 4 — a block with no diagnosis still opens a row", got)
		}
	})

	t.Run("falls back when no analysis was loaded at all", func(t *testing.T) {
		if got := defaultOpenFailure([]*results.ScreentestTestFailure{f(6)}, nil); got != 6 {
			t.Errorf("opened failure %d, want 6", got)
		}
	})

	t.Run("no failures opens nothing", func(t *testing.T) {
		if got := defaultOpenFailure(nil, nil); got != 0 {
			t.Errorf("opened failure %d, want 0", got)
		}
	})
}

// TestFailureAnalysisViewRegexWhy covers the regex "why" join, including the
// single-field case the main render test doesn't exercise.
func TestFailureAnalysisViewRegexWhy(t *testing.T) {
	single := newFailureAnalysisView(newSummaryFailureAnalysis(&FailureSummaryClassification{
		TestName: "t", Category: ptr("NETWORK"), ClassifierSource: ptr(results.ClassifierSourceRegex),
		NormalizedReason: ptr("reason-only"),
	}, classifierFlags{}, false))
	if single.Why != "reason-only" {
		t.Errorf("single-field Why = %q, want \"reason-only\"", single.Why)
	}
	both := newFailureAnalysisView(newSummaryFailureAnalysis(&FailureSummaryClassification{
		TestName: "t", Category: ptr("GPU"), ClassifierSource: ptr(results.ClassifierSourceRegex),
		NormalizedReason: ptr("r"), LikelyRootCause: ptr("c"),
	}, classifierFlags{}, false))
	if both.Why != "r · c" {
		t.Errorf("two-field Why = %q, want \"r · c\"", both.Why)
	}
}

func TestNewTestFailureAnalysis(t *testing.T) {
	t.Run("regex row carries the category and joins the rule fields", func(t *testing.T) {
		got := newFailureAnalysisView(newTestFailureAnalysis(
			&results.ScreentestTestFailure{
				ParsedFailure: parser.ParsedFailure{
					TestName:         "multinccl",
					FailureCategory:  ptr("NETWORK"),
					NormalizedReason: ptr("link flap"),
					LikelyRootCause:  ptr("transceiver"),
				},
			},
			&results.FailureClassification{
				State: results.ClassificationStateRegexMatched, Source: ptr(results.ClassifierSourceRegex),
			}, "", classifierFlags{}, false))
		if got.Category != "NETWORK" {
			t.Errorf("Category = %q, want NETWORK", got.Category)
		}
		if got.Source != "REGEX" {
			t.Errorf("Source = %q, want REGEX", got.Source)
		}
		if got.Why != "link flap · transceiver" {
			t.Errorf("Why = %q, want the joined rule fields", got.Why)
		}
	})

	t.Run("agent row takes the description", func(t *testing.T) {
		got := newFailureAnalysisView(newTestFailureAnalysis(
			&results.ScreentestTestFailure{
				ParsedFailure: parser.ParsedFailure{TestName: "healthcheck", FailureCategory: ptr("GPU")},
			},
			&results.FailureClassification{
				State: results.ClassificationStateAgentClassified, Source: ptr(results.ClassifierSourceAgent), Description: ptr("NVLink degraded"),
			}, "", classifierFlags{}, false))
		if got.Why != "NVLink degraded" {
			t.Errorf("Why = %q, want the agent description", got.Why)
		}
	})

	t.Run("operator correction outranks the classifier category", func(t *testing.T) {
		got := newFailureAnalysisView(newTestFailureAnalysis(
			&results.ScreentestTestFailure{
				ParsedFailure: parser.ParsedFailure{TestName: "multinccl", FailureCategory: ptr("NETWORK")},
			},
			&results.FailureClassification{
				State: results.ClassificationStateRegexMatched, Source: ptr(results.ClassifierSourceRegex),
			},
			"MEMORY", classifierFlags{}, false))
		if got.Category != "MEMORY" {
			t.Errorf("Category = %q, want MEMORY (the operator's correction, not the classifier's network)", got.Category)
		}
	})

	t.Run("no classification row reads as not classified yet", func(t *testing.T) {
		got := newFailureAnalysisView(newTestFailureAnalysis(
			&results.ScreentestTestFailure{ParsedFailure: parser.ParsedFailure{TestName: "dcgmi"}}, nil, "", classifierFlags{}, false))
		if got.Classified {
			t.Error("Classified = true, want false for a failure with no classification row")
		}
		if got.Pending != "not classified yet" {
			t.Errorf("Pending = %q, want \"not classified yet\"", got.Pending)
		}
	})

	t.Run("classified row with no category names the state it is in", func(t *testing.T) {
		got := newFailureAnalysisView(newTestFailureAnalysis(
			&results.ScreentestTestFailure{ParsedFailure: parser.ParsedFailure{TestName: "nvssvt"}},
			&results.FailureClassification{State: results.ClassificationStateAgentErrored}, "", classifierFlags{}, false))
		if got.Pending != "classifier failed" {
			t.Errorf("Pending = %q, want \"classifier failed\"", got.Pending)
		}
	})
}

// TestSNSTSubRowPendingStates pins one label per state that leaves the parent
// failure without a category, so a crashed agent never reads as an unstarted one.
func TestSNSTSubRowPendingStates(t *testing.T) {
	state := func(s string) *string { return &s }
	cases := []struct {
		name     string
		state    *string
		flags    classifierFlags
		want     string
		wantIcon string
	}{
		{"no classifier", nil, classifierFlags{}, "Unclassified", "question-mark-circle"},
		{"regex unmatched without agent", state(results.ClassificationStateRegexUnmatched), classifierFlags{}, "Unclassified", "question-mark-circle"},
		{"waiting for regex", nil, classifierFlags{classificationEnabled: true, regexEnabled: true}, "Pending", "clock"},
		{"waiting for agent", state(results.ClassificationStateRegexUnmatched), classifierFlags{classificationEnabled: true, agentEnabled: true}, "Pending", "clock"},
		{"agent running after config disabled", state(results.ClassificationStateAgentRunning), classifierFlags{}, "Classifying…", ""},
		{"agent failed", state(results.ClassificationStateAgentErrored), classifierFlags{}, "classifier failed", "question-mark-circle"},
		{"retry limit", state(results.ClassificationStateAgentCapped), classifierFlags{}, "classifier hit its retry limit", "question-mark-circle"},
		{"budget exhausted", state(results.ClassificationStateBudgetExhausted), classifierFlags{}, "skipped — token budget", "question-mark-circle"},
		{"unclassifiable", state(results.ClassificationStateUnclassifiable), classifierFlags{}, "not classifiable", "question-mark-circle"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newFailureAnalysisView(newSummaryFailureAnalysis(&FailureSummaryClassification{
				FailureID: 7, TestName: "healthcheck", Hostname: "node-001", ClassificationState: tc.state,
			}, tc.flags, true))
			root := parseReportHTML(t, string(renderSNSTSubRow([]failureAnalysisView{a}, true)))
			category := reportElement(t, root, "data-testid", "prism-category-snst-analysis-7")
			if got := reportText(category); got != tc.want {
				t.Errorf("Category cell = %q, want %q", got, tc.want)
			}
			if got := len(reportElements(category, "name", tc.wantIcon)); tc.wantIcon != "" && got != 1 {
				t.Errorf("Category cell has %d %q icons, want 1", got, tc.wantIcon)
			}
			var spinners int
			for child := range category.Descendants() {
				if child.Type == htmlparser.ElementNode && child.Data == "nve-progress-ring" {
					spinners++
				}
			}
			wantSpinners := 0
			if tc.wantIcon == "" {
				wantSpinners = 1
			}
			if spinners != wantSpinners {
				t.Errorf("Category cell has %d spinners, want %d", spinners, wantSpinners)
			}
		})
	}
}

// TestEditAwaitsAVerdictOnlyWhenOneIsComing pins which states read the flags and
// which ignore them, in both polarities. analysisPending's godoc carries the why.
func TestEditAwaitsAVerdictOnlyWhenOneIsComing(t *testing.T) {
	state := func(s string) *string { return &s }
	cases := []struct {
		name        string
		state       *string
		flags       classifierFlags
		wantPending bool
	}{
		{"regex_unmatched with the agent on is a way-station", state(results.ClassificationStateRegexUnmatched), classifierFlags{classificationEnabled: true, regexEnabled: true, agentEnabled: true}, true},
		{"regex_unmatched with the agent off is where the row rests", state(results.ClassificationStateRegexUnmatched), classifierFlags{classificationEnabled: true}, false},
		{"regex_unmatched with the pipeline off rests too, agent flag notwithstanding", state(results.ClassificationStateRegexUnmatched), classifierFlags{agentEnabled: true}, false},
		{"agent_running is pending whatever the flags say, because a live read cannot see the run's snapshot", state(results.ClassificationStateAgentRunning), classifierFlags{}, true},
		{"a terminal agent state is never pending", state(results.ClassificationStateAgentErrored), classifierFlags{classificationEnabled: true, agentEnabled: true}, false},
		{"no row yet with the pipeline on is still coming", nil, classifierFlags{classificationEnabled: true, regexEnabled: true}, true},
		{"no row yet with the pipeline off will never come", nil, classifierFlags{}, false},
		{"no row yet with regex off will never come", nil, classifierFlags{classificationEnabled: true, agentEnabled: true}, false},
		// A real misconfiguration the run-analysis workflow logs: the master switch
		// off while a step flag is left on. Without this the master check can be
		// dropped from the nil branch and the table stays green.
		{"no row yet with the master off but regex on will never come", nil, classifierFlags{regexEnabled: true}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newSummaryFailureAnalysis(&FailureSummaryClassification{
				FailureID: 7, TestName: "healthcheck", Hostname: "h", ClassificationState: tc.state,
			}, tc.flags, true)
			if a.AnalysisPending != tc.wantPending {
				t.Fatalf("AnalysisPending = %v, want %v", a.AnalysisPending, tc.wantPending)
			}
			// The model drives the control, so assert the rendered result too.
			html := string(renderSNSTSubRow([]failureAnalysisView{newFailureAnalysisView(a)}, true))
			if got := strings.Contains(html, `data-role="prism-edit"`); got == tc.wantPending {
				t.Errorf("Edit rendered = %v, want %v", got, !tc.wantPending)
			}
		})
	}
}

// TestCorrectionHandlerSurvivesTemplateEscaping executes the inline handler
// through html/template. The JS-context lexer runs over the whole block, so a
// malformed literal in the modal markup fails at execute time rather than
// build time — and nothing else in this package renders this template.
func TestCorrectionHandlerSurvivesTemplateEscaping(t *testing.T) {
	src, err := templateFS.ReadFile("templates/screen_test_report.html")
	if err != nil {
		t.Fatalf("read template: %v", err)
	}
	start := strings.Index(string(src), "onCorrectionClick")
	if start < 0 {
		t.Fatal("correction handler not found in the report template")
	}
	script := "<script>" + string(src)[start:strings.Index(string(src)[start:], "</script>")+start] + "</script>"

	var out strings.Builder
	if err := template.Must(template.New("h").Funcs(reportTemplateFuncs()).Parse(script)).Execute(&out, nil); err != nil {
		t.Fatalf("handler does not survive template execution: %v", err)
	}
	for _, want := range []string{`data-role="prism-confirm"`, `maestro.fetch`, `409`, `operator_category`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("escaping removed or rewrote %q; got:\n%s", want, out.String())
		}
	}
}

// TestCorrectionConflictParsingFallsBackForUnrecognizedBody pins the 409
// behavior that predates the stale-conflict discriminator. Bodies without the
// recognized code must still reach that fallback rather than escape to the
// generic write-error path.
func TestCorrectionConflictParsingFallsBackForUnrecognizedBody(t *testing.T) {
	src, err := templateFS.ReadFile("templates/screen_test_report.html")
	if err != nil {
		t.Fatalf("read template: %v", err)
	}
	start := strings.Index(string(src), "if (resp.status === 409)")
	if start < 0 {
		t.Fatal("409 correction branch not found in the report template")
	}
	end := strings.Index(string(src)[start:], "if (!resp.ok)")
	if end < 0 {
		t.Fatal("409 correction branch has no recognisable end")
	}
	branch := string(src)[start : start+end]

	ordered := []string{
		"var conflict = {}",
		"try {",
		"conflict = await resp.json()",
		"} catch {",
		fmt.Sprintf("if (conflict && conflict.error === '%s')", correctionErrCodeStaleConflict),
		"} else {",
		"maestro.displayNotification({",
	}
	position := 0
	for _, want := range ordered {
		next := strings.Index(branch[position:], want)
		if next < 0 {
			t.Fatalf("409 branch does not guard unrecognized bodies with %q; got:\n%s", want, branch)
		}
		position += next + len(want)
	}
}

// TestSNSTSubRowCorrectionControls pins the affordance rules that are easy to
// get subtly wrong: Confirm must not appear where it would be meaningless, the
// controls must vanish when capture is off, and the failure ID must reach the
// control, since the view model collapses PRISM and operator categories.
func TestSNSTSubRowCorrectionControls(t *testing.T) {
	classified := failureAnalysisView{
		FailureID: 4242, TestName: "nccl", Source: "REGEX", Category: "NETWORK",
		PrismCategory: "NETWORK", Why: "why", Classified: true, CanConfirm: true, CanEdit: true,
	}
	// Rule-bearing subtests build through the builder so their fixtures stay
	// reachable.
	built := func(c *FailureSummaryClassification) failureAnalysisView {
		c.FailureID, c.TestName = 4242, "nccl"
		return newFailureAnalysisView(newSummaryFailureAnalysis(c, classifierFlags{}, true))
	}

	t.Run("classified and uncorrected offers both", func(t *testing.T) {
		html := string(renderSNSTSubRow([]failureAnalysisView{classified}, true))
		for _, want := range []string{
			`data-role="prism-confirm"`, `data-role="prism-edit"`,
			`data-failure-id="4242"`, `data-prism-category="NETWORK"`,
		} {
			if !strings.Contains(html, want) {
				t.Errorf("missing %s in:\n%s", want, html)
			}
		}
	})

	for _, tc := range []struct{ category, label string }{
		{"SOFTWARE", "SW"},
		{"INFRASTRUCTURE", "INFRA"},
	} {
		t.Run(tc.category+" displays an abbreviation and posts the full category", func(t *testing.T) {
			a := classified
			a.Category, a.PrismCategory = tc.category, tc.category
			html := string(correctionControls(a, true))
			for _, want := range []string{
				`>Confirm ` + tc.label + `</nve-button>`,
				`data-prism-category="` + tc.category + `"`,
			} {
				if !strings.Contains(html, want) {
					t.Errorf("missing %s in:\n%s", want, html)
				}
			}
		})
	}

	t.Run("a hostile category renders no Confirm button at all", func(t *testing.T) {
		// The attribute is now unreachable for anything off the taxonomy, so this
		// pins the guard rather than the escaping: asserting only that the payload
		// does not break out would pass because no button is rendered to break out
		// of.
		a := built(&FailureSummaryClassification{Category: ptr(`x"><script>alert(1)</script>`)})
		html := string(renderSNSTSubRow([]failureAnalysisView{a}, true))
		if strings.Contains(html, "prism-confirm") {
			t.Errorf("Confirm rendered for a category off the taxonomy:\n%s", html)
		}
		if strings.Contains(html, `"><script`) {
			t.Errorf("a hostile category reached the markup:\n%s", html)
		}
	})

	t.Run("analysisPending buckets every classification state", func(t *testing.T) {
		// Driven through the function rather than by setting AnalysisPending on the
		// fixture, so inverting it fails here instead of staying green.
		// agent_running is in flight whatever the flags say; regex_unmatched is only
		// while the agent is on, which is why the flags here have it on. The rest are
		// terminal either way.
		running := []string{
			results.ClassificationStateAgentRunning,
			results.ClassificationStateRegexUnmatched,
		}
		settled := []string{
			results.ClassificationStateRegexMatched,
			results.ClassificationStateAgentClassified,
			results.ClassificationStateAgentErrored,
			results.ClassificationStateAgentCapped,
			results.ClassificationStateUnclassifiable,
			results.ClassificationStateBudgetExhausted,
		}
		agentOn := classifierFlags{classificationEnabled: true, agentEnabled: true}
		for _, st := range running {
			if !analysisPending(&st, agentOn) {
				t.Errorf("analysisPending(%q) = false, want true", st)
			}
		}
		for _, st := range settled {
			if analysisPending(&st, agentOn) {
				t.Errorf("analysisPending(%q) = true, so Edit is withheld on a settled row", st)
			}
		}
	})

	t.Run("capture disabled renders no controls", func(t *testing.T) {
		a := newFailureAnalysisView(newSummaryFailureAnalysis(&FailureSummaryClassification{
			FailureID: 4242, TestName: "nccl", Category: ptr("NETWORK"),
		}, classifierFlags{}, false))
		html := string(renderSNSTSubRow([]failureAnalysisView{a}, false))
		if strings.Contains(html, "prism-confirm") || strings.Contains(html, "prism-edit") {
			t.Errorf("controls rendered while capture is off:\n%s", html)
		}
		// The header is a separate decision from the cells: gating only the cells
		// leaves a headed column with nothing under it, which reads as broken
		// rather than dormant on every cluster before the flag is switched on.
		if strings.Contains(html, correctionReviewHeader) {
			t.Errorf("%s header rendered with nothing under it:\n%s", correctionReviewHeader, html)
		}
	})

	t.Run("a corrected row keeps the Category review header when capture is off", func(t *testing.T) {
		a := classified
		a.Category, a.Corrected, a.CanConfirm, a.CanEdit = "GPU", true, false, false
		html := string(renderSNSTSubRow([]failureAnalysisView{a}, false))
		if !strings.Contains(html, correctionReviewHeader) {
			t.Errorf("%s header dropped while a row still carries a correction:\n%s", correctionReviewHeader, html)
		}
	})

	t.Run("an off-taxonomy category offers Edit but not Confirm", func(t *testing.T) {
		// An off-taxonomy in-memory value cannot be submitted through Confirm;
		// Edit still works because the operator picks a canonical value.
		a := built(&FailureSummaryClassification{Category: ptr("GPU-OOM")})
		html := string(renderSNSTSubRow([]failureAnalysisView{a}, true))
		if strings.Contains(html, "prism-confirm") {
			t.Errorf("Confirm offered for a category the endpoint would reject:\n%s", html)
		}
		if !strings.Contains(html, `data-role="prism-edit"`) {
			t.Errorf("Edit withheld on an off-taxonomy row:\n%s", html)
		}
	})

	t.Run("a settled row with no category offers Edit but not Confirm", func(t *testing.T) {
		// Confirm means "PRISM is right", which says nothing about a failure PRISM
		// never classified — but an operator's label is worth most here, because
		// the classifier has finished and no verdict is coming.
		a := built(&FailureSummaryClassification{ClassificationState: ptr(results.ClassificationStateUnclassifiable)})
		html := string(renderSNSTSubRow([]failureAnalysisView{a}, true))
		if strings.Contains(html, "prism-confirm") {
			t.Errorf("Confirm offered on an unclassified row:\n%s", html)
		}
		if !strings.Contains(html, `data-role="prism-edit"`) {
			t.Errorf("Edit missing on a settled row:\n%s", html)
		}
	})

	t.Run("a row still being classified offers neither control", func(t *testing.T) {
		// A correction recorded here stores original_category NULL, and only a
		// later correction can fill it, so the row sits without the verdict that
		// lands seconds later and outside any agreement rate until someone revisits.
		a := built(&FailureSummaryClassification{ClassificationState: ptr(results.ClassificationStateAgentRunning)})
		html := string(renderSNSTSubRow([]failureAnalysisView{a}, true))
		if strings.Contains(html, "prism-edit") || strings.Contains(html, "prism-confirm") {
			t.Errorf("controls offered while the classification is still in flight:\n%s", html)
		}
	})

	t.Run("a corrected category is marked as the operator's on the chip", func(t *testing.T) {
		// Operator categories take precedence over the classifier's wherever they
		// exist, so without a marker a recorded correction is invisible on the
		// surface that shows it and no reader can tell a verdict from an override.
		for _, tc := range []struct {
			corrected bool
			wantIcon  string
		}{
			{false, "information-circle-stroke"},
			{true, "person"},
		} {
			a := classified
			a.Corrected, a.CanConfirm = tc.corrected, !tc.corrected
			root := parseReportHTML(t, string(renderSNSTSubRow([]failureAnalysisView{a}, true)))
			icon := reportElement(t, root, "data-category-provenance", "")
			if got, _ := reportAttribute(icon, "name"); got != tc.wantIcon {
				t.Errorf("corrected=%v: provenance icon = %q, want %q", tc.corrected, got, tc.wantIcon)
			}
			if got, _ := reportAttribute(icon, "slot"); got != "prefix-icon" {
				t.Errorf("corrected=%v: provenance slot = %q, want prefix-icon", tc.corrected, got)
			}
			if _, hidden := reportAttribute(icon, "hidden"); hidden {
				t.Errorf("corrected=%v: provenance icon is hidden", tc.corrected)
			}
		}
	})

	t.Run("a corrected row keeps its recorded state but loses its controls when capture is off", func(t *testing.T) {
		// The recorded state has to survive the flag going off, or the operator's
		// own answer disappears from the row that shows it.
		a := classified
		a.Category, a.Corrected, a.CanConfirm, a.CanEdit = "GPU", true, false, false
		html := string(renderSNSTSubRow([]failureAnalysisView{a}, false))
		if !strings.Contains(html, correctionRecordedLabel) {
			t.Errorf("recorded state hidden while capture is off:\n%s", html)
		}
		if strings.Contains(html, "prism-edit") || strings.Contains(html, "prism-confirm") {
			t.Errorf("controls rendered while capture is off:\n%s", html)
		}
	})

	t.Run("corrected shows recorded state and no Confirm", func(t *testing.T) {
		a := built(&FailureSummaryClassification{Category: ptr("NETWORK"), OperatorCategory: ptr("GPU")})
		html := string(renderSNSTSubRow([]failureAnalysisView{a}, true))
		if !strings.Contains(html, `data-role="prism-edit"`) {
			t.Errorf("a corrected row should offer Edit:\n%s", html)
		}
		if !strings.Contains(html, correctionRecordedLabel) {
			t.Errorf("recorded state missing:\n%s", html)
		}
		if strings.Contains(html, "prism-confirm") {
			t.Errorf("Confirm offered on an already-corrected row:\n%s", html)
		}
	})
}

// TestFailureAnalysisViewKeepsPrismCategory proves the operator category does
// not erase what PRISM said. Confirm has to post PRISM's value, so collapsing
// the two would make it post the operator's own answer back at them.
func TestFailureAnalysisViewKeepsPrismCategory(t *testing.T) {
	prism, operator := "SOFTWARE", "MEMORY"
	a := newFailureAnalysisView(newSummaryFailureAnalysis(&FailureSummaryClassification{
		FailureID: 9, TestName: "t", Category: &prism, OperatorCategory: &operator,
	}, classifierFlags{}, false))
	if a.Category != operator {
		t.Errorf("Category = %q, want the operator value %q (display precedence)", a.Category, operator)
	}
	if a.PrismCategory != prism {
		t.Errorf("PrismCategory = %q, want %q", a.PrismCategory, prism)
	}
	if !a.Corrected {
		t.Error("Corrected = false on a row carrying an operator category")
	}
	if a.FailureID != 9 {
		t.Errorf("FailureID = %d, want 9", a.FailureID)
	}
}

func TestCorrectionMarkupTargetsFailureByID(t *testing.T) {
	for _, tc := range []struct {
		name      string
		category  string
		corrected bool
	}{
		{"unreviewed", "NETWORK", false},
		{"corrected", "MEMORY", true},
		{"empty", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := failureAnalysisView{FailureID: 42, Category: tc.category, PrismCategory: tc.category, Classified: tc.category != "", Corrected: tc.corrected}
			markup := string(failureCategorySlotForAnalysis(a, "snst-analysis", snstEmDash)) + string(correctionControls(a, true))
			root := parseReportHTML(t, markup)
			category := reportElement(t, root, "data-role", "prism-category")
			review := reportElement(t, root, "data-role", "prism-review")
			for _, target := range []*htmlparser.Node{category, review} {
				if got, _ := reportAttribute(target, "data-failure-id"); got != "42" {
					t.Errorf("%s failure ID = %q, want 42", target.Data, got)
				}
			}
			for _, attribute := range []string{"data-category-badge", "data-category-label", "data-category-provenance", "data-category-empty"} {
				reportElement(t, category, attribute, "")
			}
			badge := reportElement(t, category, "data-category-badge", "")
			if _, hidden := reportAttribute(badge, "hidden"); hidden != (tc.category == "") {
				t.Errorf("category %q: badge hidden = %v", tc.category, hidden)
			}
		})
	}
}

func TestCorrectionClientConfigUsesSharedCopy(t *testing.T) {
	raw, err := correctionClientConfigJSON()
	if err != nil {
		t.Fatalf("correctionClientConfigJSON: %v", err)
	}
	var got correctionClientConfig
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal correction client config: %v", err)
	}

	for _, tc := range []struct{ name, got, want string }{
		{"modal title", got.ModalTitle, correctionModalTitle},
		{"picker label", got.PickerLabel, correctionPickerLabel},
		{"picker placeholder", got.PickerPlaceholder, correctionPickerPlaceholder},
		{"submit label", got.SubmitLabel, correctionSubmitLabel},
		{"toast prefix", got.ToastPrefix, correctionToastPrefix},
		{"error title", got.ErrorTitle, correctionErrorTitle},
		{"conflict title", got.ConflictTitle, correctionConflictTitle},
		{"conflict description", got.ConflictDescription, correctionConflictDescription},
		{"disabled title", got.DisabledTitle, correctionDisabledTitle},
		{"provenance title", got.ProvenanceTitle, correctionProvenanceTitle},
		{"infrastructure abbreviation", got.CategoryLabels[ClassificationCategoryInfrastructure], "INFRA"},
		{"software abbreviation", got.CategoryLabels[ClassificationCategorySoftware], "SW"},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}

// TestSNSTSubRowEscapesAgentEvidence pins escaping on the Diagnosis column. That
// text is agent free-form output, so it is the likeliest source of markup.
func TestSNSTSubRowEscapesAgentEvidence(t *testing.T) {
	html := string(renderSNSTSubRow([]failureAnalysisView{{
		TestName: "gpu<burn", Source: "AGENT", Category: "GPU",
		Why: `<script>alert(1)</script>`, Classified: true,
	}}, true))
	if strings.Contains(html, "<script>") {
		t.Errorf("agent evidence was not escaped; got:\n%s", html)
	}
	if !strings.Contains(html, "&lt;script&gt;") {
		t.Errorf("expected the escaped evidence in the output; got:\n%s", html)
	}
	if strings.Contains(html, "gpu<burn") {
		t.Errorf("test name was not escaped; got:\n%s", html)
	}
}

// Each chip must open its node and update only failures from its own test.
func TestSNSTMatrixChipsTargetTheirOwnFailures(t *testing.T) {
	matrix := buildTestMatrix()
	classMap := map[string]map[string]failureCategoryDisplay{
		"node-003": {
			"mem_check": {FailureID: 104, Category: "NETWORK"},
			"gpu_burn":  {FailureID: 105, Category: "GPU"},
		},
	}
	subrow := map[string][]failureAnalysisView{
		"node-003": {
			{FailureID: 104, TestName: "mem_check", Source: "REGEX", Category: "NETWORK", Why: "bw asymmetry", Classified: true},
			{FailureID: 105, TestName: "gpu_burn", Source: "AGENT", Category: "GPU", Why: "GPU diagnostic failed", Classified: true},
			{FailureID: 106, TestName: "mem_check", Pending: "not classified yet"},
		},
	}
	m := &Module{logger: slogt.New(t), config: &ModuleConfig{CorrectionCaptureEnabled: true}}
	table, err := m.createSNSTMatrixTable("wf-rowid", matrix, classMap, subrow)
	if err != nil {
		t.Fatalf("createSNSTMatrixTable: %v", err)
	}
	rendered, err := table.RenderWithRequest(httptest.NewRequest(http.MethodGet, "/screen-test/report/snst-matrix/wf-rowid", nil))
	if err != nil {
		t.Fatalf("RenderWithRequest: %v", err)
	}
	root := parseReportHTML(t, string(rendered))
	for _, tc := range []struct{ id, candidates string }{{"104", "104 106"}, {"105", "105"}} {
		slot := reportElement(t, root, "data-testid", "prism-category-snst-matrix-"+tc.id)
		if got, _ := reportAttribute(slot, "data-matrix-failure-ids"); got != tc.candidates {
			t.Errorf("chip %s candidate IDs = %q, want %q", tc.id, got, tc.candidates)
		}
		toggle := reportElement(t, slot, "data-role", "subrow-toggle")
		if got, _ := reportAttribute(toggle, "data-row-id"); got != "node-003" {
			t.Errorf("chip %s row ID = %q, want node-003", tc.id, got)
		}
	}
	var carets int
	for _, caret := range reportElements(root, "icon-name", "caret") {
		if id, _ := reportAttribute(caret, "data-row-id"); id == "node-003" {
			carets++
		}
	}
	if carets != 1 {
		t.Errorf("node-003 has %d caret controls, want 1", carets)
	}
	for _, id := range []string{"104", "105", "106"} {
		reportElement(t, root, "data-testid", "prism-category-snst-analysis-"+id)
	}
}

// TestRenderTestDetailsTableSeedsTestNameFilter covers the report's test-name
// filter reaching the details table. Without it the table listed every test
// directly above an accordion that had been narrowed to one, and the filter
// has to survive into the table's own HTMX URLs or the first interaction with
// the table would drop it.
func TestRenderTestDetailsTableSeedsTestNameFilter(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	store := results.NewStore(db, nil)
	ctx := context.Background()

	nodeStatus := results.StatusFailed
	failed := func(name string) *parser.ParsedTest {
		return &parser.ParsedTest{
			TestName: name, Status: results.StatusFailed,
			Nodes:    []parser.ParsedNode{{Hostname: "node-001", HostStatus: &nodeStatus}},
			Failures: []parser.ParsedFailure{{TestName: name, ErrorMessage: "boom"}},
		}
	}
	summaryID, err := store.StoreResult(ctx, &parser.ParsedResult{
		Summary: &parser.ParsedSummary{
			RunID: "filter-seed-run", TestTimestamp: time.Now(), SchemaVersion: "1.0.1",
			TestType: results.TestTypeMNST, ResultPath: "s3://bucket/filter-seed/results.json",
			OverallPassed: false, TotalTests: 2, FailedTests: 2,
		},
		Results: []*parser.ParsedTest{failed("multinccl"), failed("nvlink_bw")},
	})
	if err != nil {
		t.Fatalf("StoreResult: %v", err)
	}

	m := &Module{logger: slogt.New(t), resultsStore: store}
	render := func(filter string) string {
		t.Helper()
		html, rErr := m.renderTestDetailsTableHTML(ctx, &reportTestDetailsTableParams{
			SummaryID: summaryID, WorkflowID: "wf-filter-seed",
			TestType: results.TestTypeMNST, TestNameFilter: filter,
		})
		if rErr != nil {
			t.Fatalf("renderTestDetailsTableHTML(%q): %v", filter, rErr)
		}
		return string(html)
	}

	unfiltered := render("")
	if !strings.Contains(unfiltered, "multinccl") || !strings.Contains(unfiltered, "nvlink_bw") {
		t.Fatal("unfiltered table should list both tests")
	}

	filtered := render("multinccl")
	if !strings.Contains(filtered, "multinccl") {
		t.Error("filtered table dropped the matching test")
	}
	if strings.Contains(filtered, "nvlink_bw") {
		t.Error("filtered table still lists a test the report filter excluded")
	}
	// The table drives its own updates over HTMX, so the filter has to ride the
	// sort URLs or it survives only the first paint. Asserting it appears
	// somewhere in the markup is not enough — the clear-filter chip carries a URL
	// that deliberately omits it.
	// Keyed on the sort buttons specifically: the clear-filter chip also carries
	// an hx-get with the current sort, and that one drops the filter on purpose.
	sortURLs := 0
	for _, frag := range strings.Split(filtered, "<nve-sort-button")[1:] {
		i := strings.Index(frag, `hx-get="`)
		if i < 0 {
			continue
		}
		rest := frag[i+len(`hx-get="`):]
		url := rest[:strings.Index(rest, `"`)]
		sortURLs++
		if !strings.Contains(url, "filter_"+results.ColTestName+"=multinccl") {
			t.Errorf("sort URL drops the filter, so sorting would reset it: %s", url)
		}
	}
	if sortURLs == 0 {
		t.Fatal("no sort buttons found; the round-trip assertion never ran")
	}
}

// TestCorrectionPickerOffersExactlyTheCanonicalCategories pins what the operator is
// offered against the taxonomy. Expecting validClassificationCategories instead
// would compare the picker's own slice to itself, letting a dropped category pass.
// The reach is wider than the UI: IsValidClassificationCategory gates the agent's
// choice and both write endpoints.
func TestCorrectionPickerOffersExactlyTheCanonicalCategories(t *testing.T) {
	// Literals, not the constants: the agent-side Starlark mirror hardcodes these
	// strings, so a change to a constant's value has to fail here rather than be
	// carried along by both sides of the comparison.
	canonical := []string{"GPU", "NETWORK", "MEMORY", "HEALTH", "INFRASTRUCTURE", "SOFTWARE", "UNKNOWN"}

	rendered := string(correctionCategoryOptions())

	offered := map[string]struct{}{}
	for _, frag := range strings.Split(rendered, `<option value="`)[1:] {
		offered[frag[:strings.Index(frag, `"`)]] = struct{}{}
	}
	if len(offered) != len(canonical) {
		t.Errorf("picker offers %d categories, want %d", len(offered), len(canonical))
	}

	for _, c := range canonical {
		if _, ok := offered[c]; !ok {
			t.Errorf("%q is in the taxonomy but the picker does not offer it", c)
		}
		if !IsValidClassificationCategory(c) {
			t.Errorf("%q is in the taxonomy but the endpoint rejects it", c)
		}
	}
	for c := range offered {
		if !IsValidClassificationCategory(c) {
			t.Errorf("picker offers %q, which the endpoint rejects", c)
		}
	}
	// Without a rejection the validator loops above pass for any input, since
	// everything they check is built from the same slice they are checking.
	if IsValidClassificationCategory("NOT_A_CATEGORY") {
		t.Error("IsValidClassificationCategory accepts an off-taxonomy value, so it gates nothing")
	}

	// The template still has to invoke the helper; rendering it correctly into a
	// picker nobody reaches would pass every assertion above.
	src, err := templateFS.ReadFile("templates/screen_test_report.html")
	if err != nil {
		t.Fatalf("read template: %v", err)
	}
	if !strings.Contains(string(src), "{{correctionCategoryOptions}}") {
		t.Error("the report template does not render the picker options from Go")
	}
}

// TestClassifierFlagsFromConfigMapsEachSwitch sets one config switch at a time,
// so a mapping that reads the wrong field fails here. The three switches are the
// same type and adjacent, and gating on the wrong one is silent: Edit simply
// stops appearing, or appears on a row seconds from a verdict.
func TestClassifierFlagsFromConfigMapsEachSwitch(t *testing.T) {
	cases := []struct {
		name   string
		config *ModuleConfig
		want   classifierFlags
	}{
		{"master alone", &ModuleConfig{FailureClassificationEnabled: true}, classifierFlags{classificationEnabled: true}},
		{"agent alone", &ModuleConfig{FailureClassificationAgentEnabled: true}, classifierFlags{agentEnabled: true}},
		{"regex alone", &ModuleConfig{FailureClassificationRegexEnabled: true}, classifierFlags{regexEnabled: true}},
		{"zero config reads as all off", &ModuleConfig{}, classifierFlags{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := &Module{config: tc.config}
			if got := m.classifierFlagsFromConfig(); got != tc.want {
				t.Errorf("classifierFlagsFromConfig() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func parseReportHTML(t *testing.T, markup string) *htmlparser.Node {
	t.Helper()
	root, err := htmlparser.Parse(strings.NewReader(markup))
	if err != nil {
		t.Fatalf("parse report HTML: %v", err)
	}
	return root
}

func reportAttribute(node *htmlparser.Node, key string) (string, bool) {
	for _, attr := range node.Attr {
		if attr.Key == key {
			return attr.Val, true
		}
	}
	return "", false
}

func reportElements(root *htmlparser.Node, key, value string) []*htmlparser.Node {
	var matches []*htmlparser.Node
	for node := range root.Descendants() {
		if got, ok := reportAttribute(node, key); ok && got == value {
			matches = append(matches, node)
		}
	}
	return matches
}

func reportElement(t *testing.T, root *htmlparser.Node, key, value string) *htmlparser.Node {
	t.Helper()
	matches := reportElements(root, key, value)
	if len(matches) != 1 {
		t.Fatalf("[%s=%q] matched %d elements, want 1", key, value, len(matches))
	}
	return matches[0]
}

func reportText(root *htmlparser.Node) string {
	var text strings.Builder
	for node := range root.Descendants() {
		if node.Type == htmlparser.TextNode {
			text.WriteString(node.Data)
		}
	}
	return strings.Join(strings.Fields(text.String()), " ")
}
