// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package testreport provides a consumer view of test results without requiring
// the producer's execution environment or metadata types.
package testreport

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Report exposes the fields consumers use to classify a test. Other producer
// data stays in the wire representation, including unknown nested objects.
// Decode a fresh report for each result; unmarshalling replaces previous data.
type Report struct {
	Result    string    `json:"result,omitempty"`
	Category  string    `json:"category,omitempty"`
	Message   string    `json:"message,omitempty"`
	ExitCode  int       `json:"exit_code,omitempty"`
	Retryable bool      `json:"retryable"`
	Attempts  []Attempt `json:"attempts,omitempty"`
	Schema    string    `json:"schema"`
	wire      wireData
}

// Attempt retains producer extensions when a consumer updates an outcome.
type Attempt struct {
	Attempt   int    `json:"attempt"`
	Result    string `json:"result,omitempty"`
	Category  string `json:"category,omitempty"`
	Message   string `json:"message,omitempty"`
	Retryable bool   `json:"retryable"`
	wire      wireData
}

// Parse retains the complete input bytes for callers that expose the original
// report. encoding/json trims surrounding whitespace before UnmarshalJSON.
func Parse(data []byte) (*Report, error) {
	var report Report
	if err := report.UnmarshalJSON(data); err != nil {
		return nil, err
	}
	return &report, nil
}

// JSON returns the original bytes when no typed field has changed. Changed
// reports retain all unmodified data but may have different whitespace/key order.
func (r Report) JSON() ([]byte, error) { return r.MarshalJSON() }

type reportFields Report

type attemptFields Attempt

type wireData struct {
	original []byte
	baseline []byte
}

func (r *Report) UnmarshalJSON(data []byte) error {
	var fields reportFields
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	baseline, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	*r = Report(fields)
	r.wire = wireData{original: bytes.Clone(data), baseline: baseline}
	return nil
}

func (r Report) MarshalJSON() ([]byte, error) {
	current, err := json.Marshal(reportFields(r))
	if err != nil {
		return nil, err
	}
	return r.wire.merge(current)
}

func (a *Attempt) UnmarshalJSON(data []byte) error {
	// encoding/json reuses slice elements across repeated arrays. Decode into
	// their existing state so omitted fields and null keep the prior values.
	fields := attemptFields(*a)
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	original := bytes.Clone(data)
	if a.wire.original != nil || a.Attempt != 0 || a.Result != "" || a.Category != "" || a.Message != "" || a.Retryable {
		previous, err := a.MarshalJSON()
		if err != nil {
			return err
		}
		original = mergeAttemptObjects(previous, original)
	}
	baseline, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	*a = Attempt(fields)
	a.wire = wireData{original: original, baseline: baseline}
	return nil
}

func mergeAttemptObjects(previous, incoming []byte) []byte {
	previous = bytes.TrimSpace(previous)
	incoming = bytes.TrimSpace(incoming)
	if bytes.Equal(incoming, []byte("null")) {
		return previous
	}
	if bytes.Equal(previous, []byte("null")) {
		return incoming
	}
	// Both inputs were validated as an object or null. Retaining their members
	// in decode order carries opaque data through later edits that collapse
	// multiple source arrays into one array of effective attempts.
	merged := appendObjectMembers([]byte{'{'}, previous)
	merged = appendObjectMembers(merged, incoming)
	return append(merged, '}')
}

func (a Attempt) MarshalJSON() ([]byte, error) {
	current, err := json.Marshal(attemptFields(a))
	if err != nil {
		return nil, err
	}
	return a.wire.merge(current)
}

func (w wireData) merge(current []byte) ([]byte, error) {
	if w.original == nil {
		return current, nil
	}
	if bytes.Equal(current, w.baseline) {
		return bytes.Clone(w.original), nil
	}
	// RawMessage avoids float64 conversion of extension values and preserves
	// omitted, null and empty values when their typed counterpart is unchanged.
	var baseline, updated map[string]json.RawMessage
	if err := json.Unmarshal(w.baseline, &baseline); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(current, &updated); err != nil {
		return nil, err
	}
	changed := make(map[string]bool)
	for key, value := range baseline {
		if !bytes.Equal(value, updated[key]) {
			changed[key] = true
		}
	}
	for key, value := range updated {
		if bytes.Equal(value, baseline[key]) {
			delete(updated, key)
		} else {
			changed[key] = true
		}
	}

	// Keep untouched members in source order, including duplicate keys and
	// case aliases. encoding/json applies them in that order; sorting them can
	// change an outcome even when only a different field was edited.
	decoder := json.NewDecoder(bytes.NewReader(w.original))
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	output := []byte{'{'}
	if token == json.Delim('{') {
		for decoder.More() {
			keyToken, keyErr := decoder.Token()
			if keyErr != nil {
				return nil, keyErr
			}
			key := keyToken.(string)
			var value json.RawMessage
			if decodeErr := decoder.Decode(&value); decodeErr != nil {
				return nil, decodeErr
			}
			if fieldChanged(changed, key) {
				continue
			}
			member, marshalErr := json.Marshal(map[string]json.RawMessage{key: value})
			if marshalErr != nil {
				return nil, marshalErr
			}
			output = appendObjectMembers(output, member)
		}
	}
	replacements, err := json.Marshal(updated)
	if err != nil {
		return nil, err
	}
	output = appendObjectMembers(output, replacements)
	return append(output, '}'), nil
}

func fieldChanged(fields map[string]bool, name string) bool {
	for key := range fields {
		if strings.EqualFold(key, name) {
			return true
		}
	}
	return false
}

func appendObjectMembers(output, object []byte) []byte {
	members := bytes.TrimSpace(object[1 : len(object)-1])
	if len(members) == 0 {
		return output
	}
	if len(output) > 1 {
		output = append(output, ',')
	}
	return append(output, members...)
}
