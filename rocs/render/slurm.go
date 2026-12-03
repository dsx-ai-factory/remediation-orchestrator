// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package render

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/rocs"
)

func scontrolShow(ctx rocs.RenderContext) (rocs.CommandResponse, bool, error) {
	lower := strings.ToLower(ctx.Event.Command)
	switch {
	case strings.Contains(lower, "reservation"):
		stdout, err := json.Marshal(map[string]any{
			"reservations": renderReservations(ctx.Reservations(), ctx.Now),
		})
		if err != nil {
			return rocs.CommandResponse{}, true, err
		}
		return rocs.CommandResponse{Stdout: string(stdout) + "\n"}, true, nil
	case strings.Contains(lower, "partitions"):
		stdout, err := json.Marshal(map[string]any{
			"partitions": renderPartitions(ctx.Nodes()),
		})
		if err != nil {
			return rocs.CommandResponse{}, true, err
		}
		return rocs.CommandResponse{Stdout: string(stdout) + "\n"}, true, nil
	case strings.Contains(lower, "topology"):
		return rocs.CommandResponse{Stdout: renderTopology(ctx.Nodes())}, true, nil
	default:
		stdout, err := json.Marshal(map[string]any{
			"nodes": renderSlurmNodes(namedNodes(ctx.Nodes(), ctx.Event.Command)),
		})
		if err != nil {
			return rocs.CommandResponse{}, true, err
		}
		return rocs.CommandResponse{Stdout: string(stdout) + "\n"}, true, nil
	}
}

// namedNodes keeps the nodes named after "show node", as real Slurm does.
// Unknown names are dropped; with no names every node is shown.
func namedNodes(nodes []rocs.NodeState, command string) []rocs.NodeState {
	fields := strings.Fields(command)
	index := slices.IndexFunc(fields, func(field string) bool { return strings.EqualFold(field, "node") })
	if index < 0 || index+1 >= len(fields) || strings.HasPrefix(fields[index+1], "-") {
		return nodes
	}
	names := rocs.ExpandSlurmHostlist(fields[index+1])
	return slices.DeleteFunc(slices.Clone(nodes), func(node rocs.NodeState) bool { return !slices.Contains(names, node.ID) })
}

func sinfo(ctx rocs.RenderContext) (rocs.CommandResponse, bool, error) {
	counts := make(map[rocs.SlurmState]int)
	for _, node := range ctx.Nodes() {
		counts[node.SlurmState]++
	}
	var states []string
	for state := range counts {
		states = append(states, string(state))
	}
	sort.Strings(states)
	var lines []string
	for _, state := range states {
		lines = append(lines, fmt.Sprintf("%s %d", state, counts[rocs.SlurmState(state)]))
	}
	return rocs.CommandResponse{Stdout: strings.Join(lines, "\n") + "\n"}, true, nil
}

func scontrolPing(ctx rocs.RenderContext) (rocs.CommandResponse, bool, error) {
	if ctx.ControllersDown {
		return rocs.CommandResponse{Stdout: "Slurmctld(primary) at " + rocs.ControlNodeName + " is DOWN\n", ExitCode: 1}, true, nil
	}
	return rocs.CommandResponse{Stdout: "Slurmctld(primary) at " + rocs.ControlNodeName + " is UP\n"}, true, nil
}

func slurmUpdate(rocs.RenderContext) (rocs.CommandResponse, bool, error) {
	return rocs.CommandResponse{}, true, nil
}

func renderSlurmNodes(nodes []rocs.NodeState) []map[string]any {
	rendered := make([]map[string]any, 0, len(nodes))
	for _, node := range nodes {
		rendered = append(rendered, map[string]any{
			"name":              node.ID,
			"hostname":          node.ID,
			"state":             SlurmStateParts(node),
			"reason":            node.DrainReason,
			"reason_changed_at": slurmTime(node.ReasonChangedAt),
			"last_busy":         slurmTime(node.LastBusyAt),
			"gres":              fmt.Sprintf("gpu:%d", node.GPUCount),
			"tres":              fmt.Sprintf("cpu=128,mem=1024G,gres/gpu=%d", node.GPUCount),
			"features":          []string{gpuModel(node)},
			"partitions":        SlurmPartitions(node),
			"reservation":       SlurmReservations(node),
		})
	}
	return rendered
}

func renderPartitions(nodes []rocs.NodeState) []map[string]any {
	partitions := make(map[string]bool)
	for _, node := range nodes {
		for _, partition := range SlurmPartitions(node) {
			partitions[partition] = true
		}
	}
	names := sortedSet(partitions)
	rendered := make([]map[string]any, 0, len(names))
	for _, name := range names {
		rendered = append(rendered, map[string]any{"name": name})
	}
	return rendered
}

func renderReservations(reservations []rocs.Reservation, now time.Time) []map[string]any {
	sort.Slice(reservations, func(i, j int) bool {
		return reservations[i].Name < reservations[j].Name
	})
	rendered := make([]map[string]any, 0, len(reservations))
	for _, reservation := range reservations {
		nodes := sortedSet(reservation.Nodes)
		startTime, endTime := renderReservationTimes(reservation, now)
		rendered = append(rendered, map[string]any{
			"name":       reservation.Name,
			"nodes":      strings.Join(nodes, ","),
			"node_list":  strings.Join(nodes, ","),
			"flags":      sortedSlurmFlags(reservation.Flags),
			"state":      reservation.EffectiveState(now),
			"start_time": slurmTime(startTime),
			"end_time":   slurmTime(endTime),
			"duration":   reservation.Duration,
		})
	}
	return rendered
}

func renderReservationTimes(reservation rocs.Reservation, now time.Time) (time.Time, time.Time) {
	start, ok := parseRenderedSlurmTime(reservation.StartTime, now)
	if !ok {
		start = now.Add(-time.Hour)
	}
	end, ok := parseRenderedSlurmTime(reservation.EndTime, now)
	if !ok {
		if duration, durationOK := parseRenderedSlurmDuration(reservation.Duration); durationOK {
			end = start.Add(duration)
		} else {
			end = now.Add(24 * time.Hour)
		}
	}
	return start, end
}

func parseRenderedSlurmTime(value string, now time.Time) (time.Time, bool) {
	value = strings.Trim(strings.TrimSpace(value), `"'`)
	if value == "" {
		return time.Time{}, false
	}
	if strings.EqualFold(value, "now") {
		return now, true
	}
	for _, layout := range []string{
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02T15:04",
		"2006-01-02",
	} {
		if parsed, err := time.ParseInLocation(layout, value, time.Local); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

func parseRenderedSlurmDuration(value string) (time.Duration, bool) {
	value = strings.Trim(strings.TrimSpace(value), `"'`)
	if value == "" {
		return 0, false
	}
	if duration, err := time.ParseDuration(value); err == nil {
		return duration, true
	}
	parts := strings.Split(value, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	var hours, minutes, seconds int
	if _, err := fmt.Sscanf(parts[0], "%d", &hours); err != nil {
		return 0, false
	}
	if _, err := fmt.Sscanf(parts[1], "%d", &minutes); err != nil {
		return 0, false
	}
	if len(parts) == 3 {
		if _, err := fmt.Sscanf(parts[2], "%d", &seconds); err != nil {
			return 0, false
		}
	}
	return time.Duration(hours)*time.Hour + time.Duration(minutes)*time.Minute + time.Duration(seconds)*time.Second, true
}

// slurmTime renders a time the way Slurm's JSON does; a zero time is unset.
func slurmTime(value time.Time) map[string]any {
	if value.IsZero() {
		return map[string]any{"set": false, "infinite": false, "number": 0}
	}
	return map[string]any{"set": true, "infinite": false, "number": value.Unix()}
}

// SlurmStateParts returns a node's state as scontrol lists it, base state first.
func SlurmStateParts(node rocs.NodeState) []string {
	base := strings.ToUpper(string(node.SlurmState))
	flags := mapsFromFlags(node.SlurmFlags)
	switch node.SlurmState {
	case rocs.SlurmAlloc:
		base = "ALLOCATED"
	case rocs.SlurmDrained:
		base = "IDLE"
		flags[rocs.SlurmFlagDrain] = true
	}
	parts := []string{base}
	for _, flag := range sortedSlurmFlags(flags) {
		// Slurm names a node's maintenance state MAINTENANCE and a reservation's flag MAINT.
		if flag == string(rocs.SlurmFlagMaint) {
			flag = "MAINTENANCE"
		}
		parts = append(parts, flag)
	}
	return parts
}

func renderTopology(nodes []rocs.NodeState) string {
	blockNodes := make(map[string][]string)
	for _, node := range nodes {
		block := node.Rack
		if block == "" {
			block = node.Domain
		}
		if block == "" {
			block = "sim-block"
		}
		blockNodes[block] = append(blockNodes[block], node.ID)
	}
	blocks := make([]string, 0, len(blockNodes))
	for block := range blockNodes {
		blocks = append(blocks, block)
	}
	sort.Strings(blocks)
	// Emit the block-topology format that slurm's ParseBlockString expects
	// (BlockName/BlockIndex/Nodes/BlockSize); SwitchName is rejected as unknown.
	var lines []string
	for i, block := range blocks {
		sort.Strings(blockNodes[block])
		nodeList := blockNodes[block]
		lines = append(lines, fmt.Sprintf("BlockName=%s BlockIndex=%d Nodes=%s BlockSize=%d",
			block, i, strings.Join(nodeList, ","), len(nodeList)))
	}
	return strings.Join(lines, "\n") + "\n"
}

func sortedSet(values map[string]bool) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func sortedSlurmFlags(values map[rocs.SlurmFlag]bool) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, string(key))
	}
	sort.Strings(keys)
	return keys
}

func mapsFromFlags(values map[rocs.SlurmFlag]bool) map[rocs.SlurmFlag]bool {
	out := make(map[rocs.SlurmFlag]bool, len(values))
	for flag, enabled := range values {
		if enabled {
			out[flag] = true
		}
	}
	return out
}

// SlurmPartitions returns a node's partitions as scontrol lists them.
func SlurmPartitions(node rocs.NodeState) []string {
	if len(node.Partitions) == 0 {
		return []string{"batch"}
	}
	partitions := append([]string(nil), node.Partitions...)
	sort.Strings(partitions)
	return partitions
}

// SlurmReservations returns the names of the reservations a node is in, sorted.
func SlurmReservations(node rocs.NodeState) []string {
	return sortedSet(node.Reservations)
}
