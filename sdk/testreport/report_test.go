// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package testreport

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func decodeJSON(t *testing.T, data []byte) any {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestReportPreservesWireData(t *testing.T) {
	for _, input := range []string{
		`{}`,
		`null`,
		`{"retryable":false,"schema":""}`,
		`{"result":null,"message":"","exit_code":0,"retryable":null,"schema":null,"attempts":null}`,
		`{"attempts":[]}`,
		`{"result":"PASS","attempts":[null,{}, {"attempt":0,"retryable":false,"vendor_detail":{"value":9007199254740993,"empty":[],"missing":null}}],"execution_evidence":{"exit":7,"text":"line\nnext"},"extension":{"timings":[{"name":"step","duration":"1.234s"}],"fraction":1.234567890123456789}}`,
	} {
		t.Run(input, func(t *testing.T) {
			var report Report
			if err := json.Unmarshal([]byte(input), &report); err != nil {
				t.Fatal(err)
			}
			output, err := json.Marshal(report)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(decodeJSON(t, output), decodeJSON(t, []byte(input))) {
				t.Errorf("round trip = %s, want %s", output, input)
			}
		})
	}
}

func TestKnownFieldUpdatesPreserveOtherData(t *testing.T) {
	input := []byte(`{"result":"FAIL","category":null,"retryable":true,"attempts":[{"attempt":4,"result":"FAIL","retryable":true,"extension":{"id":9007199254740993}},{"attempt":2,"result":"PASS","retryable":false,"extension":[]}],"extension":{"timings":[{"duration":"1.125s"}],"fraction":1.234567890123456789}}`)
	var report Report
	if err := json.Unmarshal(input, &report); err != nil {
		t.Fatal(err)
	}
	report.Result = "PASS"
	report.Message = "finished"
	report.Retryable = false
	report.Attempts[0].Message = "first attempt"
	output, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	expected := decodeJSON(t, input).(map[string]any)
	expected["result"] = "PASS"
	expected["message"] = "finished"
	expected["retryable"] = false
	expected["attempts"].([]any)[0].(map[string]any)["message"] = "first attempt"
	if got := decodeJSON(t, output); !reflect.DeepEqual(got, expected) {
		t.Errorf("updated report = %s; want %#v", output, expected)
	}
}

func TestReportRawPassThrough(t *testing.T) {
	input := []byte(" { \"extension\" : {\"n\":9007199254740993}, \"result\" : \"PASS\", \"message\": \"<ok>\" } \n")
	report, err := Parse(input)
	if err != nil {
		t.Fatal(err)
	}
	output, err := report.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(output, input) {
		t.Errorf("raw report = %q, want %q", output, input)
	}
	output[0] = '['
	again, err := report.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again, input) {
		t.Fatal("caller changed stored report bytes")
	}
}

func TestReportLiteral(t *testing.T) {
	report := Report{Result: "FAIL", ExitCode: 7, Retryable: true, Schema: "v1.5.0", Attempts: []Attempt{{Attempt: 0, Result: "FAIL", Retryable: true}}}
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"result":"FAIL","exit_code":7,"retryable":true,"schema":"v1.5.0","attempts":[{"attempt":0,"result":"FAIL","retryable":true}]}`
	if !reflect.DeepEqual(decodeJSON(t, data), decodeJSON(t, []byte(want))) {
		t.Errorf("new report = %s", data)
	}
}

func TestReportRejectsMalformedKnownFields(t *testing.T) {
	for _, input := range []string{`{`, `[]`, `{"result":1}`, `{"exit_code":1.5}`, `{"retryable":"yes"}`, `{"attempts":[{"attempt":false}]}`} {
		var report Report
		if err := json.Unmarshal([]byte(input), &report); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
}

func TestNamedScalarsRoundTrip(t *testing.T) {
	type outcome string
	type exitCode int
	type retryable bool
	type measurement int64
	input, err := json.Marshal(struct {
		Result    outcome     `json:"result"`
		ExitCode  exitCode    `json:"exit_code"`
		Retryable retryable   `json:"retryable"`
		Extension measurement `json:"extension"`
	}{Result: "FAIL", ExitCode: 7, Retryable: true, Extension: 9223372036854775807})
	if err != nil {
		t.Fatal(err)
	}
	report, err := Parse(input)
	if err != nil {
		t.Fatal(err)
	}
	if report.Result != "FAIL" || report.ExitCode != 7 || !report.Retryable {
		t.Fatalf("decoded fields = %#v", report)
	}
	report.Message = "classified"
	output, err := report.JSON()
	if err != nil {
		t.Fatal(err)
	}
	expected := decodeJSON(t, input).(map[string]any)
	expected["message"] = "classified"
	if !reflect.DeepEqual(decodeJSON(t, output), expected) {
		t.Errorf("named scalar round trip = %s", output)
	}
}

func TestReportUpdatesCaseVariantsAndClearsFields(t *testing.T) {
	report, err := Parse([]byte(`{"Result":"FAIL","MESSAGE":"old","Retryable":true,"extension":null}`))
	if err != nil {
		t.Fatal(err)
	}
	report.Result = "PASS"
	report.Message = ""
	report.Retryable = false
	output, err := report.JSON()
	if err != nil {
		t.Fatal(err)
	}
	want := []byte(`{"result":"PASS","retryable":false,"extension":null}`)
	if !reflect.DeepEqual(decodeJSON(t, output), decodeJSON(t, want)) {
		t.Errorf("case update = %s", output)
	}
}

func TestReportAttemptsCanBeAppendedAndReordered(t *testing.T) {
	report, err := Parse([]byte(`{"attempts":[{"attempt":4,"extension":9007199254740993},{"attempt":2,"extension":[]}],"extension":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	report.Attempts[0], report.Attempts[1] = report.Attempts[1], report.Attempts[0]
	report.Attempts = append(report.Attempts, Attempt{Attempt: 5, Result: "PASS"})
	output, err := report.JSON()
	if err != nil {
		t.Fatal(err)
	}
	want := []byte(`{"attempts":[{"attempt":2,"extension":[]},{"attempt":4,"extension":9007199254740993},{"attempt":5,"result":"PASS","retryable":false}],"extension":{}}`)
	if !reflect.DeepEqual(decodeJSON(t, output), decodeJSON(t, want)) {
		t.Errorf("attempt updates = %s", output)
	}
}

// encoding/json applies aliases in source order and ignores null for scalars.
// Decode into a separate plain shape so the standard library is the oracle.
type aliasOutcome struct {
	Result    string         `json:"result"`
	Retryable bool           `json:"retryable"`
	Attempts  []aliasAttempt `json:"attempts"`
}

type aliasAttempt struct {
	Attempt   int    `json:"attempt"`
	Result    string `json:"result"`
	Retryable bool   `json:"retryable"`
}

func TestReportEditPreservesAliasValues(t *testing.T) {
	for _, input := range []string{
		`{"result":"FAIL","Result":"PASS","extension":9007199254740993}`,
		`{"Result":"PASS","result":"FAIL"}`,
		`{"result":"PASS","Result":null}`,
		`{"result":"PASS","result":null}`,
		`{"retryable":true,"Retryable":false}`,
		`{"attempts":[{"result":"FAIL"}],"Attempts":[{"result":"PASS"}]}`,
	} {
		t.Run(input, func(t *testing.T) {
			report, err := Parse([]byte(input))
			if err != nil {
				t.Fatal(err)
			}
			report.Message = "updated message"
			assertAliasOutcome(t, input, report)
		})
	}
}

func TestAttemptEditPreservesAliasValues(t *testing.T) {
	for _, attempt := range []string{
		`{"result":"FAIL","Result":"PASS","extension":{"id":9007199254740993}}`,
		`{"Result":"PASS","result":"FAIL"}`,
		`{"result":"PASS","result":null}`,
		`{"retryable":true,"Retryable":false}`,
		`{"attempt":9,"Attempt":2}`,
	} {
		t.Run(attempt, func(t *testing.T) {
			input := `{"attempts":[` + attempt + `]}`
			report, err := Parse([]byte(input))
			if err != nil {
				t.Fatal(err)
			}
			report.Attempts[0].Message = "updated message"
			assertAliasOutcome(t, input, report)
		})
	}
}

func assertAliasOutcome(t *testing.T, input string, report *Report) {
	t.Helper()
	var expected, actual aliasOutcome
	if err := json.Unmarshal([]byte(input), &expected); err != nil {
		t.Fatal(err)
	}
	output, err := report.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(output, &actual); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Errorf("edited report = %s; decoded outcome = %#v, want %#v", output, actual, expected)
	}
}

func TestRepeatedAttemptsPreserveOpaqueDataAfterEdit(t *testing.T) {
	for _, later := range []string{`{"result":"PASS","second_extension":{"duration":"1.25s"}}`, `null`, `{}`} {
		t.Run(later, func(t *testing.T) {
			input := `{"attempts":[{"attempt":1,"result":"FAIL","retryable":true,"extension":{"value":9007199254740993},"empty":[]}],"Attempts":[` + later + `]}`
			report, err := Parse([]byte(input))
			if err != nil {
				t.Fatal(err)
			}
			report.Attempts[0].Result = "SKIP"
			output, err := report.JSON()
			if err != nil {
				t.Fatal(err)
			}
			got := decodeJSON(t, output).(map[string]any)["attempts"].([]any)[0].(map[string]any)
			want := decodeJSON(t, []byte(`{"attempt":1,"result":"SKIP","retryable":true,"extension":{"value":9007199254740993},"empty":[]}`)).(map[string]any)
			if later != `null` && later != `{}` {
				want["second_extension"] = decodeJSON(t, []byte(`{"duration":"1.25s"}`))
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("edited attempts = %s, want %#v", output, want)
			}
		})
	}
}

func TestAttemptUnmarshalMergesExistingValue(t *testing.T) {
	attempt := Attempt{Attempt: 7, Result: "FAIL", Category: "synthetic", Retryable: true}
	for _, input := range []string{`{"result":"PASS","extension":9007199254740993}`, `null`, "{ \r\n\t }", `{"message":"updated","retryable":null}`, "{ \r\n\t }"} {
		if err := json.Unmarshal([]byte(input), &attempt); err != nil {
			t.Fatal(err)
		}
	}
	if attempt.Attempt != 7 || attempt.Result != "PASS" || attempt.Category != "synthetic" || !attempt.Retryable || attempt.Message != "updated" {
		t.Fatalf("merged attempt = %#v", attempt)
	}
	output, err := json.Marshal(attempt)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte(`{"attempt":7,"result":"PASS","category":"synthetic","retryable":null,"message":"updated","extension":9007199254740993}`)
	if !reflect.DeepEqual(decodeJSON(t, output), decodeJSON(t, want)) {
		t.Errorf("merged data = %s, want %s", output, want)
	}
}

func TestRepeatedAttemptsWithEmptyObjects(t *testing.T) {
	for _, empty := range []string{`{}`, `{ }`, "{\t}", "{\r}", "{\n}", "{ \r\n\t }"} {
		for _, pair := range [][2]string{
			{empty, `{"attempt":2,"result":"PASS","extension":9007199254740993}`},
			{`{"attempt":2,"result":"PASS","extension":9007199254740993}`, empty},
			{empty, empty},
			{`null`, empty},
			{empty, `null`},
		} {
			input := `{"attempts":[` + pair[0] + `],"Attempts":[` + pair[1] + `]}`
			t.Run(input, func(t *testing.T) {
				report, err := Parse([]byte(input))
				if err != nil {
					t.Fatal(err)
				}
				output, err := report.JSON()
				if err != nil || !bytes.Equal(output, []byte(input)) {
					t.Fatalf("unchanged report = %q, error = %v; want %q", output, err, input)
				}
				report.Attempts[0].Message = "updated"
				assertAliasOutcome(t, input, report)
				output, err = report.JSON()
				if err != nil {
					t.Fatal(err)
				}
				if bytes.Contains([]byte(input), []byte(`"extension"`)) && !bytes.Contains(output, []byte(`"extension":9007199254740993`)) {
					t.Errorf("extension lost after edit: %s", output)
				}
			})
		}
	}
}

func TestNewReportMetadataDefaults(t *testing.T) {
	for name, fields := range map[string]Report{
		"zero":           {},
		"success":        {Result: "PASS", Schema: "v1.5.0"},
		"failure":        {Result: "FAIL", Category: "test", Message: "synthetic failure", ExitCode: 7, Retryable: true},
		"attempts":       {Result: "PASS", Attempts: []Attempt{{Attempt: 1, Result: "FAIL", Retryable: true}, {Attempt: 2, Result: "PASS"}}},
		"empty_attempts": {Attempts: []Attempt{}},
	} {
		t.Run(name, func(t *testing.T) {
			plain, err := fields.JSON()
			if err != nil {
				t.Fatal(err)
			}
			want := decodeJSON(t, plain).(map[string]any)
			for _, key := range []string{"wfrun", "shoreline", "temporal"} {
				if _, ok := want[key]; ok {
					t.Fatalf("ordinary Report unexpectedly includes %s", key)
				}
				want[key] = map[string]any{}
			}
			report := NewReport(fields)
			data, err := report.JSON()
			if err != nil {
				t.Fatal(err)
			}
			if got := decodeJSON(t, data); !reflect.DeepEqual(got, want) {
				t.Errorf("new report = %s, want %#v", data, want)
			}
			report.Message = "updated"
			report.Result = ""
			report.Retryable = false
			want["message"] = "updated"
			delete(want, "result")
			want["retryable"] = false
			data, err = json.Marshal(report)
			if err != nil {
				t.Fatal(err)
			}
			if got := decodeJSON(t, data); !reflect.DeepEqual(got, want) {
				t.Errorf("edited fresh report = %s, want %#v", data, want)
			}
		})
	}
}
