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

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

const (
	// screeningOSReconcilerWorkflowName is the registered workflow type.
	screeningOSReconcilerWorkflowName = "nico_screening_operating_system_reconciler"

	// screeningOSReconcilerScheduleID names the Temporal schedule that reruns
	// the reconciler. The loader creates or updates it at every start, so a
	// new manifest URL or an added hall lands in the schedule's arguments,
	// and the default overlap policy skips a tick while a previous run is
	// still going, so two runs never race on one hall.
	screeningOSReconcilerScheduleID = "schedule_nico_screening_operating_system_reconciler"
)

// screeningStepTimeout keeps a single reconciler step short. The schedule
// reruns hourly, so a step that kept retrying on its own for the default half
// hour would hold a run long past the point where the next run should take
// over. The listing and the CA read run the module's shared activities on
// these timeouts instead of the stubs' own, and the create and manifest
// activities register with them.
var screeningStepTimeout = temporalutil.Timeout{
	StartToClose:    time.Minute,
	ScheduleToClose: 3 * time.Minute,
}

// screeningOSReconcileArgs is everything the workflow needs, resolved from
// config when the spec is built so the workflow itself reads no config and
// replays the same way whatever the process is running now. The definition
// name is not among them: it depends on the manifest and the CA key, which
// every run reads afresh so a republished image or a rotated key is picked
// up without a restart.
type screeningOSReconcileArgs struct {
	// OSNamePrefix is the configured base name and separator; the run appends
	// the ISO digest and the content hash it derives from what it read.
	OSNamePrefix string   `json:"os_name_prefix"`
	ManifestURL  string   `json:"manifest_url"`
	DataHalls    []string `json:"data_halls"`
}

func (a *screeningOSReconcileArgs) validate() error {
	if a.OSNamePrefix == "" {
		return errors.New("operating system name prefix is required")
	}
	if a.ManifestURL == "" {
		return errors.New("manifest url is required")
	}
	if len(a.DataHalls) == 0 {
		return errors.New("at least one data hall is required")
	}
	return nil
}

// ScheduleSpecs hands the loader the reconciler schedule once the module has
// a screening image to register, the Vault SSH table whose CA the definition
// carries, and the activities to do it with. The first run fires on creation,
// then every reconcile_interval, so a hall that appears while Remediation
// Orchestrator is running is picked up without a restart. Validate already
// refuses an image without the ssh table; the check here keeps a run from ever
// starting that could only fail on the CA read.
func (m *Module) ScheduleSpecs(taskQueue string) []temporalclient.ScheduleOptions {
	if m.screeningReconcile == nil || m.config.SSH == nil ||
		m.listScreeningOSActFn == nil || m.createScreeningOSActFn == nil ||
		m.fetchSSHUserCAPublicKeyActFn == nil || m.fetchScreeningManifestActFn == nil {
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
// once, at module construction. Returns nil when no screening image is
// configured.
func (c ModuleConfig) screeningReconcileArgs() *screeningOSReconcileArgs {
	image := c.ScreeningImage
	if !image.configured() {
		return nil
	}
	return &screeningOSReconcileArgs{
		OSNamePrefix: image.osNamePrefix(),
		ManifestURL:  image.ManifestURL,
		DataHalls:    c.screeningHallClusterNames(),
	}
}

// screeningOSTarget is the definition one run converges every hall on. It is
// fixed once the CA key and the manifest are read, so every hall gets the
// same object however long the run takes.
type screeningOSTarget struct {
	name        string
	manifest    *ScreeningImageManifest
	caPublicKey string
}

// reconcileScreeningOperatingSystems makes sure every configured hall has the
// screening operating system registered and Ready. Halls are independent NICo
// instances, so they run in parallel and one hall's failure never stops
// another. The error names every hall that did not converge, so the run is
// visibly failed in Temporal without blocking module load. The empty result
// is the shape the dynamic module loader accepts for workflows with
// arguments.
func (m *Module) reconcileScreeningOperatingSystems(ctx workflow.Context, args screeningOSReconcileArgs) (*struct{}, error) {
	if err := args.validate(); err != nil {
		return nil, fmt.Errorf("screening operating system reconciler: %w", err)
	}
	if m.fetchSSHUserCAPublicKeyActFn == nil {
		// NewModule always builds the stub and ScheduleSpecs withholds the
		// schedule without it, so only a manual start on a hand-built module
		// reaches this. Refusing it beats calling a nil stub, which would
		// panic and have Temporal retry the workflow task forever.
		return nil, errors.New("screening ca public key activity is not wired")
	}
	log := workflow.GetLogger(ctx)
	// Capped like every other step; see screeningStepTimeout.
	ca, err := m.fetchSSHUserCAPublicKeyActFn(ctx, FetchSSHUserCAPublicKeyArgs{},
		temporalutil.WithActivityStartToCloseTimeout(screeningStepTimeout.StartToClose),
		temporalutil.WithActivityScheduleToCloseTimeout(screeningStepTimeout.ScheduleToClose),
	).Get(ctx)
	if err != nil {
		log.Error("nico.screening_os_reconciler: could not read the CA public key, no hall reconciled", "manifest_url", args.ManifestURL, "error", err.Error())
		return nil, fmt.Errorf("read screening ca public key: %w", err)
	}
	manifest, err := m.fetchScreeningManifestActFn(ctx, fetchScreeningImageManifestArgs{ManifestURL: args.ManifestURL}).Get(ctx)
	if err != nil {
		log.Error("nico.screening_os_reconciler: could not read the image manifest, no hall reconciled", "manifest_url", args.ManifestURL, "error", err.Error())
		return nil, fmt.Errorf("fetch screening image manifest: %w", err)
	}
	// The documents are rendered here only to name the object; both renderers
	// are pure, so the replay sees the same name, and a manifest or key that
	// cannot render fails the run once instead of once per hall.
	bootScript, err := renderScreeningBootScript(manifest)
	if err != nil {
		log.Error("nico.screening_os_reconciler: manifest does not render to a boot script, no hall reconciled", "manifest_url", args.ManifestURL, "error", err.Error())
		return nil, fmt.Errorf("render screening boot script: %w", err)
	}
	userData, err := renderScreeningUserData(ca.PublicKey)
	if err != nil {
		log.Error("nico.screening_os_reconciler: CA public key does not render to user data, no hall reconciled", "error", err.Error())
		return nil, fmt.Errorf("render screening user data: %w", err)
	}
	target := screeningOSTarget{
		name:        screeningOSName(args.OSNamePrefix, manifest.ISOSha256, bootScript, userData),
		manifest:    manifest,
		caPublicKey: ca.PublicKey,
	}

	hallErrs := make([]error, len(args.DataHalls))
	wg := workflow.NewWaitGroup(ctx)
	for i, hall := range args.DataHalls {
		wg.Add(1)
		workflow.Go(ctx, func(ctx workflow.Context) {
			defer wg.Done()
			hallErrs[i] = m.ensureScreeningOperatingSystem(ctx, hall, target)
		})
	}
	wg.Wait(ctx)

	// Nothing waits on this run, so each failure is also logged where on-call
	// looks, not only recorded on the Temporal execution.
	var failed []error
	for i, hallErr := range hallErrs {
		if hallErr != nil {
			log.Error("nico.screening_os_reconciler: hall did not converge", "data_hall", args.DataHalls[i], "operating_system", target.name, "error", hallErr.Error())
			failed = append(failed, fmt.Errorf("data hall %q: %w", args.DataHalls[i], hallErr))
		}
	}
	return nil, errors.Join(failed...)
}

// ensureScreeningOperatingSystem converges one hall: reuse the definition if
// it is there, create it if not, then confirm it is usable. Since the name
// pins the content, a definition found under it is the one this run would
// create.
func (m *Module) ensureScreeningOperatingSystem(ctx workflow.Context, hall string, target screeningOSTarget) error {
	state, err := m.lookupScreeningOS(ctx, hall, target.name)
	if err != nil {
		return err
	}
	if state == nil {
		if state, err = m.createOrAdoptScreeningOS(ctx, hall, target); err != nil {
			return err
		}
	}
	if err = screeningDefinitionUsable(target.name, state); err != nil {
		return err
	}
	workflow.GetLogger(ctx).Info("nico.screening_os_reconciler: definition ready", "data_hall", hall, "operating_system", target.name, "operating_system_id", state.ID)
	return nil
}

// createOrAdoptScreeningOS registers the definition, or takes the one another
// run registered first. Success without Created means that run won the race,
// so the hall is listed once more and that object is adopted. The name is
// unique per tenant, so a second miss is a NICo inconsistency and is
// reported, since looping on it would hide the problem.
func (m *Module) createOrAdoptScreeningOS(ctx workflow.Context, hall string, target screeningOSTarget) (*OperatingSystem, error) {
	log := workflow.GetLogger(ctx)
	created, err := m.createScreeningOSActFn(ctx, CreateScreeningOperatingSystemArgs{
		DataHall:    hall,
		Manifest:    *target.manifest,
		CAPublicKey: target.caPublicKey,
	}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("create operating system %q: %w", target.name, err)
	}
	// The activity names the object from the worker's live os_name and its
	// own rendering while this run reconciles the name it derived at the
	// start, so a config or worker roll under a running reconciler must
	// surface here, whether the create succeeded or conflicted, and not as a
	// listing that never finds anything.
	if created.Name != "" && created.Name != target.name {
		return nil, fmt.Errorf("create returned operating system %q, this run reconciles %q: screening_image or the worker changed while it was running", created.Name, target.name)
	}
	if !created.Success {
		return nil, fmt.Errorf("create operating system %q: %s", target.name, created.Error)
	}
	if !created.Created {
		log.Info("nico.screening_os_reconciler: definition appeared during create, reusing it", "data_hall", hall, "operating_system", target.name)
		return m.relistScreeningOS(ctx, hall, target.name, "reported as existing by NICo but not listed")
	}
	log.Info("nico.screening_os_reconciler: created definition", "data_hall", hall, "operating_system", created.Name, "operating_system_id", created.OperatingSystemID, "status", created.Status)
	if created.Status == "" {
		// A create response without a status is not a verdict on the
		// definition; read it back rather than fail the hall on an echo.
		return m.relistScreeningOS(ctx, hall, target.name, "created but not listed")
	}
	return &OperatingSystem{ID: created.OperatingSystemID, Name: created.Name, Status: created.Status, IsActive: created.IsActive}, nil
}

// relistScreeningOS reads a definition NICo has just told us about; not
// finding it is reported with the caller's words for how NICo spoke of it.
func (m *Module) relistScreeningOS(ctx workflow.Context, hall, name, missing string) (*OperatingSystem, error) {
	state, err := m.lookupScreeningOS(ctx, hall, name)
	if err != nil {
		return nil, err
	}
	if state == nil {
		return nil, fmt.Errorf("operating system %q %s", name, missing)
	}
	return state, nil
}

// lookupScreeningOS lists the hall's iPXE definitions through the module's
// shared list activity and picks ours out. No site filter is sent: an iPXE
// definition belongs to the tenant and carries no site association. Nil
// means the definition is not there.
func (m *Module) lookupScreeningOS(ctx workflow.Context, hall, name string) (*OperatingSystem, error) {
	result, err := m.listScreeningOSActFn(ctx, ListOperatingSystemsArgs{DataHall: hall, Type: OperatingSystemTypeIPXE}).Get(ctx)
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
				return nil, fmt.Errorf("more than one active operating system is named %q", name)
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

// screeningDefinitionUsable is a single check, not a poll: NICo marks an iPXE
// definition Ready as it creates it, there is no site sync to wait for, and
// the API documents no other transition for the type. Error and Deactivated
// are terminal with the name still taken, so nothing can be recreated in
// place and a person has to look at the hall; any other status, or an
// inactive definition, is reported for the same reason rather than waited
// on, and the next scheduled run checks again.
func screeningDefinitionUsable(name string, state *OperatingSystem) error {
	if state.Status == OperatingSystemStatusReady && state.IsActive {
		return nil
	}
	if !state.IsActive {
		return fmt.Errorf("operating system %q (%s) is inactive with status %q; nothing safe to recreate under that name", name, state.ID, state.Status)
	}
	return fmt.Errorf("operating system %q (%s) has status %q, want %s; nothing safe to recreate under that name", name, state.ID, state.Status, OperatingSystemStatusReady)
}
