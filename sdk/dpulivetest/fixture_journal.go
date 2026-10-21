// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package dpulivetest

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"time"
)

type fixtureJournal struct {
	Case                   *Case
	Powers, Sets, Attempts int
	SubmittedAt            time.Time
	OriginalConfig         string
	Replicas               int
}

// Persist before forwarding so a crashed proxy never silently forgets a
// potentially accepted action. A nonempty journal requires operator review.
func (f *fixture) checkpointLocked() error {
	state := fixtureJournal{Case: f.active, Powers: f.powers, Sets: f.sets, Attempts: f.attempts, SubmittedAt: f.submittedAt, OriginalConfig: f.originalConfig, Replicas: f.replicas}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(f.cfg.Fixture.StateFile), ".fixture-journal-*")
	if err != nil {
		return errors.New("write private fixture journal failed")
	}
	defer file.Close()
	defer os.Remove(file.Name())
	if err = file.Chmod(0o600); err != nil {
		return err
	}
	if _, err = file.Write(raw); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err = os.Rename(file.Name(), f.cfg.Fixture.StateFile); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(f.cfg.Fixture.StateFile))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (f *fixture) checkpoint() error { f.mu.Lock(); defer f.mu.Unlock(); return f.checkpointLocked() }

func (f *fixture) beginAction(tc Case, kind string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.active == nil || f.quarantined || !reflect.DeepEqual(*f.active, tc) {
		return errors.New("fixture dispatch no longer owns an active case")
	}
	f.attempts++
	if f.actionStarted {
		if err := f.checkpointLocked(); err != nil {
			return err
		}
		return errors.New("fixture detected duplicate dispatch attempt")
	}
	f.actionStarted = true
	f.submittedAt = time.Now().UTC()
	if kind == "restart" {
		f.powers++
	} else {
		f.sets++
	}
	return f.checkpointLocked()
}

func (f *fixture) loadJournal() error {
	raw, err := os.ReadFile(f.cfg.Fixture.StateFile)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var journal fixtureJournal
	if err = json.Unmarshal(raw, &journal); err != nil {
		return errors.New("fixture journal is unreadable; operator review required")
	}
	if journal.Case == nil {
		return nil
	}
	approved := false
	for _, tc := range f.cfg.Cases {
		if reflect.DeepEqual(tc, *journal.Case) {
			approved = true
		}
	}
	if !approved {
		return errors.New("held fixture journal target differs from approved manifest")
	}
	f.active = journal.Case
	f.powers = journal.Powers
	f.sets = journal.Sets
	f.attempts = journal.Attempts
	f.submittedAt = journal.SubmittedAt
	f.originalConfig = journal.OriginalConfig
	f.replicas = journal.Replicas
	f.actionStarted = true
	f.quarantined = true
	return f.relay.baselineFor(*journal.Case)
}
