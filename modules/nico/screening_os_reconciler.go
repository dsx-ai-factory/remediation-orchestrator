// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.
package nico

import (
	"errors"
	"fmt"
	"time"

	temporalclient "go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
)

const (
	// screeningOSReconcilerWorkflowName is the registered workflow type.
	screeningOSReconcilerWorkflowName = "nico_screening_operating_system_reconciler"

	// screeningOSReconcilerScheduleID names the Temporal schedule that reruns
	// the reconciler. The loader creates or updates it at every start, so a
	// rolled image or an added hall lands in the schedule's arguments, and
	// the default overlap policy skips a tick while a previous run still
	// polls, so two runs never race on one hall.
	screeningOSReconcilerScheduleID = "schedule_nico_screening_operating_system_reconciler"
)

// screeningListTimeout keeps the reconciler's listing short. The run polls on
// its own cadence, so a listing that kept retrying for the shared stub's half
// hour would hold a hall long past its sync_timeout. The activity is the
// module's list_operating_systems; only this stub's timeouts differ.
var screeningListTimeout = temporalutil.Timeout{
	StartToClose:    time.Minute,
	ScheduleToClose: 3 * time.Minute,
}

// screeningHall is one hall the run converges: the connection label the
// activities route by, and the site whose sync status NICo should report,
// since that site is the one instances boot from.
type screeningHall struct {
	Cluster string `json:"cluster"`
	SiteID  string `json:"site_id"`
}

// screeningOSReconcileArgs is everything the workflow needs, resolved from
// config when the spec is built so the workflow itself reads no config and
// replays the same way whatever the process is running now.
type screeningOSReconcileArgs struct {
	OperatingSystemName string          `json:"operating_system_name"`
	DataHalls           []screeningHall `json:"data_halls"`
	PollInterval        time.Duration   `json:"poll_interval"`
	SyncTimeout         time.Duration   `json:"sync_timeout"`
}

func (a *screeningOSReconcileArgs) validate() error {
	if a.OperatingSystemName == "" {
		return errors.New("operating system name is required")
	}
	if len(a.DataHalls) == 0 {
		return errors.New("at least one data hall is required")
	}
	for _, hall := range a.DataHalls {
		if hall.Cluster == "" {
			return errors.New("every data hall needs a cluster label")
		}
	}
	if a.PollInterval <= 0 || a.SyncTimeout <= 0 || a.PollInterval > a.SyncTimeout {
		return fmt.Errorf("poll interval %s and sync timeout %s must be positive with the interval no longer than the timeout", a.PollInterval, a.SyncTimeout)
	}
	return nil
}

type readScreeningCAPublicKeyArgs struct{}

// readScreeningCAPublicKeyResult carries the SSH CA public key the screening
// hosts must trust. The Vault-backed activity behind it is wired separately.
type readScreeningCAPublicKeyResult struct {
	PublicKey string `json:"public_key"`
}

// ScheduleSpecs hands the loader the reconciler schedule once the module has
// both a screening image to register and the activities to do it with. The
// first run fires on creation, then every reconcile_interval, so a hall that
// appears while Maestro is running is picked up without a restart.
func (m *Module) ScheduleSpecs(taskQueue string) []temporalclient.ScheduleOptions {
	if m.screeningReconcile == nil || m.listScreeningOSActFn == nil || m.readScreeningCAActFn == nil {
		return nil
	}
	return []temporalclient.ScheduleOptions{{
		ID: screeningOSReconcilerScheduleID,
		Spec: temporalclient.ScheduleSpec{
			Intervals: []temporalclient.ScheduleIntervalSpec{{Every: m.config.ScreeningImage.reconcileInterval()}},
		},
		Action: &temporalclient.ScheduleWorkflowAction{
			ID:        screeningOSReconcilerScheduleID,
			Workflow:  screeningOSReconcilerWorkflowName,
			Args:      []any{*m.screeningReconcile},
			TaskQueue: taskQueue,
		},
		TriggerImmediately: true,
	}}
}

// screeningReconcileArgs resolves the reconciler's start arguments from config
// once, at module construction, so a bad value is an error from NewModule and
// the spec builder has nothing left that can fail. Returns nil when no
// screening image is configured.
func (c ModuleConfig) screeningReconcileArgs() (*screeningOSReconcileArgs, error) {
	image := c.ScreeningImage
	if !image.configured() {
		return nil, nil
	}
	name, err := image.osName()
	if err != nil {
		return nil, fmt.Errorf("screening_image.image_sha: %w", err)
	}
	return &screeningOSReconcileArgs{
		OperatingSystemName: name,
		DataHalls:           c.screeningHalls(),
		PollInterval:        image.pollInterval(),
		SyncTimeout:         image.syncTimeout(),
	}, nil
}

// reconcileScreeningOperatingSystems makes sure every configured hall has the
// screening operating system registered and Synced on its site. Halls are
// independent NICo instances, so they run in parallel and one hall's failure
// never stops another. The error names every hall that did not converge, so
// the run is visibly failed in Temporal without blocking module load. The
// empty result is the shape the dynamic module loader accepts for workflows
// with arguments.
func (m *Module) reconcileScreeningOperatingSystems(ctx workflow.Context, args screeningOSReconcileArgs) (*struct{}, error) {
	if err := args.validate(); err != nil {
		return nil, fmt.Errorf("screening operating system reconciler: %w", err)
	}
	log := workflow.GetLogger(ctx)
	ca, err := m.readScreeningCAActFn(ctx, readScreeningCAPublicKeyArgs{}).Get(ctx)
	if err != nil {
		log.Error("nico.screening_os_reconciler: could not read the CA public key, no hall reconciled", "operating_system", args.OperatingSystemName, "error", err.Error())
		return nil, fmt.Errorf("read screening ca public key: %w", err)
	}

	hallErrs := make([]error, len(args.DataHalls))
	wg := workflow.NewWaitGroup(ctx)
	for i, hall := range args.DataHalls {
		wg.Add(1)
		workflow.Go(ctx, func(ctx workflow.Context) {
			defer wg.Done()
			hallErrs[i] = m.ensureScreeningOperatingSystem(ctx, hall, args, ca.PublicKey)
		})
	}
	wg.Wait(ctx)

	// Nothing waits on this run, so each failure is also logged where on-call
	// looks, not only recorded on the Temporal execution.
	var failed []error
	for i, hallErr := range hallErrs {
		if hallErr != nil {
			log.Error("nico.screening_os_reconciler: hall did not converge", "data_hall", args.DataHalls[i].Cluster, "operating_system", args.OperatingSystemName, "error", hallErr.Error())
			failed = append(failed, fmt.Errorf("data hall %q: %w", args.DataHalls[i].Cluster, hallErr))
		}
	}
	return nil, errors.Join(failed...)
}

// ensureScreeningOperatingSystem converges one hall: reuse the definition if
// it is there, create it if not, then wait for the site to sync it.
func (m *Module) ensureScreeningOperatingSystem(ctx workflow.Context, hall screeningHall, args screeningOSReconcileArgs, caPublicKey string) error {
	state, err := m.lookupScreeningOS(ctx, hall, args.OperatingSystemName, 0)
	if err != nil {
		return err
	}
	if state == nil {
		if state, err = m.createOrAdoptScreeningOS(ctx, hall, args, caPublicKey); err != nil {
			return err
		}
	}
	return m.awaitScreeningOperatingSystemSynced(ctx, hall, args, state)
}

// createOrAdoptScreeningOS registers the definition, or takes the one another
// run registered first. Success without Created means that run won the race,
// so the hall is listed once more and that object is adopted. The name is
// unique per tenant, so a second miss is a NICo inconsistency and is
// reported, since looping on it would hide the problem.
func (m *Module) createOrAdoptScreeningOS(ctx workflow.Context, hall screeningHall, args screeningOSReconcileArgs, caPublicKey string) (*OperatingSystem, error) {
	log := workflow.GetLogger(ctx)
	created, err := m.createScreeningOSActFn(ctx, CreateScreeningOperatingSystemArgs{DataHall: hall.Cluster, CAPublicKey: caPublicKey}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("create operating system %q: %w", args.OperatingSystemName, err)
	}
	// The activity names the object from the worker's live config while this
	// run reconciles the name it started with, so a config roll under a running
	// reconciler must surface here, whether the create succeeded or conflicted,
	// and not as a lookup that never finds anything.
	if created.Name != "" && created.Name != args.OperatingSystemName {
		return nil, fmt.Errorf("create returned operating system %q, this run reconciles %q: screening_image changed while it was running", created.Name, args.OperatingSystemName)
	}
	if !created.Success {
		return nil, fmt.Errorf("create operating system %q: %s", args.OperatingSystemName, created.Error)
	}
	if !created.Created {
		log.Info("nico.screening_os_reconciler: definition appeared during create, reusing it", "data_hall", hall.Cluster, "operating_system", args.OperatingSystemName)
		state, err := m.lookupScreeningOS(ctx, hall, args.OperatingSystemName, 0)
		if err != nil {
			return nil, err
		}
		if state == nil {
			return nil, fmt.Errorf("operating system %q reported as existing by NICo but not listed", args.OperatingSystemName)
		}
		return state, nil
	}
	log.Info("nico.screening_os_reconciler: created definition", "data_hall", hall.Cluster, "operating_system", created.Name, "operating_system_id", created.OperatingSystemID, "status", created.Status)
	return &OperatingSystem{ID: created.OperatingSystemID, Name: created.Name, Status: created.Status, IsActive: true}, nil
}

// lookupScreeningOS lists the hall's definitions through the module's shared
// list activity, filtered to the hall's site so the sync status that comes
// back is that site's, and picks ours out. Nil means the definition is not
// there. A positive within caps the listing's own timeouts, so a poll never
// outlives the sync window it serves; zero leaves the stub's defaults.
func (m *Module) lookupScreeningOS(ctx workflow.Context, hall screeningHall, name string, within time.Duration) (*OperatingSystem, error) {
	var options []temporalutil.ActivityOption
	if within > 0 && within < screeningListTimeout.ScheduleToClose {
		options = append(options,
			temporalutil.WithActivityScheduleToCloseTimeout(within),
			temporalutil.WithActivityStartToCloseTimeout(min(within, screeningListTimeout.StartToClose)),
		)
	}
	result, err := m.listScreeningOSActFn(ctx, ListOperatingSystemsArgs{DataHall: hall.Cluster, SiteID: hall.SiteID}, options...).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("list operating systems for %q: %w", name, err)
	}
	return selectScreeningOperatingSystem(result.OperatingSystems, name)
}

// selectScreeningOperatingSystem picks the screening OS out of a listing.
// NICo's listing has no exact-name filter (its query parameter is a fuzzy
// match), so the match is made here. An active definition wins; an inactive
// one is returned when it is all there is, so the status check reports it as
// deactivated instead of a create tripping over the name it still holds. Two
// active definitions with one name is a NICo inconsistency and is reported
// rather than guessed at.
func selectScreeningOperatingSystem(systems []*OperatingSystem, name string) (*OperatingSystem, error) {
	var active, inactive *OperatingSystem
	for _, system := range systems {
		if system == nil || system.Name != name {
			continue
		}
		if system.IsActive {
			if active != nil {
				return nil, fmt.Errorf("%d active operating systems are named %q", 2, name)
			}
			active = system
		} else if inactive == nil {
			inactive = system
		}
	}
	if active != nil {
		return active, nil
	}
	return inactive, nil
}

// awaitScreeningOperatingSystemSynced polls until the hall's site reports the
// definition Synced. A site in Error or Deleting, or a definition in Error or
// Deactivated, is terminal: image fields are immutable and the name is taken,
// so nothing can be recreated in place and a person has to look at the hall.
//
// sync_timeout is a bound on the run, not a hint: no read starts at or after
// the deadline, and each read is capped to the time left, so a NICo that
// stops answering cannot stretch a hall past its window and the failure the
// run reports is the timeout, with the read error attached.
func (m *Module) awaitScreeningOperatingSystemSynced(ctx workflow.Context, hall screeningHall, args screeningOSReconcileArgs, state *OperatingSystem) error {
	log := workflow.GetLogger(ctx)
	deadline := workflow.Now(ctx).Add(args.SyncTimeout)
	timedOut := func(readErr error) error {
		log.Warn("nico.screening_os_reconciler: sync timeout reached", "data_hall", hall.Cluster, "operating_system", args.OperatingSystemName, "operating_system_id", state.ID, "sync_timeout", args.SyncTimeout, "last_site_sync_status", state.SiteSyncStatus, "last_status", state.Status)
		if readErr != nil {
			return fmt.Errorf("operating system %q (%s) not synced after %s, last site sync status %q, last read failed: %w", args.OperatingSystemName, state.ID, args.SyncTimeout, state.SiteSyncStatus, readErr)
		}
		return fmt.Errorf("operating system %q (%s) not synced after %s, last site sync status %q", args.OperatingSystemName, state.ID, args.SyncTimeout, state.SiteSyncStatus)
	}
	for {
		// Terminal states win over a Synced site: a deactivated definition
		// can still carry a Synced association and nothing can boot from it.
		switch {
		case state.SiteSyncStatus == OperatingSystemSiteStatusError, state.SiteSyncStatus == OperatingSystemSiteStatusDeleting,
			state.Status == OperatingSystemStatusError, state.Status == OperatingSystemStatusDeactivated, !state.IsActive:
			return fmt.Errorf("operating system %q (%s) is %q on the hall's site with definition status %q, nothing safe to recreate", args.OperatingSystemName, state.ID, state.SiteSyncStatus, state.Status)
		case state.SiteSyncStatus == OperatingSystemSiteStatusSynced:
			log.Info("nico.screening_os_reconciler: definition synced", "data_hall", hall.Cluster, "operating_system", args.OperatingSystemName, "operating_system_id", state.ID)
			return nil
		}
		remaining := deadline.Sub(workflow.Now(ctx))
		if remaining <= 0 {
			return timedOut(nil)
		}
		// The last sleep is clipped so the deadline is checked on time and not
		// up to a full interval late.
		if err := workflow.Sleep(ctx, min(args.PollInterval, remaining)); err != nil {
			return err
		}
		if remaining = deadline.Sub(workflow.Now(ctx)); remaining <= 0 {
			return timedOut(nil)
		}
		next, err := m.lookupScreeningOS(ctx, hall, args.OperatingSystemName, remaining)
		if err != nil {
			if deadline.Sub(workflow.Now(ctx)) <= 0 {
				return timedOut(err)
			}
			return err
		}
		if next == nil {
			return fmt.Errorf("operating system %q (%s) disappeared while syncing", args.OperatingSystemName, state.ID)
		}
		state = next
	}
}
