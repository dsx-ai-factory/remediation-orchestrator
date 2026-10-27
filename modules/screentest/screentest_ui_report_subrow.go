// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

/*
 * The per-node failure-analysis subrow on the SNST node-health matrix: one row
 * per failed test, carrying the classification PRISM produced for it.
 */

import (
	"encoding/json"
	"fmt"
	"html/template"
	"sort"
	"strconv"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

const (
	snstEmDash                    = "—"
	correctionReviewHeader        = "Category review"
	correctionConfirmPrefix       = "Confirm "
	correctionEditLabel           = "Edit"
	correctionRecordedLabel       = "Recorded"
	correctionModalTitle          = "Edit failure category"
	correctionPickerLabel         = "Failure category"
	correctionPickerPlaceholder   = "— Pick a category —"
	correctionSubmitLabel         = "Save category"
	correctionToastPrefix         = "Recorded as "
	correctionErrorTitle          = "Could not record category"
	correctionConflictTitle       = "Already recorded"
	correctionConflictDescription = "A category is already recorded for this failure. Reload to see the current category."
	correctionDisabledTitle       = "Correction capture is turned off"
	correctionProvenanceTitle     = "Operator correction"
)

// failedTestAnalysis is one row in a node's SNST failure-analysis subrow: the
// classification PRISM produced for a single failed test. Regex and agent rows
// are asymmetric — agent rows carry a description, regex rows carry the rule
// fields — so the view model holds both and the renderer picks per row.
//
// The classifier's confidence is deliberately absent. Its values are
// hand-authored per rule and documented as heuristic rather than calibrated, and
// they do not separate a rule that matched real error text from one that matched
// only a test name: 0.75 and 0.60 are each shared by evidence-based rules and a
// name-only fallback. Rendering the number implied a precision it does not have,
// and no view-layer mapping can recover the distinction. Source is kept because
// REGEX vs AGENT is a real, unambiguous provenance signal.
type failedTestAnalysis struct {
	FailureID  int64
	TestName   string
	Source     string // "REGEX", "AGENT", or "" when not classified yet
	Category   string // operator category if corrected, else PRISM category; "" = unclassified
	Why        string // agent: description; regex: normalized reason (+ root cause)
	Classified bool
	// PrismCategory and Corrected are kept apart from Category because Category
	// has already had operator precedence applied. Confirm has to post what PRISM
	// said, and the controls have to know whether anyone has answered yet, and
	// neither is recoverable once the two are collapsed into one field.
	PrismCategory string
	Corrected     bool
	// AnalysisPending marks a row whose classification has not settled, which is
	// when Edit is withheld.
	AnalysisPending bool
	AnalysisRunning bool
	// Pending is what to show in place of a category when Classified is false.
	// The classifier only writes the parent failure_category on success, so a
	// crashed, capped, or budget-skipped agent looks identical to one that has
	// not run — the classification state is the only thing that tells them apart.
	Pending string
}

// pendingLabel describes why a failure carries no category yet. A nil state
// means no classifier has touched the failure.
func pendingLabel(state *string) string {
	if state == nil {
		return "not classified yet"
	}
	switch *state {
	case results.ClassificationStateAgentRunning:
		return "classifying…"
	case results.ClassificationStateAgentErrored:
		return "classifier failed"
	case results.ClassificationStateAgentCapped:
		return "classifier hit its retry limit"
	case results.ClassificationStateBudgetExhausted:
		return "skipped — token budget"
	case results.ClassificationStateUnclassifiable:
		return "not classifiable"
	default:
		return "not classified yet"
	}
}

// buildNodeSubrowAnalysis groups every failed test's classification by hostname
// for the analysis subrow. Unlike buildNodeClassificationMap (chip display
// only), it carries the full asymmetric field set. Failures with no node
// hostname are dropped (count returned) — they cannot attach to a matrix row.
func buildNodeSubrowAnalysis(classifications []*FailureSummaryClassification, flags classifierFlags) (map[string][]failedTestAnalysis, int) {
	if len(classifications) == 0 {
		return nil, 0
	}
	out := make(map[string][]failedTestAnalysis)
	var noHostname int
	for _, c := range classifications {
		if c.Hostname == "" {
			noHostname++
			continue
		}
		out[c.Hostname] = append(out[c.Hostname], newFailedTestAnalysis(c, flags))
	}
	return out, noHostname
}

// analysisFields is the flattened input behind a failedTestAnalysis. The two
// surfaces carry the same information but reach it differently — the SNST batch
// query returns it on one row, the accordion splits it across a failure and its
// classification — so they adapt into this and share one builder.
type analysisFields struct {
	FailureID        int64
	TestName         string
	OperatorCategory *string
	Category         *string
	State            *string
	Source           *string
	Description      *string
	NormalizedReason *string
	LikelyRootCause  *string
	Flags            classifierFlags
}

// classifierFlags carries the module switches that decide whether a
// classification state is resting or in transit, rather than any property of the
// row. They are read live, so they can disagree with the snapshot the run started
// under.
type classifierFlags struct {
	classificationEnabled bool
	regexEnabled          bool // the only step that pulls failures in
	agentEnabled          bool
}

// classifierFlagsFromConfig reads the switches in one place so the two render
// paths cannot disagree about whether a state is still going to settle.
func (m *Module) classifierFlagsFromConfig() classifierFlags {
	return classifierFlags{
		classificationEnabled: m.config.FailureClassificationEnabled,
		regexEnabled:          m.config.FailureClassificationRegexEnabled,
		agentEnabled:          m.config.FailureClassificationAgentEnabled,
	}
}

// newAnalysis builds the row model shared by the SNST subrow and the
// MNST/MRST/WLST accordion. Operator corrections take precedence over the
// classifier category, so a row matches its cell chip after an override.
func newAnalysis(in analysisFields) failedTestAnalysis {
	a := failedTestAnalysis{FailureID: in.FailureID, TestName: in.TestName}
	if in.Category != nil {
		a.PrismCategory = *in.Category
	}
	switch {
	case in.OperatorCategory != nil && *in.OperatorCategory != "":
		a.Category = *in.OperatorCategory
		a.Corrected = true
	default:
		a.Category = a.PrismCategory
	}
	a.Classified = a.Category != ""
	if !a.Classified {
		a.Pending = pendingLabel(in.State)
		a.AnalysisPending = analysisPending(in.State, in.Flags)
		a.AnalysisRunning = in.State != nil && *in.State == results.ClassificationStateAgentRunning
	}
	source := ""
	if in.Source != nil {
		source = *in.Source
	}
	switch source {
	case results.ClassifierSourceAgent:
		// Agent rows carry a free-text description; regex rows carry rule fields.
		a.Source = "AGENT"
		if in.Description != nil {
			a.Why = *in.Description
		}
	case results.ClassifierSourceRegex:
		a.Source = "REGEX"
		a.Why = regexWhy(in.NormalizedReason, in.LikelyRootCause)
	}
	return a
}

// newFailedTestAnalysis adapts one row of the SNST batch classification query.
func newFailedTestAnalysis(c *FailureSummaryClassification, flags classifierFlags) failedTestAnalysis {
	return newAnalysis(analysisFields{
		FailureID:        c.FailureID,
		TestName:         c.TestName,
		OperatorCategory: c.OperatorCategory,
		Category:         c.Category,
		State:            c.ClassificationState,
		Source:           c.ClassifierSource,
		Description:      c.Description,
		NormalizedReason: c.NormalizedReason,
		LikelyRootCause:  c.LikelyRootCause,
		Flags:            flags,
	})
}

// newAccordionFailureAnalysis adapts the MNST/MRST/WLST accordion's inputs: the
// failure row carries the category and the regex rule fields, the classification
// row carries the source and the agent description, and the operator
// correction arrives from its own read. Any of the latter two may be absent.
func newAccordionFailureAnalysis(f *results.ScreentestTestFailure, c *results.FailureClassification, operatorCategory string, flags classifierFlags) failedTestAnalysis {
	in := analysisFields{
		FailureID:        f.ID,
		TestName:         f.TestName,
		Category:         f.FailureCategory,
		NormalizedReason: f.NormalizedReason,
		LikelyRootCause:  f.LikelyRootCause,
		Flags:            flags,
	}
	if operatorCategory != "" {
		in.OperatorCategory = &operatorCategory
	}
	if c != nil {
		in.State = &c.State
		in.Source = c.Source
		in.Description = c.Description
	}
	return newAnalysis(in)
}

// defaultOpenFailure picks the accordion row to open. Failures are ordered by
// ID, which says nothing about how much a row explains, so opening the first one
// regularly greeted the operator with "not classified yet" while the row holding
// the diagnosis stayed shut. Falls back to the first failure so a block with no
// classifications still opens something.
func defaultOpenFailure(failures []*results.ScreentestTestFailure, analysis map[int64]failedTestAnalysis) int64 {
	if len(failures) == 0 {
		return 0
	}
	for _, f := range failures {
		if a, ok := analysis[f.ID]; ok && a.Classified {
			return f.ID
		}
	}
	return failures[0].ID
}

// Keep a count slot for every category so edits can update the summary.
func accordionCategoryCounts(summaryID int64, counts map[string]int) template.HTML {
	id := strconv.FormatInt(summaryID, 10)
	var b strings.Builder
	fmt.Fprintf(&b, `<div data-category-counts data-testid="prism-category-counts-%s" nve-layout="row gap:xs align:wrap">`, id)
	for _, option := range classificationCategoryOptions {
		count := counts[option.Value]
		hidden := ""
		if count == 0 {
			hidden = " hidden"
		}
		fmt.Fprintf(&b,
			`<span data-category-count="%s" data-testid="prism-category-count-%s-%s" nve-layout="row gap:xxs align:center"%s>`+
				`<nve-badge status="accent" size="sm" container="flat">%s</nve-badge>`+
				`<span data-category-count-value data-testid="prism-category-count-value-%s-%s" nve-text="body sm muted">%d</span></span>`,
			template.HTMLEscapeString(option.Value), id, template.HTMLEscapeString(option.Value), hidden,
			template.HTMLEscapeString(categoryDisplayLabel(option.Value)), id,
			template.HTMLEscapeString(option.Value), count)
	}

	var pending []string
	for label, count := range counts {
		if count > 0 && !IsValidClassificationCategory(label) {
			pending = append(pending, label)
		}
	}
	sort.Strings(pending)
	for _, label := range pending {
		fmt.Fprintf(&b,
			`<span data-category-count="%s" nve-text="body sm muted"><span data-category-count-label>%s</span> `+
				`<span data-category-count-value>%d</span></span>`,
			template.HTMLEscapeString(label), template.HTMLEscapeString(label), counts[label])
	}
	b.WriteString(`</div>`)
	return template.HTML(b.String())
}

// regexWhy joins the regex rule fields (normalized reason, likely root cause)
// into the "why" column; regex rows carry no free-text description. Takes the
// fields rather than a row because the two surfaces reach them from different
// types — the SNST batch row and the failure row.
func regexWhy(normalizedReason, likelyRootCause *string) string {
	var parts []string
	if normalizedReason != nil && *normalizedReason != "" {
		parts = append(parts, *normalizedReason)
	}
	if likelyRootCause != nil && *likelyRootCause != "" {
		parts = append(parts, *likelyRootCause)
	}
	return strings.Join(parts, " · ")
}

// renderSNSTSubRow renders a node's failure-analysis subrow: one row per failed
// test with its PRISM classification. Returns "" for nodes with no failed tests
// so the accordion renders no toggle (all-pass rows get no caret).
func renderSNSTSubRow(analyses []failedTestAnalysis, correctionEnabled bool) template.HTML {
	if len(analyses) == 0 {
		return ""
	}
	// Diagnosis leads because it's the operator's deciding field. Category is the
	// trust check, Test and Source are provenance, and Category review trails because it
	// is what the operator adds rather than anything PRISM produced.
	//
	// Columns stay evenly divided: nve-grid-column's width attribute wants a fixed
	// px value, and on anything else a row sizes to its own content, so one long
	// diagnosis widens that row alone and it stops lining up with the header. Even
	// columns wrap the long ones instead, which keeps the whole diagnosis on screen.
	// The operator column is dropped rather than left standing empty. Capture is off on a
	// cluster until it is switched on, and a headed column with nothing under it
	// reads as a broken feature rather than a dormant one. A row that already
	// carries a correction keeps the column even after the flag goes off, so the
	// operator's own answer never disappears from the row that shows it.
	showOperatorColumn := correctionEnabled
	for _, a := range analyses {
		if a.Corrected {
			showOperatorColumn = true
			break
		}
	}
	headers := []string{"Diagnosis", "Category", "Test", "Source"}
	if showOperatorColumn {
		headers = append(headers, correctionReviewHeader)
	}
	grid := htmlutil.StaticGrid{
		Headers: headers,
	}
	for _, a := range analyses {
		test := template.HTML(template.HTMLEscapeString(a.TestName))
		source, why := a.Source, a.Why
		if source == "" {
			source = snstEmDash
		}
		if why == "" {
			why = snstEmDash
		}
		row := []template.HTML{
			template.HTML(template.HTMLEscapeString(why)),
			failureCategorySlot(
				failureCategoryDisplay{FailureID: a.FailureID, Category: a.Category, Corrected: a.Corrected},
				failureCategorySlotOptions{Surface: "snst-analysis", EmptyContent: snstCategoryStatus(a)},
			),
			test,
			template.HTML(template.HTMLEscapeString(source)),
		}
		if showOperatorColumn {
			row = append(row, correctionControls(a, correctionEnabled))
		}
		for i, cell := range row {
			row[i] = template.HTML(fmt.Sprintf(
				`<div data-testid="prism-snst-analysis-cell-%d">%s</div>`, a.FailureID, cell))
		}
		grid.Rows = append(grid.Rows, row)
	}
	// The border-left accent and tint mark this as subordinate detail on a matrix
	// dense enough that an indent alone doesn't read.
	//
	// The cell spans every matrix column, so uncapped the panel would run past the
	// right edge on a matrix wider than the viewport. cqw measures
	// .snst-matrix-scroll, the nearest ancestor that doesn't scroll horizontally,
	// and the subtrahend is this panel's own inset. Capping against the scroller
	// itself would need position: sticky, which the shared subrow cell blocks with
	// overflow-x: hidden.
	return template.HTML(
		`<div style="flex: 1; min-width: 0; display: flex; flex-direction: column; padding: var(--nve-ref-size-300) 0; padding-left: var(--nve-ref-size-400); border-left: 3px solid var(--nve-ref-color-blue-cobalt-500, #0071c5); background: color-mix(in oklab, var(--nve-sys-layer-container-background) 97%, var(--nve-ref-color-blue-cobalt-500, #0071c5) 3%)">` +
			`<div style="width: 100%; max-width: calc(100cqw - 16px - var(--nve-ref-size-400) - 3px); min-width: 0">` +
			string(grid.Render()) +
			`</div></div>`)
}

func snstCategoryStatus(a failedTestAnalysis) template.HTML {
	if a.Classified {
		return ""
	}
	label := a.Pending
	indicator := `<nve-icon name="question-mark-circle" size="sm" aria-hidden="true"></nve-icon>`
	switch {
	case a.AnalysisRunning:
		label = "Classifying…"
		indicator = `<nve-progress-ring size="xs" aria-hidden="true"></nve-progress-ring>`
	case a.AnalysisPending:
		label = "Pending"
		indicator = `<nve-icon name="clock" size="sm" aria-hidden="true"></nve-icon>`
	case label == "" || label == "not classified yet":
		label = "Unclassified"
	}
	return template.HTML(`<span nve-layout="row gap:xs align:center">` + indicator +
		`<span>` + template.HTMLEscapeString(label) + `</span></span>`)
}

// correctionCategoryOptions renders the picker's option list from the same slice
// the endpoint validates against, so a category reaches the picker and the
// validator together. Written out in the template instead, one side could carry
// a category the other rejects with a generic error.
//
// The rendered markup is handed to displayModal, which assigns it as HTML, so
// labels are escaped for that destination. html/template escapes the value again
// for the JavaScript string it is embedded in.
func correctionCategoryOptions() template.JS {
	var b strings.Builder
	for _, o := range classificationCategoryOptions {
		fmt.Fprintf(&b, `<option value="%s">%s</option>`,
			template.HTMLEscapeString(o.Value), template.HTMLEscapeString(o.Label))
	}
	return template.JS(b.String())
}

type correctionClientConfig struct {
	ModalTitle          string            `json:"modalTitle"`
	PickerLabel         string            `json:"pickerLabel"`
	PickerPlaceholder   string            `json:"pickerPlaceholder"`
	SubmitLabel         string            `json:"submitLabel"`
	ToastPrefix         string            `json:"toastPrefix"`
	ErrorTitle          string            `json:"errorTitle"`
	ConflictTitle       string            `json:"conflictTitle"`
	ConflictDescription string            `json:"conflictDescription"`
	DisabledTitle       string            `json:"disabledTitle"`
	ProvenanceTitle     string            `json:"provenanceTitle"`
	CategoryLabels      map[string]string `json:"categoryLabels"`
}

func correctionClientConfigJSON() (template.JS, error) {
	labels := make(map[string]string, len(classificationCategoryOptions))
	for _, option := range classificationCategoryOptions {
		labels[option.Value] = categoryDisplayLabel(option.Value)
	}

	raw, err := json.Marshal(correctionClientConfig{
		ModalTitle:          correctionModalTitle,
		PickerLabel:         correctionPickerLabel,
		PickerPlaceholder:   correctionPickerPlaceholder,
		SubmitLabel:         correctionSubmitLabel,
		ToastPrefix:         correctionToastPrefix,
		ErrorTitle:          correctionErrorTitle,
		ConflictTitle:       correctionConflictTitle,
		ConflictDescription: correctionConflictDescription,
		DisabledTitle:       correctionDisabledTitle,
		ProvenanceTitle:     correctionProvenanceTitle,
		CategoryLabels:      labels,
	})
	if err != nil {
		return "", fmt.Errorf("marshal correction client config: %w", err)
	}
	return template.JS(raw), nil
}

// analysisPending reports whether a verdict is still on its way, which is when
// Edit has to be withheld: a correction recorded mid-flight stores no
// classifier view, and only a later correction on the same failure supplies one.
//
// agent_running ignores the flags. The fan-out that claimed it replays under a
// workflow.SideEffect snapshot, so a live read cannot tell whether it will still
// write. The other two turn on whether a step runs at all, which config does
// answer: regex is the only step that pulls failures in, and the agent is the
// only thing that claims regex_unmatched.
//
// None of it separates "in flight" from "never coming" — an orphaned lock or a
// pre-pipeline failure both read as pending. Only the run's analysis status does.
func analysisPending(state *string, flags classifierFlags) bool {
	if state == nil {
		return flags.classificationEnabled && flags.regexEnabled
	}
	switch *state {
	case results.ClassificationStateAgentRunning:
		return true
	case results.ClassificationStateRegexUnmatched:
		return flags.classificationEnabled && flags.agentEnabled
	}
	return false
}

type failureCategoryDisplay struct {
	FailureID int64
	Category  string
	Corrected bool
}

type failureCategorySlotOptions struct {
	Surface          string
	RowID            string
	EmptyContent     template.HTML
	MatrixFailureIDs string
}

// Stable slots let one correction update every view of the failure.
func failureCategorySlot(display failureCategoryDisplay, opts failureCategorySlotOptions) template.HTML {
	id := strconv.FormatInt(display.FailureID, 10)
	candidates := ""
	if opts.MatrixFailureIDs != "" {
		candidates = ` data-matrix-failure-ids="` + template.HTMLEscapeString(opts.MatrixFailureIDs) + `"`
	}
	badgeHidden := ""
	emptyHidden := " hidden"
	if display.Category == "" {
		badgeHidden = " hidden"
		if opts.EmptyContent != "" {
			emptyHidden = ""
		}
	}
	icon := "information-circle-stroke"
	if display.Corrected {
		icon = "person"
	}
	toggle := ""
	title := ""
	if opts.RowID != "" {
		toggle = fmt.Sprintf(
			` data-role="subrow-toggle" data-row-id="%s" style="cursor: pointer"`,
			template.HTMLEscapeString(opts.RowID),
		)
		title = "Show failure analysis"
	} else if display.Corrected {
		title = correctionProvenanceTitle
	}
	return template.HTML(fmt.Sprintf(
		`<span data-role="prism-category" data-failure-id="%s" data-category="%s" data-testid="prism-category-%s-%s"%s>`+
			`<nve-badge data-category-badge status="accent" size="sm" container="flat" title="%s"%s%s>`+
			`<nve-icon data-category-provenance data-testid="prism-category-provenance-%s-%s" slot="prefix-icon" name="%s" size="sm"></nve-icon>`+
			`<span data-category-label data-testid="prism-category-label-%s-%s">%s</span></nve-badge>`+
			`<span data-category-empty nve-text="body sm muted"%s>%s</span></span>`,
		id,
		template.HTMLEscapeString(display.Category),
		template.HTMLEscapeString(opts.Surface),
		id,
		candidates,
		template.HTMLEscapeString(title),
		badgeHidden,
		toggle,
		template.HTMLEscapeString(opts.Surface),
		id,
		icon,
		template.HTMLEscapeString(opts.Surface),
		id,
		template.HTMLEscapeString(categoryDisplayLabel(display.Category)),
		emptyHidden,
		opts.EmptyContent,
	))
}

func failureCategorySlotForAnalysis(a failedTestAnalysis, surface, emptyLabel string) template.HTML {
	return failureCategorySlot(
		failureCategoryDisplay{FailureID: a.FailureID, Category: a.Category, Corrected: a.Corrected},
		failureCategorySlotOptions{Surface: surface, EmptyContent: template.HTML(template.HTMLEscapeString(emptyLabel))},
	)
}

// correctionControls renders the operator's Confirm/Edit affordance in its own
// trailing column rather than beside the category. The Category header names a
// value, so a control in that cell reads as another value. The extra column
// narrows the rest evenly, which costs no height because Diagnosis wraps.
//
// Both controls carry the same weight on purpose. These rows are the training
// set, so styling one above the other would bias what operators record.
//
// Confirm is offered only on an uncorrected classified row: it means "PRISM is
// right", which is not a statement anyone can make about a failure PRISM never
// classified. A corrected row keeps an Edit control instead, because the upsert
// accepts re-correction and a mislabel should not be permanent.
//
// Withholding Confirm there keeps the rendered controls consistent with the
// stored state. Confirm also carries an atomic uncorrected precondition, while
// Edit remains unconditional so an operator can revise an existing call.
func correctionControls(a failedTestAnalysis, captureEnabled bool) template.HTML {
	if !captureEnabled && !a.Corrected {
		return ""
	}
	id := strconv.FormatInt(a.FailureID, 10)
	var b strings.Builder
	// Wrap controls so Edit stays inside narrow SNST cells.
	fmt.Fprintf(&b, `<div nve-layout="row gap:sm align:center align:wrap" data-role="prism-review" data-failure-id="%s">`, id)
	recordedHidden := " hidden"
	if a.Corrected {
		// Rendered from the stored category so the recorded state survives a
		// reload rather than depending on the click handler having run.
		recordedHidden = ""
	}
	fmt.Fprintf(&b,
		`<nve-badge status="finished" container="flat" data-role="prism-recorded" data-testid="prism-recorded-%s"%s>`+
			`<nve-icon slot="prefix-icon" name="check" size="sm"></nve-icon>%s</nve-badge>`,
		id, recordedHidden, correctionRecordedLabel)
	if captureEnabled {
		// Confirm posts PrismCategory as-is. Withhold it for off-taxonomy values so
		// the endpoint cannot reject an offered action behind a generic error.
		if a.Classified && !a.Corrected && IsValidClassificationCategory(a.PrismCategory) {
			fmt.Fprintf(&b,
				`<nve-button size="sm" data-testid="prism-confirm-%s" data-role="prism-confirm" data-failure-id="%s" data-prism-category="%s"><nve-icon name="check" size="sm"></nve-icon>%s%s</nve-button>`,
				id, id, template.HTMLEscapeString(a.PrismCategory), correctionConfirmPrefix, template.HTMLEscapeString(categoryDisplayLabel(a.PrismCategory)))
		}
		if !a.AnalysisPending {
			fmt.Fprintf(&b,
				`<nve-button size="sm" data-testid="prism-edit-%s" data-role="prism-edit" data-failure-id="%s"><nve-icon name="edit" size="sm"></nve-icon>%s</nve-button>`,
				id, id, correctionEditLabel)
		}
	}
	b.WriteString(`</div>`)
	return template.HTML(b.String())
}

func subRowMuted(s string) template.HTML {
	return template.HTML(`<span nve-text="body sm muted">` + template.HTMLEscapeString(s) + `</span>`)
}
