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
	"context"
	"fmt"
	"time"

	"github.com/oracle/oci-go-sdk/v65/cims"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
)

const (
	activityFetchIncidentsStartToCloseTimeout    = 5 * time.Minute
	activityFetchIncidentsScheduleToCloseTimeout = 30 * time.Minute

	pollerPollingInterval = 5 * time.Minute

	SignalOciSrIncident                    = "ocisr.incident"
	signalOciSrIncidentMetadataIncidentKey = "incidentKey"
	signalOciSrIncidentMetadataTimeUpdated = "timeUpdated"
)

func (m *Module) createSrPoller(w worker.Worker, sig *signalstore.Module) {
	reg := sig.RegisterPollerWorkflow(w, ModuleName, SignalOciSrIncident, m.srSignalFilter, pollerPollingInterval, nil)
	m.srPollerReg = reg
	m.createSrSignalFn = reg.CreateSignalFn
	m.removeSrSignalFn = reg.RemoveSignalFn
}

func (m *Module) srSignalFilter(ctx workflow.Context, args signalstore.SignalFilterArgs) (*signalstore.SignalFilterResult, error) {
	l := workflow.GetLogger(ctx)

	incidentSignals := make(map[string]signalstore.Signal)
	incidentKeys := make([]string, 0, len(args.Signals))
	for _, sig := range args.Signals {
		key := sig.Metadata[signalOciSrIncidentMetadataIncidentKey].(string)
		incidentSignals[key] = sig
		incidentKeys = append(incidentKeys, key)
	}

	// Fetching only those incidents whose keys are in the incidentKeys slice
	ociIncidents, err := m.fetchIncidentsFromOciFn(ctx, fetchIncidentsFromOciArgs{
		IncidentKeys: incidentKeys,
	}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch active incidents: %w", err)
	}

	// identify all incidents that are new and we need to send notifications for
	newIncidentsKeys := make([]string, 0)
	newIncidentsStates := make(map[string]incidentState, 0)
	for _, fi := range ociIncidents.Incidents {
		key := fi.Key
		sig, ok := incidentSignals[key]
		if !ok {
			// No one is subscribed to this incident, so moving on. This really shouldn't happen as
			// the incidents we fetched from the signal store should always have subscribers.
			l.Info("No one is subscribed to incident", "IncidentKey", key)
			continue
		}

		// Extracting the timeUpdated from the signal metadata. The subscriber
		// only wants to be notified of changes that happened after this time.
		timeUpdated, ok := sig.Metadata[signalOciSrIncidentMetadataTimeUpdated]
		if !ok {
			// This should never happen as we require timeUpdated to be specified
			// when subscribing for incident notifications.
			l.Warn("Signal metadata timeUpdated is missing for incident", "IncidentKey", key)
			continue
		}

		// Converting the timeUpdated from "any" type to an int.
		timeUpdatedFloat, ok := timeUpdated.(float64)
		if !ok {
			l.Error("Failed to convert signal metadata timeUpdated to float64", "IncidentKey", key, "TimeUpdated", timeUpdated, "Error", err)
			continue
		}
		timeUpdatedInt := int(timeUpdatedFloat)

		if fi.TimeUpdated == nil {
			// I am not sure if this ever happens. I am adding this check because TimeUpdated
			// is an optional field in the OCI's ListIncident API response. Notifying the subscriber
			// on an incident with missing timeUpdated may cause noise, so we will NOT notify.
			l.Info("Incident has no time updated and notifying to subscriber may cause noise, so skipping record",
				"IncidentKey", key,
				"Incident", fi,
			)
			continue
		} else if *fi.TimeUpdated <= timeUpdatedInt {
			// Reaching here means the fetched incident was updated at an earlier time than the time subscriber
			// is interested in, so we will NOT notify the subscriber.
			l.Info("Subscriber is not interested in an incident that was updated at an earlier time, so skipping record",
				"IncidentKey", key,
				"SignalTimeUpdated", timeUpdatedInt,
				"FetchedIncidentTimeUpdated", *fi.TimeUpdated,
			)
			continue
		}

		newIncidentsStates[key] = fi
		newIncidentsKeys = append(newIncidentsKeys, key)
	}

	// only fetch incidents from db that we need to notify subscribers about
	dbIncidents, err := m.fetchIncidentsFromDatabaseFn(ctx, fetchIncidentsFromDatabaseArgs{
		IncidentKeys: newIncidentsKeys,
	}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch incidents from database: %w", err)
	}

	filtered := make([]signalstore.Signal, 0)
	filteredArgs := make([]any, 0)

	l.Info("Merging incidents from database with incidents from OCI")
	for _, fi := range dbIncidents.Incidents {
		sig, ok := incidentSignals[fi.Key]
		if !ok {
			continue
		}

		filtered = append(filtered, sig)
		filteredArgs = append(filteredArgs, incidentChangeEvent{
			PreviousState: fi,
			CurrentState:  newIncidentsStates[fi.Key],
		})

		delete(newIncidentsStates, fi.Key)
	}

	l.Info("Adding incidents which couldn't be fetched from database")
	for _, key := range newIncidentsKeys {
		sig, ok := incidentSignals[key]
		if !ok {
			continue
		}

		if _, ok := newIncidentsStates[key]; !ok {
			// we have already processed this incident, so skipping it
			continue
		}

		filtered = append(filtered, sig)
		filteredArgs = append(filteredArgs, incidentChangeEvent{
			PreviousState: incidentState{},
			CurrentState:  newIncidentsStates[key],
		})
	}

	l.Info("Writing OCI incidents to database")
	_, err = m.updateIncidentsInDatabaseFn(ctx, updateIncidentsInDatabaseArgs{
		Incidents: ociIncidents.Incidents,
	}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to update incidents in database: %w", err)
	}

	l.Info("Num of incidents to notify", "Num", len(filtered))
	return &signalstore.SignalFilterResult{
		Filtered: filtered,
		Args:     filteredArgs,
	}, nil
}

type (
	fetchIncidentsFromOciArgs struct {
		IncidentKeys []string
	}
	fetchIncidentsFromOciResult struct {
		Incidents []incidentState
	}
)

func (a *ocisrActivities) fetchIncidentsFromOci(ctx context.Context, args fetchIncidentsFromOciArgs) (*fetchIncidentsFromOciResult, error) {
	l := activity.GetLogger(ctx)

	if len(args.IncidentKeys) == 0 {
		l.Info("no incident keys to fetch incidents for")
		return &fetchIncidentsFromOciResult{
			Incidents: []incidentState{},
		}, nil
	}

	client, err := a.getIncidentClient()
	if err != nil {
		return nil, err
	}

	requestedKeys := make(map[string]struct{})
	for _, key := range args.IncidentKeys {
		requestedKeys[key] = struct{}{}
	}

	l.Info("Fetching incidents from OCI", "RequestedIncidentKeys", args.IncidentKeys)
	incidents := make([]incidentState, 0)
	fetchedKeys := make([]string, 0)
	var page *string
	for _, state := range []cims.ListIncidentsLifecycleStateEnum{cims.ListIncidentsLifecycleStateActive, cims.ListIncidentsLifecycleStateClosed} {
		req := cims.ListIncidentsRequest{
			CompartmentId:  &a.tenancyID,
			LifecycleState: state,
			SortBy:         cims.ListIncidentsSortByDateupdated,
			SortOrder:      cims.ListIncidentsSortOrderDesc,
			Page:           page,
			Csi:            &a.customerSupportID,
			Ocid:           &a.userID,
			Homeregion:     &a.region,
		}

		l.Debug("Fetching incidents from OCI", "State", state, "Page", page)
		resp, err := client.ListIncidents(ctx, req)
		if err != nil {
			l.Error("failed to fetch service requests", "error", err)
			return nil, err
		}

		for _, incident := range resp.Items {
			key := *incident.Key
			if incident.Ticket == nil {
				l.Warn("Fetched incident has no ticket which shouldn't happen", "Incident", incident)
				continue
			}

			if incident.Ticket.TimeUpdated == nil {
				l.Warn("Fetched incident has no time updated which shouldn't happen", "Incident", incident)
				continue
			}

			if _, ok := requestedKeys[key]; !ok {
				l.Info("No active subscription to fetched incident, so skipping record", "IncidentKey", key)
				continue
			}

			fetchedKeys = append(fetchedKeys, key)
			incidents = append(incidents, incidentState{
				Key:              key,
				LifecycleState:   incident.Ticket.LifecycleState,
				LifecycleDetails: incident.Ticket.LifecycleDetails,
				TimeUpdated:      incident.Ticket.TimeUpdated,
				IsAvailable:      true,
			})
		}

		page = resp.OpcNextPage
		if page == nil {
			// no more incidents to fetch
			break
		}
	}
	l.Info("Fetched incidents from OCI", "RequestedIncidentKeys", args.IncidentKeys, "FetchedIncidentKeys", fetchedKeys)

	return &fetchIncidentsFromOciResult{
		Incidents: incidents,
	}, nil
}

type (
	fetchIncidentsFromDatabaseArgs struct {
		IncidentKeys []string
	}
	fetchIncidentsFromDatabaseResult struct {
		Incidents []incidentState
	}
)

func (a *ocisrActivities) fetchIncidentsFromDatabase(ctx context.Context, args fetchIncidentsFromDatabaseArgs) (*fetchIncidentsFromDatabaseResult, error) {
	l := activity.GetLogger(ctx)

	if len(args.IncidentKeys) == 0 {
		l.Info("no incident keys to fetch incidents for")
		return &fetchIncidentsFromDatabaseResult{
			Incidents: []incidentState{},
		}, nil
	}

	l.Info("Fetching incidents from database", "RequestedIncidentKeys", args.IncidentKeys)
	incidents := make([]incidentState, 0)
	fetchedKeys := make([]string, 0)
	for _, key := range args.IncidentKeys {
		sr, err := a.store.Get(ctx, key)
		if err != nil {
			l.Error("failed to fetch incident from database", "error", err)
			continue
		}

		timeUpdated := int(sr.TimeUpdated.Unix())
		incidents = append(incidents, incidentState{
			Key:              key,
			LifecycleState:   sr.LifecycleState,
			LifecycleDetails: sr.LifecycleDetails,
			TimeUpdated:      &timeUpdated,
			IsAvailable:      true,
		})
		fetchedKeys = append(fetchedKeys, key)
	}
	l.Info("Fetched incidents from database", "RequestedIncidentKeys", args.IncidentKeys, "FetchedIncidentKeys", fetchedKeys)

	return &fetchIncidentsFromDatabaseResult{
		Incidents: incidents,
	}, nil
}

type (
	updateIncidentsInDatabaseArgs struct {
		Incidents []incidentState
	}
	updateIncidentsInDatabaseResult struct{}
)

func (a *ocisrActivities) updateIncidentsInDatabase(ctx context.Context, args updateIncidentsInDatabaseArgs) (*updateIncidentsInDatabaseResult, error) {
	l := activity.GetLogger(ctx)

	if len(args.Incidents) == 0 {
		l.Info("no incident update in database")
		return &updateIncidentsInDatabaseResult{}, nil
	}

	l.Info("Updating incidents in database")
	for _, incident := range args.Incidents {
		var timeUpdated time.Time
		if incident.TimeUpdated != nil {
			timeUpdated = time.Unix(int64(*incident.TimeUpdated), 0)
		}
		err := a.store.Update(ctx, incident.Key, incident.LifecycleState, incident.LifecycleDetails, timeUpdated)
		if err != nil {
			l.Error("failed to update incident in database", "Incident", incident, "error", err)
			continue
		}
	}
	l.Info("Updated incidents in database")

	return &updateIncidentsInDatabaseResult{}, nil
}
