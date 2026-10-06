// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package ocisr

import (
	"errors"
	"fmt"
	"time"

	"github.com/oracle/oci-go-sdk/v65/cims"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
)

// supportRequest represents an OCI support request/incident in Starlark
type supportRequest struct {
	incident                 cims.Incident
	incidentEventsSignalName string
	closeIncidentFn          temporalutil.ExecuteActivityFunc[closeIncidentArgs, closeIncidentResult]

	createSrSignalFn signalstore.CreatePollerSignalFunc
	removeSrSignalFn signalstore.RemovePollerSignalFunc

	onIncidentEventErrors []error

	rt *scriptrt.Runtime
}

func (r *supportRequest) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"key": scriptrt.MakeStarValue("The incident key.", r.incident.Key),
		"subscribe_to_incident_events": scriptrt.MakeStarFn(
			"Subscribe to incident events.",
			[]scriptrt.Param{
				{
					Name: "on_incident_event_fn",
					Doc:  "A function to invoke when there is a change in incident detected. The function will receive 2 arguments: previous_state (type: ocisr.IncidentState) and current_state (type: ocisr.IncidentState).",
				},
			},
			[]scriptrt.Return{},
			func(t *starlark.Thread, onIncidentEventFn *starlark.Function) error {
				ctx, ok := scriptrt.TemporalWorkflowContextFromThread(t)
				if !ok {
					return errors.New("cannot call poll_async from outside temporal workflow")
				}

				if onIncidentEventFn == nil {
					return errors.New("on_incident_event_fn is required")
				}

				// Get the incident key
				if r.incident.Key == nil {
					return errors.New("incident key is missing")
				}

				key := *r.incident.Key

				l := workflow.GetLogger(ctx)
				l = log.With(l, "IncidentKey", key)

				// checking if we already have subscribed to incident events
				if r.incidentEventsSignalName != "" {
					l.Info("Incident is already subscribed to events, so skipping subscribing to incident events again", "SignalName", r.incidentEventsSignalName)
					return nil
				}

				// fetch the workflow info, which is needed to subscribe to incident events
				info := workflow.GetInfo(ctx)

				// subscribe to the initial incident events synchronously as we want to make
				// sure this is successful before proceeding
				err := r.SubscribeToIncidentEvents(ctx, info, *r.incident.Ticket.TimeUpdated)
				if err != nil {
					return err
				}

				timeout := 7 * 24 * time.Hour
				ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
					StartToCloseTimeout:    timeout,     // timeout for receiving one incident event
					ScheduleToCloseTimeout: timeout * 2, // timeout for incident to close
				})

				// asynchronously handle incident events
				workflow.Go(ctx, func(ctx workflow.Context) {
					l := workflow.GetLogger(ctx)
					l = log.With(l, "IncidentKey", key)

					for {
						signalName := r.incidentEventsSignalName
						l = log.With(l, "SignalName", signalName)

						var incidentEvent incidentChangeEvent
						l.Info("Waiting for incident event")
						more := workflow.GetSignalChannel(ctx, signalName).Receive(ctx, &incidentEvent)
						if !more {
							l.Info("channel is closed, so exiting the incident event handler")
							break
						}

						// process event
						l.Info("Received incident event", "IncidentEvent", incidentEvent)
						if _, err = scriptrt.ExecuteFn(ctx, r.rt, onIncidentEventFn, map[string]any{"previous_state": &incidentEvent.PreviousState, "current_state": &incidentEvent.CurrentState}); err != nil {
							r.onIncidentEventErrors = append(r.onIncidentEventErrors, err)
							l.Error("on_incident_event_fn returned an error", "Error", err)
						}

						// if the incident is closed, unsubscribe from future incident event notifications
						incident := incidentEvent.CurrentState
						if incident.LifecycleState == cims.LifecycleStateClosed {
							l.Info("incident ticket is now closed, so unsubscribing from changes")

							err = r.UnsubscribeFromIncidentEvents(ctx, signalName)
							if err != nil {
								l.Warn("Failed to unsubscribe from incident events but ignoring it as we are exiting from handling future events", "Error", err)
								break
							}
						}

						// reaching here means we still want to receive more incident events
						// resubscribing for incident events to only receive events occur after TimeUpdated
						err = r.UnsubscribeFromIncidentEvents(ctx, signalName)
						if err != nil {
							l.Error("Failed to unsubscribe from incident events", "Error", err)
							break
						}

						err = r.SubscribeToIncidentEvents(ctx, info, *incident.TimeUpdated)
						if err != nil {
							l.Error("Failed to resubscribe to incident events", "Error", err)
							break
						}
					}
				})

				return nil
			},
		),
		"close": scriptrt.MakeStarFn(
			"Close the incident.",
			[]scriptrt.Param{
				{Name: "comment", Doc: "A comment to add to the incident.", Optional: true, Default: ""},
			},
			[]scriptrt.Return{},
			func(t *starlark.Thread, comment string) error {
				ctx, ok := scriptrt.TemporalWorkflowContextFromThread(t)
				if !ok {
					return errors.New("cannot call close from outside temporal workflow")
				}

				l := workflow.GetLogger(ctx)

				// Get the incident key
				if r.incident.Key == nil {
					return errors.New("incident key is missing")
				}

				l = log.With(l, "IncidentKey", *r.incident.Key)

				if r.incidentEventsSignalName != "" {
					l.Info("Unsubscribing from incident events", "SignalName", r.incidentEventsSignalName)
					err := r.UnsubscribeFromIncidentEvents(ctx, r.incidentEventsSignalName)
					if err != nil {
						l.Error("Failed to unsubscribe from incident events", "Error", err)
					}
				}

				l.Info("Closing incident", "Comment", comment)
				result, err := r.closeIncidentFn(ctx, closeIncidentArgs{
					IncidentKey: *r.incident.Key,
					Comment:     comment,
				}).Get(ctx)
				if err != nil {
					l.Error("Failed to close OCI incident", "Error", err)
					return fmt.Errorf("failed to close OCI incident: %w", err)
				}

				l.Info("Incident closed")

				// Update the incident in-place
				r.incident = result.Incident

				return nil
			},
		),
	}
}

func (r *supportRequest) SubscribeToIncidentEvents(ctx workflow.Context, info *workflow.Info, timeUpdated int) error {
	res, err := r.createSrSignalFn(ctx, signalstore.CreatePollerSignalArgs{
		Metadata: map[string]any{
			signalOciSrIncidentMetadataIncidentKey: *r.incident.Key,
			signalOciSrIncidentMetadataTimeUpdated: timeUpdated,
		},
	}).Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to subscribe to incident events: %w", err)
	}

	// updating the signal name on the support request
	r.incidentEventsSignalName = res.SignalName

	return nil
}

func (r *supportRequest) UnsubscribeFromIncidentEvents(ctx workflow.Context, signalName string) error {
	_, err := r.removeSrSignalFn(ctx, signalstore.RemoveSignalArgs{
		SignalName: signalName,
	}).Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to unsubscribe from incident events: %w", err)
	}

	// updating the signal name on the support request
	r.incidentEventsSignalName = ""

	return nil
}
