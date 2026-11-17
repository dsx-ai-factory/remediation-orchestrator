// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ocisr

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func TestObservationPersistsAndResets(t *testing.T) {
	now := time.Date(2026, time.October, 13, 0, 0, 0, 0, time.UTC)
	j := &terminationObservationStore{pool: dbtest.NewMaestroTestDB(t), now: func() time.Time { return now.Add(48 * time.Hour) }}
	observe := func(instance, state string, at time.Time) *observeTerminationResult {
		t.Helper()
		r, err := j.Observe(t.Context(), observeTerminationArgs{InstanceID: instance, State: state, ObservedAt: at.Format(time.RFC3339Nano)})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := observe("instance-a", "TERMINATING", now); r.ElapsedSeconds != 0 {
		t.Fatal(r)
	}
	for step := 1; step <= 96; step++ {
		observe("instance-a", "TERMINATING", now.Add(time.Duration(step)*15*time.Minute))
	}
	r := observe("instance-a", "TERMINATING", now.Add(24*time.Hour))
	if r.ElapsedSeconds != 86400 {
		t.Fatalf("24h observation=%v", r)
	}
	r = observe("instance-a", "TERMINATING", now.Add(24*time.Hour+time.Second))
	if r.ElapsedSeconds != 86401 {
		t.Fatalf("over 24h observation=%v", r)
	}
	if r = observe("instance-b", "TERMINATING", now.Add(24*time.Hour)); r.ElapsedSeconds != 0 {
		t.Fatal("replacement inherited the clock")
	}
	observe("instance-a", "UNKNOWN", now.Add(24*time.Hour+time.Minute))
	if r = observe("instance-a", "TERMINATING", now.Add(24*time.Hour+2*time.Minute)); r.ElapsedSeconds != 0 {
		t.Fatal("unavailable read did not reset clock")
	}
	if r = observe("instance-a", "TERMINATING", now.Add(25*time.Hour)); r.ElapsedSeconds != 0 {
		t.Fatal("observation gap did not reset clock")
	}
}

func TestObservationRejectsInvalidInputBeforeStoring(t *testing.T) {
	now := time.Date(2026, time.October, 13, 0, 0, 0, 0, time.UTC)
	j := &terminationObservationStore{now: func() time.Time { return now }}
	for name, args := range map[string]observeTerminationArgs{
		"future":        {InstanceID: "instance-a", State: "TERMINATING", ObservedAt: now.Add(time.Hour).Format(time.RFC3339Nano)},
		"bad timestamp": {InstanceID: "instance-a", State: "TERMINATING", ObservedAt: "yesterday"},
		"unknown state": {InstanceID: "instance-a", State: "terminating", ObservedAt: now.Format(time.RFC3339Nano)},
		"empty state":   {InstanceID: "instance-a", ObservedAt: now.Format(time.RFC3339Nano)},
		"blank id":      {InstanceID: " ", State: "TERMINATING", ObservedAt: now.Format(time.RFC3339Nano)},
		"spaced id":     {InstanceID: "instance a", State: "TERMINATING", ObservedAt: now.Format(time.RFC3339Nano)},
	} {
		_, err := j.Observe(t.Context(), args)
		if err == nil || strings.Contains(err.Error(), "not configured") {
			t.Fatalf("%s: validation did not reject before the database: %v", name, err)
		}
	}
	// Within the allowed skew the request is valid and only then needs the database.
	_, err := j.Observe(t.Context(), observeTerminationArgs{InstanceID: "instance-a", State: "TERMINATING", ObservedAt: now.Add(time.Minute).Format(time.RFC3339Nano)})
	if err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("valid observation was rejected by validation: %v", err)
	}
}

func TestNextTerminationObservationClockRules(t *testing.T) {
	t0 := time.Date(2026, time.October, 13, 0, 0, 0, 0, time.UTC)
	running := terminationObservation{State: "TERMINATING", FirstSeen: t0, LastSeen: t0.Add(10 * time.Minute)}
	cases := []struct {
		name  string
		prev  terminationObservation
		state string
		at    time.Time
		first time.Time
	}{
		{"first observation starts clock", terminationObservation{}, "TERMINATING", t0, t0},
		{"continuous keeps clock", running, "TERMINATING", t0.Add(25 * time.Minute), t0},
		{"exactly 30m gap keeps clock", running, "TERMINATING", t0.Add(40 * time.Minute), t0},
		{"gap over 30m restarts clock", running, "TERMINATING", t0.Add(40*time.Minute + time.Nanosecond), t0.Add(40*time.Minute + time.Nanosecond)},
		{"UNKNOWN clears clock", running, "UNKNOWN", t0.Add(11 * time.Minute), time.Time{}},
		{"TERMINATED clears clock", running, "TERMINATED", t0.Add(11 * time.Minute), time.Time{}},
		{"after UNKNOWN a new clock starts", terminationObservation{State: "UNKNOWN", LastSeen: t0}, "TERMINATING", t0.Add(time.Minute), t0.Add(time.Minute)},
	}
	for _, c := range cases {
		got := nextTerminationObservation(c.prev, c.state, c.at)
		if !got.FirstSeen.Equal(c.first) || got.State != c.state || !got.LastSeen.Equal(c.at) {
			t.Errorf("%s: got %+v", c.name, got)
		}
	}
}

func nonRetryable(err error) bool {
	var app *temporal.ApplicationError
	return errors.As(err, &app) && app.NonRetryable()
}

func TestObservationCallerErrorsAreNotRetried(t *testing.T) {
	j := &terminationObservationStore{}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	cases := map[string]observeTerminationArgs{
		"malformed instance": {InstanceID: "bad id", State: "RUNNING", ObservedAt: now},
		"unknown state":      {InstanceID: "test-instance", State: "SLEEPING", ObservedAt: now},
		"bad timestamp":      {InstanceID: "test-instance", State: "RUNNING", ObservedAt: "yesterday"},
		"future timestamp":   {InstanceID: "test-instance", State: "RUNNING", ObservedAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)},
	}
	for name, args := range cases {
		if _, err := j.Observe(context.Background(), args); !nonRetryable(err) {
			t.Fatalf("%s: error=%v", name, err)
		}
	}
}

func TestTerminationObservationEncodingRoundTrips(t *testing.T) {
	at := time.Date(2026, 11, 12, 10, 0, 0, 123456789, time.UTC)
	for _, in := range []terminationObservation{
		{},
		{State: "TERMINATING", FirstSeen: at, LastSeen: at.Add(time.Minute)},
		{State: "UNKNOWN", LastSeen: at},
	} {
		raw, err := in.encode()
		if err != nil {
			t.Fatal(err)
		}
		out, err := decodeTerminationObservation(raw)
		if err != nil {
			t.Fatal(err)
		}
		if out.State != in.State || !out.FirstSeen.Equal(in.FirstSeen) || !out.LastSeen.Equal(in.LastSeen) {
			t.Fatalf("round trip changed %+v into %+v", in, out)
		}
	}
	if _, err := decodeTerminationObservation([]byte(`{"first_seen":"not a time"}`)); err == nil {
		t.Fatal("expected an error for a malformed timestamp")
	}
	// Observe inserts an empty object before its first read, so that must decode cleanly.
	if o, err := decodeTerminationObservation([]byte(`{}`)); err != nil || o.State != "" || !o.FirstSeen.IsZero() {
		t.Fatalf("empty object decoded as %+v, %v", o, err)
	}
}
