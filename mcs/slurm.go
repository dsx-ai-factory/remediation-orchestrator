// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcs

import (
	"errors"
	"fmt"
	"iter"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	nodeNameRE            = regexp.MustCompile(`(?i)\bNodeName=([^ \t]+)`)
	reasonRE              = regexp.MustCompile(`(?i)\breason=(?:"((?:[^"\\]|\\.)*)"|'([^']*)'|([^\s"']+))`)
	slurmStateRE          = regexp.MustCompile(`(?i)\bstate=([^ \t]+)`)
	reservationRE         = regexp.MustCompile(`(?i)\b(?:reservation|reservationname)=([^ \t]+)`)
	reservationNodeRE     = regexp.MustCompile(`(?i)\bnodes=([^ \t]+)`)
	reservationAddRE      = regexp.MustCompile(`(?i)\bnodes\+=([^ \t]+)`)
	reservationDelRE      = regexp.MustCompile(`(?i)\bnodes-=([^ \t]+)`)
	reservationFlagsRE    = regexp.MustCompile(`(?i)\bflags=([^ \t]+)`)
	reservationStartRE    = regexp.MustCompile(`(?i)\b(?:start_time|starttime|start)=([^ \t]+)`)
	reservationEndRE      = regexp.MustCompile(`(?i)\b(?:end_time|endtime|end)=([^ \t]+)`)
	reservationDurationRE = regexp.MustCompile(`(?i)\bduration=([^ \t]+)`)
)

// reasonUnescaper undoes the escapes Remediation Orchestrator's slurm module adds inside a
// double-quoted reason. Other backslashes stay literal, as in a shell
// double-quoted string.
var reasonUnescaper = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\$`, `$`, "\\`", "`")

// SlurmNodeSnapshot is the Slurm-shaped input used to seed MCS from a captured
// cluster state without depending on Remediation Orchestrator's Slurm module types.
type SlurmNodeSnapshot struct {
	NodeID             string
	ScontrolState      []string
	ActiveReservations []string
	Partitions         []string
	Stale              bool
	Reason             string
	UpdatedAt          time.Time
	LastBusyAt         time.Time
	ReasonChangedAt    time.Time
	Domain             string
	Rack               string
}

func (c *ClusterState) CloneSlurmSnapshot(nodes []SlurmNodeSnapshot, reservations []Reservation) error {
	mcsNodes := make([]NodeState, 0, len(nodes))
	for _, node := range nodes {
		if node.NodeID == "" {
			return fmt.Errorf("clone Slurm snapshot: node id is required")
		}
		mcsNodes = append(mcsNodes, slurmSnapshotNodeState(node))
	}
	return c.CloneSlurmState(mcsNodes, reservations)
}

func (c *ClusterState) applyBuiltInEventLocked(event Event, nodes []*NodeState, now time.Time) error {
	switch event.Kind {
	case ActionSlurmDrain:
		for _, node := range nodes {
			switch state := parseSlurmState(regexFirstSubmatch(slurmStateRE, event.Command)); state {
			case SlurmDown:
				node.SlurmState = SlurmDown
				clearSlurmFlag(node, SlurmFlagDrain)
			case SlurmAlloc:
				node.SlurmState = SlurmAlloc
				node.LastBusyAt = now
				clearSlurmFlag(node, SlurmFlagDrain)
			default:
				node.SlurmState = SlurmDrained
				setSlurmFlag(node, SlurmFlagDrain)
			}
			applyCommandReason(node, event.Command, now)
		}
	case ActionSlurmReasonUpdate:
		for _, node := range nodes {
			applyCommandReason(node, event.Command, now)
		}
	case ActionSlurmResume:
		for _, node := range nodes {
			if c.resumeRefused[node.ID] {
				continue
			}
			node.SlurmState = SlurmIdle
			clearSlurmFlag(node, SlurmFlagDrain)
			if node.DrainReason != "" {
				node.DrainReason = ""
				node.ReasonChangedAt = now
			}
			node.UpdatedAt = now
		}
	case ActionSlurmReservation:
		if err := c.applyReservationCommandLocked(event, now); err != nil {
			return err
		}
	case ActionPowerOff:
		for _, node := range nodes {
			node.PoweredOff = true
			node.UpdatedAt = now
		}
	case ActionPowerOn:
		for _, node := range nodes {
			if node.PoweredOff {
				node.BootedAt = now
			}
			node.PoweredOff = false
			node.UpdatedAt = now
		}
	}
	c.reconcileReservationsLocked()
	c.applyQueuedJobPressureLocked(now)
	return nil
}

// applyQueuedJobPressureLocked simulates the scheduler under a deep job queue:
// every idle, undrained node without a reservation is allocated immediately.
// This is the job placement that a reservation move opens itself up to in the
// window between removing a node's reservations and adding the new one.
func (c *ClusterState) applyQueuedJobPressureLocked(now time.Time) {
	if !c.queuedJobPressure {
		return
	}
	for _, node := range c.nodes {
		if node.SlurmState != SlurmIdle || node.SlurmFlags[SlurmFlagDrain] {
			continue
		}
		if nodeHasReservationLocked(node) {
			continue
		}
		node.SlurmState = SlurmAlloc
		node.LastBusyAt = now
		node.UpdatedAt = now
	}
}

func nodeHasReservationLocked(node *NodeState) bool {
	for _, active := range node.Reservations {
		if active {
			return true
		}
	}
	return false
}

func (c *ClusterState) applyReservationCommandLocked(event Event, now time.Time) error {
	name := regexFirstSubmatch(reservationRE, event.Command)
	if name == "" {
		return nil
	}
	lowerCommand := strings.ToLower(event.Command)
	if strings.Contains(lowerCommand, " delete ") {
		delete(c.reservations, name)
		for _, node := range c.nodes {
			if node.Reservations[name] {
				delete(node.Reservations, name)
				node.UpdatedAt = now
			}
		}
		return nil
	}

	nodes, err := c.knownNodesLocked(commandReservationHostlist(event.Command))
	if err != nil {
		return fmt.Errorf("update reservation %s: %w", name, err)
	}
	existing, ok := c.reservations[name]
	if !ok && !strings.Contains(lowerCommand, " create ") {
		// slurmctld updates only reservations that exist.
		return fmt.Errorf("update reservation %s: Requested reservation is invalid", name)
	}
	if ok && strings.Contains(lowerCommand, "nodes-=") {
		// slurmctld refuses to remove a reservation's last node.
		remaining := len(existing.Nodes)
		for _, node := range nodes {
			if existing.Nodes[node.ID] {
				remaining--
			}
		}
		if remaining == 0 {
			return fmt.Errorf("update reservation %s: Requested reservation is invalid", name)
		}
	}
	reservation := c.ensureReservationLocked(name)
	applyReservationAttributes(reservation, event.Command, now)
	switch {
	case strings.Contains(lowerCommand, "nodes-="):
		for _, node := range nodes {
			delete(node.Reservations, name)
			delete(reservation.Nodes, node.ID)
			node.UpdatedAt = now
		}
	case strings.Contains(lowerCommand, "nodes+=") || strings.Contains(lowerCommand, " create ") || strings.Contains(lowerCommand, "nodes="):
		if c.queuedJobPressure {
			// slurmctld rejects the whole reservation update when any named
			// node is running a job; nothing is applied.
			for _, node := range nodes {
				if node.SlurmState == SlurmAlloc || node.SlurmState == SlurmMixed {
					return fmt.Errorf("update reservation %s: Requested nodes are busy", name)
				}
			}
		}
		for _, node := range nodes {
			if node.Reservations == nil {
				node.Reservations = make(map[string]bool)
			}
			node.Reservations[name] = true
			reservation.Nodes[node.ID] = true
			node.UpdatedAt = now
		}
	}
	if reservation.State == "" {
		reservation.State = reservation.EffectiveState(now)
	}
	return nil
}

func (c *ClusterState) nodesForCommandLocked(event Event) ([]*NodeState, error) {
	nodeID := regexFirstSubmatch(nodeNameRE, event.Command)
	if nodeID == "" {
		// Slurm has no default node for an update from the control node.
		if event.Control {
			return nil, errors.New("No valid entity in update command")
		}
		nodeID = event.NodeID
	}
	nodes, err := c.knownNodesLocked(nodeID)
	if err != nil {
		return nil, fmt.Errorf("slurm_update error: %w", err)
	}
	return nodes, nil
}

// knownNodesLocked returns the named nodes, or Slurm's error when a name is
// not a node.
func (c *ClusterState) knownNodesLocked(hostlist string) ([]*NodeState, error) {
	nodeIDs, err := expandSlurmHostlist(hostlist)
	if err != nil {
		return nil, err
	}
	nodes := make([]*NodeState, 0, len(nodeIDs))
	for _, id := range nodeIDs {
		node, ok := c.nodes[id]
		if !ok {
			return nil, errors.New("Invalid node name specified")
		}
		nodes = append(nodes, node)
	}
	return nodes, nil
}

func (c *ClusterState) ensureNodeLocked(nodeID string) *NodeState {
	if node, ok := c.nodes[nodeID]; ok {
		return node
	}
	node := newNodeState(nodeID, c.clockNow())
	c.nodes[nodeID] = node
	return node
}

func (c *ClusterState) ensureReservationLocked(name string) *Reservation {
	if c.reservations == nil {
		c.reservations = make(map[string]*Reservation)
	}
	if reservation, ok := c.reservations[name]; ok {
		if reservation.Nodes == nil {
			reservation.Nodes = make(map[string]bool)
		}
		if reservation.Flags == nil {
			reservation.Flags = make(map[SlurmFlag]bool)
		}
		return reservation
	}
	reservation := &Reservation{
		Name:  name,
		Nodes: make(map[string]bool),
		Flags: make(map[SlurmFlag]bool),
		State: ReservationActive,
	}
	c.reservations[name] = reservation
	return reservation
}

func commandReservationHostlist(command string) string {
	nodes := regexFirstSubmatch(reservationAddRE, command)
	if nodes == "" {
		nodes = regexFirstSubmatch(reservationDelRE, command)
	}
	if nodes == "" {
		nodes = regexFirstSubmatch(reservationNodeRE, command)
	}
	return nodes
}

func slurmSnapshotNodeState(node SlurmNodeSnapshot) NodeState {
	state, flags := slurmStateFromScontrolStates(node.ScontrolState)
	reservations := make(map[string]bool, len(node.ActiveReservations))
	for _, reservation := range node.ActiveReservations {
		if reservation != "" {
			reservations[reservation] = true
		}
	}
	return NodeState{
		ID:              node.NodeID,
		Domain:          node.Domain,
		Rack:            node.Rack,
		SlurmState:      state,
		SlurmFlags:      flags,
		DrainReason:     node.Reason,
		Partitions:      append([]string(nil), node.Partitions...),
		Stale:           node.Stale,
		UpdatedAt:       node.UpdatedAt,
		LastBusyAt:      node.LastBusyAt,
		ReasonChangedAt: node.ReasonChangedAt,
		Reservations:    reservations,
	}
}

func slurmStateFromScontrolStates(states []string) (SlurmState, map[SlurmFlag]bool) {
	state := SlurmIdle
	hasBaseState := false
	flags := map[SlurmFlag]bool{}
	for _, raw := range states {
		normalized := strings.ToUpper(strings.TrimSpace(raw))
		switch normalized {
		case "":
		case "IDLE":
			state = SlurmIdle
			hasBaseState = true
		case "ALLOC", "ALLOCATED":
			state = SlurmAlloc
			hasBaseState = true
		case "MIXED":
			state = SlurmMixed
			hasBaseState = true
		case "DOWN":
			state = SlurmDown
			hasBaseState = true
		case "DRAIN", "DRAINED", "DRAINING":
			flags[SlurmFlagDrain] = true
			if !hasBaseState {
				state = SlurmDrained
			}
		case "MAINT", "MAINTENANCE":
			flags[SlurmFlagMaint] = true
		default:
			flags[SlurmFlag(normalized)] = true
		}
	}
	return state, flags
}

// ExpandSlurmHostlist expands simple Slurm hostlist ranges into concrete node IDs.
// An over-limit list has no matches.
func ExpandSlurmHostlist(value string) []string {
	names, _ := expandSlurmHostlist(value)
	return names
}

func parseSlurmState(value string) SlurmState {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "ALLOC", "ALLOCATED":
		return SlurmAlloc
	case "DOWN":
		return SlurmDown
	case "DRAIN", "DRAINED", "DRAINING":
		return SlurmDrained
	default:
		return SlurmIdle
	}
}

// maxHostlistNames bounds the names one hostlist expansion can produce. Slurm
// treats a range of more than MAX_SLURM_NODES (65536) hosts as an error; one
// hostlist can hold many ranges, so the bound applies to the total.
const maxHostlistNames = 65536

func expandSlurmHostlist(value string) ([]string, error) {
	value = strings.Trim(strings.TrimSpace(value), `"'`)
	var out []string
	for part := range splitHostlistParts(value) {
		names := expandHostlistPart(part, maxHostlistNames-len(out))
		if names == nil {
			return nil, fmt.Errorf("hostlist exceeds %d names", maxHostlistNames)
		}
		out = append(out, names...)
	}
	return out, nil
}

func splitHostlistParts(value string) iter.Seq[string] {
	return func(yield func(string) bool) {
		depth := 0
		start := 0
		for i, r := range value {
			switch r {
			case '[':
				depth++
			case ']':
				if depth > 0 {
					depth--
				}
			case ',':
				if depth == 0 {
					part := strings.TrimSpace(value[start:i])
					if part != "" && !yield(part) {
						return
					}
					start = i + 1
				}
			}
		}
		if part := strings.TrimSpace(value[start:]); part != "" {
			yield(part)
		}
	}
}

// expandHostlistPart expands one hostlist part. A range that would take the
// part past limit names stays literal, like a range that does not parse.
// It returns nil when even the literal names exceed the remaining capacity.
func expandHostlistPart(part string, limit int) []string {
	if limit == 0 {
		return nil
	}
	open := strings.Index(part, "[")
	close := strings.Index(part, "]")
	if open < 0 || close < open {
		return []string{part}
	}
	prefix := part[:open]
	body := part[open+1 : close]
	suffix := part[close+1:]
	var out []string
	for item := range strings.SplitSeq(body, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if len(out) == limit {
			return nil
		}
		if !strings.Contains(item, "-") {
			out = append(out, prefix+item+suffix)
			continue
		}
		bounds := strings.SplitN(item, "-", 2)
		start, startErr := strconv.Atoi(bounds[0])
		end, endErr := strconv.Atoi(bounds[1])
		if startErr != nil || endErr != nil || start > end || end-start >= limit-len(out) {
			out = append(out, prefix+item+suffix)
			continue
		}
		width := max(len(bounds[0]), len(bounds[1]))
		for offset := range end - start + 1 {
			out = append(out, fmt.Sprintf("%s%0*d%s", prefix, width, start+offset, suffix))
		}
	}
	if len(out) == 0 {
		return []string{part}
	}
	return out
}

func applyReservationAttributes(reservation *Reservation, command string, now time.Time) {
	if flags := parseSlurmFlags(regexFirstSubmatch(reservationFlagsRE, command)); len(flags) > 0 {
		reservation.Flags = make(map[SlurmFlag]bool, len(flags))
		for _, flag := range flags {
			reservation.Flags[flag] = true
		}
	}
	if start := regexFirstSubmatch(reservationStartRE, command); start != "" {
		reservation.StartTime = start
	}
	if end := regexFirstSubmatch(reservationEndRE, command); end != "" {
		reservation.EndTime = end
	}
	if duration := regexFirstSubmatch(reservationDurationRE, command); duration != "" {
		reservation.Duration = duration
	}
	reservation.State = reservation.EffectiveState(now)
}

func parseSlurmFlags(value string) []SlurmFlag {
	var flags []SlurmFlag
	for _, part := range strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == '+' || r == '|'
	}) {
		flag := SlurmFlag(strings.ToUpper(strings.TrimSpace(part)))
		if flag != "" {
			flags = append(flags, flag)
		}
	}
	return flags
}

func setSlurmFlag(node *NodeState, flag SlurmFlag) {
	if node.SlurmFlags == nil {
		node.SlurmFlags = make(map[SlurmFlag]bool)
	}
	node.SlurmFlags[flag] = true
}

func clearSlurmFlag(node *NodeState, flag SlurmFlag) {
	if node.SlurmFlags == nil {
		return
	}
	delete(node.SlurmFlags, flag)
}

func (c *ClusterState) reconcileReservationsLocked() {
	if c.reservations == nil {
		c.reservations = make(map[string]*Reservation)
	}
	for _, reservation := range c.reservations {
		if reservation.Nodes == nil {
			reservation.Nodes = make(map[string]bool)
		}
		for nodeID := range reservation.Nodes {
			delete(reservation.Nodes, nodeID)
		}
	}
	for _, node := range c.nodes {
		if node.Reservations == nil {
			node.Reservations = make(map[string]bool)
		}
		for name := range node.Reservations {
			reservation := c.ensureReservationLocked(name)
			reservation.Nodes[node.ID] = true
		}
		clearSlurmFlag(node, SlurmFlagReserved)
		clearSlurmFlag(node, SlurmFlagMaint)
	}
	for _, reservation := range c.reservations {
		for nodeID := range reservation.Nodes {
			node := c.ensureNodeLocked(nodeID)
			setSlurmFlag(node, SlurmFlagReserved)
			if reservation.Flags[SlurmFlagMaint] {
				setSlurmFlag(node, SlurmFlagMaint)
			}
		}
	}
}

// applyCommandReason records an scontrol update's reason on node when it changes.
func applyCommandReason(node *NodeState, command string, now time.Time) {
	if reason := commandReason(command); reason != "" && reason != node.DrainReason {
		node.DrainReason = reason
		node.ReasonChangedAt = now
	}
	node.UpdatedAt = now
}

// commandReason returns the reason= value of an scontrol update, unescaping a
// double-quoted value.
func commandReason(command string) string {
	matches := reasonRE.FindStringSubmatch(command)
	switch {
	case matches == nil:
		return ""
	case matches[2] != "":
		return matches[2]
	case matches[3] != "":
		return matches[3]
	default:
		return reasonUnescaper.Replace(matches[1])
	}
}

func regexFirstSubmatch(re *regexp.Regexp, value string) string {
	matches := re.FindStringSubmatch(value)
	if len(matches) < 2 {
		return ""
	}
	return strings.Trim(matches[1], `"'`)
}

func parseSlurmTimeAt(value string, now time.Time) (time.Time, bool) {
	value = strings.Trim(strings.TrimSpace(value), `"'`)
	if value == "" || strings.EqualFold(value, "now") {
		if strings.EqualFold(value, "now") {
			return now, true
		}
		return time.Time{}, false
	}
	layouts := []string{
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02T15:04",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if parsed, err := time.ParseInLocation(layout, value, time.Local); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

func parseSlurmDuration(value string) (time.Duration, bool) {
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
