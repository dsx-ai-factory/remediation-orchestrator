// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func groupRow(id, resultID int64, step string, category, source *string) *results.FailureWithClassification {
	f := &results.ScreentestTestFailure{ID: id, ResultID: resultID}
	f.TestName = "nvssvt"
	f.ErrorMessage = "below baseline"
	f.FailureCategory = category
	if step != "" {
		f.TestStep = ptr(step)
	}
	return &results.FailureWithClassification{
		Failure: f,
		Classification: &results.FailureClassification{
			State:  results.ClassificationStateAgentClassified,
			Source: source,
		},
	}
}

// asSubCard mirrors the sub-card contract: the flat card, titled by test_step.
func asSubCard(fc *results.FailureWithClassification) prismFailureCardVM {
	card := prismFailureCard(fc)
	card.TestName = *fc.Failure.TestStep
	return card
}

func TestPrismGroupedFailureCards(t *testing.T) {
	const chipGPU = template.HTML(` <nve-badge status="accent" size="sm" container="flat">GPU</nve-badge>`)
	agent := ptr(results.ClassifierSourceAgent)
	gpu := ptr("GPU")

	flat := func(rows ...*results.FailureWithClassification) []prismFailureCardVM {
		cards := make([]prismFailureCardVM, 0, len(rows))
		for _, fc := range rows {
			cards = append(cards, prismFailureCard(fc))
		}
		return cards
	}

	cases := []struct {
		name string
		rows []*results.FailureWithClassification
		want func(rows []*results.FailureWithClassification) []prismFailureCardVM
	}{
		{
			"rows sharing a result group into sub-step cards",
			[]*results.FailureWithClassification{
				groupRow(1, 7, "step-a", gpu, agent),
				groupRow(2, 7, "step-b", gpu, agent),
				groupRow(3, 7, "step-c", gpu, agent),
			},
			func(rows []*results.FailureWithClassification) []prismFailureCardVM {
				return []prismFailureCardVM{{
					AnchorID: "result-7",
					TestName: "nvssvt",
					Chip:     chipGPU,
					Evidence: fmt.Sprintf(prismGroupEvidenceTemplate, 3, 7),
					Stage:    prismStageAgentFanOut,
					GroupTag: fmt.Sprintf(prismGroupTagTemplate, 3),
					Note:     fmt.Sprintf(prismGroupExplainerTemplate, 3, "nvssvt", 3),
					SubCards: []prismFailureCardVM{asSubCard(rows[0]), asSubCard(rows[1]), asSubCard(rows[2])},
				}}
			},
		},
		{
			"a single row never groups",
			[]*results.FailureWithClassification{groupRow(1, 7, "step-a", gpu, agent)},
			func(rows []*results.FailureWithClassification) []prismFailureCardVM {
				return flat(rows...)
			},
		},
		{
			"category disagreement renders flat",
			[]*results.FailureWithClassification{
				groupRow(1, 7, "step-a", gpu, agent),
				groupRow(2, 7, "step-b", ptr("NETWORK"), agent),
			},
			func(rows []*results.FailureWithClassification) []prismFailureCardVM {
				return flat(rows...)
			},
		},
		{
			"source disagreement renders flat",
			[]*results.FailureWithClassification{
				groupRow(1, 7, "step-a", gpu, agent),
				groupRow(2, 7, "step-b", gpu, ptr(results.ClassifierSourceRegex)),
			},
			func(rows []*results.FailureWithClassification) []prismFailureCardVM {
				return flat(rows...)
			},
		},
		{
			// Same category/source/stage, but the errored row renders a
			// different chip.
			"state disagreement renders flat",
			func() []*results.FailureWithClassification {
				rows := []*results.FailureWithClassification{
					groupRow(1, 7, "step-a", gpu, agent),
					groupRow(2, 7, "step-b", gpu, agent),
				}
				rows[1].Classification.State = results.ClassificationStateAgentErrored
				return rows
			}(),
			func(rows []*results.FailureWithClassification) []prismFailureCardVM {
				return flat(rows...)
			},
		},
		{
			// Corrections rewrite nothing on the row, so the group still
			// forms; the header must flag the override.
			"corrected member keeps the group and marks the header",
			func() []*results.FailureWithClassification {
				rows := []*results.FailureWithClassification{
					groupRow(1, 7, "step-a", gpu, agent),
					groupRow(2, 7, "step-b", gpu, agent),
				}
				rows[1].Correction = &results.ClassificationCorrection{
					OperatorCategory: ptr("NETWORK"),
					OriginalCategory: ptr("GPU"),
					CorrectedBy:      "op-1",
					CorrectedAt:      time.Date(2026, 8, 15, 10, 0, 0, 0, time.UTC),
				}
				return rows
			}(),
			func(rows []*results.FailureWithClassification) []prismFailureCardVM {
				return []prismFailureCardVM{{
					AnchorID:   "result-7",
					TestName:   "nvssvt",
					Chip:       chipGPU,
					Evidence:   fmt.Sprintf(prismGroupEvidenceTemplate, 2, 7),
					Stage:      prismStageAgentFanOut,
					GroupTag:   fmt.Sprintf(prismGroupTagTemplate, 2),
					Note:       fmt.Sprintf(prismGroupExplainerTemplate, 2, "nvssvt", 2),
					GroupBadge: badgeCorrected,
					SubCards:   []prismFailureCardVM{asSubCard(rows[0]), asSubCard(rows[1])},
				}}
			},
		},
		{
			// Guards the complementary path to the case above: badging every
			// group that holds a correction as CORRECTED passes that one and
			// fails this one.
			"a group whose corrections are all agreements is not an overrule",
			func() []*results.FailureWithClassification {
				rows := []*results.FailureWithClassification{
					groupRow(1, 7, "step-a", gpu, agent),
					groupRow(2, 7, "step-b", gpu, agent),
				}
				for _, r := range rows {
					r.Correction = &results.ClassificationCorrection{
						OperatorCategory: ptr("GPU"),
						OriginalCategory: ptr("GPU"),
						CorrectedBy:      "op-1",
						CorrectedAt:      time.Date(2026, 8, 15, 10, 0, 0, 0, time.UTC),
					}
				}
				return rows
			}(),
			func(rows []*results.FailureWithClassification) []prismFailureCardVM {
				return []prismFailureCardVM{{
					AnchorID:   "result-7",
					TestName:   "nvssvt",
					Chip:       chipGPU,
					Evidence:   fmt.Sprintf(prismGroupEvidenceTemplate, 2, 7),
					Stage:      prismStageAgentFanOut,
					GroupTag:   fmt.Sprintf(prismGroupTagTemplate, 2),
					Note:       fmt.Sprintf(prismGroupExplainerTemplate, 2, "nvssvt", 2),
					GroupBadge: badgeAgreed,
					SubCards:   []prismFailureCardVM{asSubCard(rows[0]), asSubCard(rows[1])},
				}}
			},
		},
		{
			// An agreement beside a correction nobody can attribute is not a
			// group-wide agreement, and it is not an overrule either.
			"a group mixing an agreement with an unpaired correction claims neither",
			func() []*results.FailureWithClassification {
				rows := []*results.FailureWithClassification{
					groupRow(1, 7, "step-a", gpu, agent),
					groupRow(2, 7, "step-b", gpu, agent),
				}
				corrected := time.Date(2026, 8, 15, 10, 0, 0, 0, time.UTC)
				rows[0].Correction = &results.ClassificationCorrection{
					OperatorCategory: ptr("GPU"),
					OriginalCategory: ptr("GPU"),
					CorrectedBy:      "op-1",
					CorrectedAt:      corrected,
				}
				rows[1].Correction = &results.ClassificationCorrection{
					OperatorCategory: ptr("GPU"),
					CorrectedBy:      "op-1",
					CorrectedAt:      corrected,
				}
				return rows
			}(),
			func(rows []*results.FailureWithClassification) []prismFailureCardVM {
				return []prismFailureCardVM{{
					AnchorID:   "result-7",
					TestName:   "nvssvt",
					Chip:       chipGPU,
					Evidence:   fmt.Sprintf(prismGroupEvidenceTemplate, 2, 7),
					Stage:      prismStageAgentFanOut,
					GroupTag:   fmt.Sprintf(prismGroupTagTemplate, 2),
					Note:       fmt.Sprintf(prismGroupExplainerTemplate, 2, "nvssvt", 2),
					GroupBadge: badgeRecorded,
					SubCards:   []prismFailureCardVM{asSubCard(rows[0]), asSubCard(rows[1])},
				}}
			},
		},
		{
			"rows never group across results",
			[]*results.FailureWithClassification{
				groupRow(1, 7, "step-a", gpu, agent),
				groupRow(2, 7, "step-b", gpu, agent),
				groupRow(3, 8, "step-c", gpu, agent),
			},
			func(rows []*results.FailureWithClassification) []prismFailureCardVM {
				group := prismFailureCardVM{
					AnchorID: "result-7",
					TestName: "nvssvt",
					Chip:     chipGPU,
					Evidence: fmt.Sprintf(prismGroupEvidenceTemplate, 2, 7),
					Stage:    prismStageAgentFanOut,
					GroupTag: fmt.Sprintf(prismGroupTagTemplate, 2),
					Note:     fmt.Sprintf(prismGroupExplainerTemplate, 2, "nvssvt", 2),
					SubCards: []prismFailureCardVM{asSubCard(rows[0]), asSubCard(rows[1])},
				}
				// Same test name as the group, different result — carries
				// the sibling note.
				sibling := prismFailureCard(rows[2])
				sibling.Note = fmt.Sprintf(prismGroupSiblingNoteTemplate, 8)
				return []prismFailureCardVM{group, sibling}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := prismGroupedFailureCards(tc.rows)
			if want := tc.want(tc.rows); !reflect.DeepEqual(got, want) {
				t.Errorf("prismGroupedFailureCards() =\n%s\nwant\n%s", prismCardDump(t, got), prismCardDump(t, want))
			}
		})
	}
}

// seedGroupedResult returns the result id and failure ids in insertion order.
func seedGroupedResult(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, summaryID int64, steps []string, category string) (int64, []int64) {
	t.Helper()
	ctx := t.Context()

	var resultID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
		VALUES (@tenant_uuid, @summary_id, 'nvssvt', '', @status)
		RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "summary_id": summaryID, "status": results.StatusFailed}).Scan(&resultID); err != nil {
		t.Fatalf("seed run_result: %v", err)
	}

	failureIDs := make([]int64, 0, len(steps))
	for _, step := range steps {
		var stepValue any
		if step != "" {
			stepValue = step
		}
		var failureID int64
		if err := pool.QueryRow(ctx, `
			INSERT INTO screentest_test_failures (tenant_uuid, result_id, test_name, test_step, error_message, failure_category)
			VALUES (@tenant_uuid, @result_id, 'nvssvt', @test_step, 'below baseline', @failure_category)
			RETURNING id`,
			pgx.NamedArgs{
				"tenant_uuid":      tenantUUID,
				"result_id":        resultID,
				"test_step":        stepValue,
				"failure_category": category,
			}).Scan(&failureID); err != nil {
			t.Fatalf("seed failure %q: %v", step, err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO screentest_failure_classifications (tenant_uuid, failure_id, state, source)
			VALUES (@tenant_uuid, @failure_id, @state, @source)`,
			pgx.NamedArgs{
				"tenant_uuid": tenantUUID,
				"failure_id":  failureID,
				"state":       results.ClassificationStateAgentClassified,
				"source":      results.ClassifierSourceAgent,
			}); err != nil {
			t.Fatalf("seed classification %q: %v", step, err)
		}
		failureIDs = append(failureIDs, failureID)
	}
	return resultID, failureIDs
}

// TestHandlePrismRunDetailGroupedSubSteps makes the template's
// {{if .SubCards}} and {{if .Note}} branches reachable: one grouped result
// plus a same-name flat sibling.
func TestHandlePrismRunDetailGroupedSubSteps(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	m, tenantUUID := newPrismRunsModuleOn(t, pool, true)

	summaryID := seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
		workflowID: "wf-grouped", childRunID: "child-grouped",
		hostnames: []string{"host-a"}, testType: results.TestTypeSNST,
		totalTests: 4, failedTest: 4,
		status: runAnalysisStatusCompleted, recommendation: RunRecommendationRetest,
		summaryText: "grouped sub-step failures, retest",
	})

	steps := []string{"cublas_fp8", "cublas_fp16", "dgemm"}
	groupResultID, groupFailureIDs := seedGroupedResult(t, pool, tenantUUID, summaryID, steps, "GPU")
	siblingResultID, _ := seedGroupedResult(t, pool, tenantUUID, summaryID, []string{""}, "NETWORK")

	// Two rows have indexed production runs; the third has none.
	seedAgentRun(t, pool, tenantUUID, "wf-sub-a", "run-sub-a", "COMPLETED", 0,
		map[string]any{"failure_id": groupFailureIDs[0], "mode": "production"})
	seedAgentRun(t, pool, tenantUUID, "wf-sub-b", "run-sub-b", "TIMED_OUT", 30*time.Second,
		map[string]any{"failure_id": groupFailureIDs[1], "mode": "production"})

	// An operator override on one member must surface on the group header.
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO screentest_classification_corrections
		  (tenant_uuid, failure_id, operator_category, original_category, corrected_by, corrected_at)
		VALUES (@tenant_uuid, @failure_id, 'NETWORK', 'GPU', 'op-test', now())`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "failure_id": groupFailureIDs[2]}); err != nil {
		t.Fatalf("insert correction: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/screen-test/prism-runs/%d", summaryID), nil)
	req = req.WithContext(ctxForTenant(t, tenantUUID))
	req.SetPathValue("summaryID", fmt.Sprint(summaryID))
	rec := httptest.NewRecorder()
	m.handlePrismRunDetail(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()

	wants := []string{
		fmt.Sprintf(prismGroupTagTemplate, 3),
		fmt.Sprintf(prismGroupEvidenceTemplate, 3, groupResultID),
		fmt.Sprintf(prismGroupExplainerTemplate, 3, "nvssvt", 3),
		fmt.Sprintf(prismGroupSiblingNoteTemplate, siblingResultID),
		fmt.Sprintf(`id="result-%d"`, groupResultID),
		"/system/agents/wf-sub-a?run_id=run-sub-a",
		"/system/agents/wf-sub-b?run_id=run-sub-b",
	}
	wants = append(wants, steps...)
	for _, id := range groupFailureIDs {
		wants = append(wants, fmt.Sprintf(`id="failure-%d"`, id))
	}
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}

	// One corrected member renders three CORRECTED badges: the group header,
	// the sub-card title line, and the sub-card's correction fork limb.
	if got := strings.Count(body, ">CORRECTED</nve-badge"); got != 3 {
		t.Errorf("rendered %d CORRECTED badges, want 3 (group header + sub-card line + fork limb)", got)
	}
}
