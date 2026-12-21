// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Command teleportstand runs a simulated cluster that can stand behind a real
// Teleport: the quick start's SSH endpoint on an address other hosts can reach,
// plus a job queue with its history, node events, systemd units and canned
// answers for read commands the simulator core does not model (the cluster
// manager's device record, logs, the fabric, a site health check). Restart the
// command to return to the first state.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
	mcsrender "github.com/dsx-ai-factory/remediation-orchestrator/mcs/render"
	"github.com/dsx-ai-factory/remediation-orchestrator/mcs/simcore"
)

const (
	jobRunning   = "RUNNING"
	jobPending   = "PENDING"
	jobCompleted = "COMPLETED"

	syslogStamp = "Jan _2 15:04:05"

	unitActive = "active"
)

// job is one entry of the simulated queue.
type job struct {
	ID     string `toml:"id"`
	Node   string `toml:"node"`
	User   string `toml:"user"`
	Name   string `toml:"name"`
	State  string `toml:"state"`
	Reason string `toml:"reason"`
	// EndsAfterReads is how many squeue answers still list a running job before
	// it completes. Zero keeps it running.
	EndsAfterReads int `toml:"ends_after_reads"`
	// StartsAfterReads is how many squeue answers still list a pending job as
	// pending before it runs. Zero keeps it pending.
	StartsAfterReads int `toml:"starts_after_reads"`
	// EndedHoursAgo and ExitCode describe a job that had ended before the stand
	// started (state COMPLETED, FAILED or NODE_FAIL). It shows in sacct only.
	EndedHoursAgo float64 `toml:"ended_hours_ago"`
	ExitCode      string  `toml:"exit_code"`

	endedAt time.Time
}

// queued reports whether squeue lists the job.
func (j *job) queued() bool {
	return j.State == jobRunning || j.State == jobPending
}

// event is one row of `sacctmgr show event`.
type event struct {
	Node     string  `toml:"node"`
	State    string  `toml:"state"`
	Reason   string  `toml:"reason"`
	User     string  `toml:"user"`
	HoursAgo float64 `toml:"hours_ago"`
	// EndedHoursAgo is zero for an event that is still open.
	EndedHoursAgo float64 `toml:"ended_hours_ago"`
}

// unit is one simulated systemd unit on one node.
type unit struct {
	Node  string `toml:"node"`
	Name  string `toml:"name"`
	State string `toml:"state"`
}

// read is one canned answer: what a read command prints on a host of the stand.
type read struct {
	// Node is the host the command runs on. Empty matches every host.
	Node string `toml:"node"`
	// Match lists words that must all appear in the command. The first is the
	// program's name.
	Match []string `toml:"match"`
	// Output may hold {node} (the node the command names, or the host it runs
	// on), {now} and {ago 3.5h} (syslog time stamps relative to the start).
	Output   string `toml:"output"`
	ExitCode int    `toml:"exit_code"`
}

// standConfig is the file named by --stand.
type standConfig struct {
	// Setup holds commands run once against the Slurm control host before the
	// endpoint opens, such as a drain with its reason.
	Setup []string `toml:"setup"`
	// Down lists nodes pinned to the DOWN state.
	Down   []string `toml:"down"`
	Jobs   []*job   `toml:"job"`
	Events []event  `toml:"event"`
	Units  []*unit  `toml:"unit"`
	Reads  []read   `toml:"read"`
}

// handler answers the queue, the event log, systemctl and the canned reads from
// its own state and sends every other command to the cluster.
type handler struct {
	cluster *mcs.ClusterState
	next    simcore.CommandHandler
	logger  *slog.Logger
	started time.Time

	mu     sync.Mutex
	jobs   []*job
	events []event
	units  []*unit
	reads  []read
}

func (h *handler) HandleCommand(target, command string) *simcore.CommandResult {
	node := target
	if nodeID, ok := h.cluster.ResolveNodeID(target); ok {
		node = nodeID
	}
	result := h.own(node, command)
	if result == nil {
		result = h.next.HandleCommand(target, command)
	}
	h.logger.Info("command", "node", node, "command", command, "exit_code", result.ExitCode)
	return result
}

// own returns nil for a command the cluster answers.
func (h *handler) own(node, command string) *simcore.CommandResult {
	fields := strings.Fields(strings.NewReplacer("'", "", `"`, "").Replace(command))
	if len(fields) == 0 {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var result *simcore.CommandResult
	switch filepath.Base(fields[0]) {
	case "squeue":
		result = h.squeue(fields[1:])
	case "sacct":
		result = h.sacct(fields[1:])
	case "sacctmgr":
		result = h.sacctmgr(fields[1:])
	case "systemctl":
		result = h.systemctl(node, fields[1:])
	}
	if result == nil {
		result = h.canned(node, fields)
	}
	return result
}

var agoPattern = regexp.MustCompile(`\{ago ([0-9.]+)h\}`)

// canned answers a read from the stand file: the entry for this host wins over
// one for every host, then the entry with the most matching words.
func (h *handler) canned(node string, fields []string) *simcore.CommandResult {
	program := filepath.Base(fields[0])
	line := strings.Join(fields, " ")
	best, bestScore := -1, -1
	for i, r := range h.reads {
		if len(r.Match) == 0 || r.Match[0] != program || (r.Node != "" && r.Node != node) {
			continue
		}
		if slices.ContainsFunc(r.Match[1:], func(word string) bool { return !strings.Contains(line, word) }) {
			continue
		}
		score := len(r.Match)
		if r.Node != "" {
			score += 100
		}
		if score > bestScore {
			best, bestScore = i, score
		}
	}
	if best < 0 {
		return nil
	}
	named := node
	for _, field := range fields[1:] {
		if id, ok := h.cluster.ResolveNodeID(strings.Trim(field, ";,")); ok {
			named = id
			break
		}
	}
	out := strings.NewReplacer("{node}", named, "{now}", time.Now().UTC().Format(syslogStamp)).Replace(h.reads[best].Output)
	out = agoPattern.ReplaceAllStringFunc(out, func(match string) string {
		hours, _ := strconv.ParseFloat(agoPattern.FindStringSubmatch(match)[1], 64)
		return h.started.Add(-time.Duration(hours * float64(time.Hour))).UTC().Format(syslogStamp)
	})
	return &simcore.CommandResult{Stdout: out, ExitCode: h.reads[best].ExitCode}
}

// flagValue returns the value of a short or long option, in either the
// separate (-w node) or the joined (--nodelist=node, -wnode) form.
func flagValue(args []string, short, long string) (string, bool) {
	for i, arg := range args {
		switch {
		case arg == short || arg == long:
			if i+1 < len(args) {
				return args[i+1], true
			}
		case strings.HasPrefix(arg, long+"="):
			return strings.TrimPrefix(arg, long+"="), true
		case strings.HasPrefix(arg, short) && !strings.HasPrefix(arg, "--") && len(arg) > len(short):
			return strings.TrimPrefix(arg, short), true
		}
	}
	return "", false
}

// squeue prints one line per queued job as JOBID|USER|STATE|TIME|NAME|NODELIST(REASON),
// whatever format was asked for. Each answer that lists a job counts as one read
// of it, which is what moves a job on.
func (h *handler) squeue(args []string) *simcore.CommandResult {
	nodes, byNode := flagValue(args, "-w", "--nodelist")
	ids, byID := flagValue(args, "-j", "--jobs")
	if byID {
		for _, id := range strings.Split(ids, ",") {
			if !slices.ContainsFunc(h.jobs, func(j *job) bool { return j.ID == id }) {
				return &simcore.CommandResult{Stderr: "slurm_load_jobs error: Invalid job id specified\n", ExitCode: 1}
			}
		}
	}
	var lines []string
	touched := map[string]bool{}
	for _, j := range h.jobs {
		if !j.queued() {
			continue
		}
		if byNode && !slices.Contains(mcs.ExpandSlurmHostlist(nodes), j.Node) {
			continue
		}
		if byID && !slices.Contains(strings.Split(ids, ","), j.ID) {
			continue
		}
		where := j.Node
		if j.State == jobPending {
			where = "(" + j.Reason + ")"
		}
		lines = append(lines, strings.Join([]string{j.ID, j.User, j.State, h.elapsed(j), j.Name, where}, "|"))
		if h.advance(j) {
			touched[j.Node] = true
		}
	}
	for node := range touched {
		h.settle(node)
	}
	out := strings.Join(lines, "\n")
	if out != "" {
		out += "\n"
	}
	return &simcore.CommandResult{Stdout: out}
}

func (h *handler) elapsed(j *job) string {
	if j.State != jobRunning {
		return "0:00"
	}
	d := time.Since(h.started) + 47*time.Minute
	return fmt.Sprintf("%d:%02d:%02d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
}

// advance counts one read of a job and reports whether its state changed.
func (h *handler) advance(j *job) bool {
	switch j.State {
	case jobRunning:
		if j.EndsAfterReads == 0 {
			return false
		}
		j.EndsAfterReads--
		if j.EndsAfterReads == 0 {
			j.State, j.endedAt = jobCompleted, time.Now()
			return true
		}
	case jobPending:
		if j.StartsAfterReads == 0 {
			return false
		}
		j.StartsAfterReads--
		if j.StartsAfterReads == 0 {
			j.State, j.Reason = jobRunning, ""
			return true
		}
	}
	return false
}

// settle makes a node's base state follow its jobs: allocated while one runs,
// idle otherwise. Flags such as DRAIN stay. A node that is down keeps its state.
func (h *handler) settle(nodeID string) {
	node, ok := h.cluster.GetNode(nodeID)
	if !ok || node.SlurmState == mcs.SlurmDown {
		return
	}
	state := mcs.SlurmIdle
	if slices.ContainsFunc(h.jobs, func(j *job) bool { return j.Node == nodeID && j.State == jobRunning }) {
		state = mcs.SlurmAlloc
	}
	var flags []mcs.SlurmFlag
	for flag, on := range node.SlurmFlags {
		if on {
			flags = append(flags, flag)
		}
	}
	if err := h.cluster.SetNodeSlurmState(nodeID, state, flags); err != nil {
		h.logger.Warn("settle node", "node", nodeID, "error", err)
	}
}

// sacct answers `sacct -j <id>` with JobID|State|End for a job the stand knows,
// and `sacct -N <node>` with JobID|User|State|ExitCode|End for the jobs of that
// node, the ended ones included, newest first.
func (h *handler) sacct(args []string) *simcore.CommandResult {
	ids, ok := flagValue(args, "-j", "--jobs")
	if !ok {
		if nodes, byNode := flagValue(args, "-N", "--nodelist"); byNode {
			return h.sacctByNode(mcs.ExpandSlurmHostlist(nodes))
		}
		return &simcore.CommandResult{}
	}
	var lines []string
	for _, j := range h.jobs {
		if !slices.Contains(strings.Split(ids, ","), j.ID) {
			continue
		}
		end := "Unknown"
		if j.State == jobCompleted {
			end = j.endedAt.UTC().Format("2006-01-02T15:04:05")
		}
		lines = append(lines, strings.Join([]string{j.ID, j.State, end}, "|"))
	}
	out := strings.Join(lines, "\n")
	if out != "" {
		out += "\n"
	}
	return &simcore.CommandResult{Stdout: out}
}

func (h *handler) sacctByNode(nodes []string) *simcore.CommandResult {
	rows := slices.Clone(h.jobs)
	slices.SortStableFunc(rows, func(a, b *job) int {
		switch {
		case a.queued() && !b.queued(), !a.queued() && !b.queued() && a.EndedHoursAgo < b.EndedHoursAgo:
			return -1
		case !a.queued() && b.queued(), !a.queued() && !b.queued() && a.EndedHoursAgo > b.EndedHoursAgo:
			return 1
		}
		return 0
	})
	var lines []string
	for _, j := range rows {
		if !slices.Contains(nodes, j.Node) || j.State == jobPending {
			continue
		}
		end, exitCode := "Unknown", "0:0"
		switch {
		case !j.endedAt.IsZero():
			end = j.endedAt.UTC().Format("2006-01-02T15:04:05")
		case !j.queued():
			end = h.started.Add(-time.Duration(j.EndedHoursAgo * float64(time.Hour))).UTC().Format("2006-01-02T15:04:05")
		}
		if j.ExitCode != "" {
			exitCode = j.ExitCode
		}
		lines = append(lines, strings.Join([]string{j.ID, j.User, j.State, exitCode, end}, "|"))
	}
	out := strings.Join(lines, "\n")
	if out != "" {
		out += "\n"
	}
	return &simcore.CommandResult{Stdout: out}
}

// sacctmgr answers `sacctmgr show event` with
// NodeName|TimeStart|TimeEnd|State|Reason|User, newest first, for the nodes
// named by nodes=. Any other sacctmgr command goes to the cluster.
func (h *handler) sacctmgr(args []string) *simcore.CommandResult {
	if !slices.ContainsFunc(args, func(a string) bool { return strings.EqualFold(a, "event") || strings.EqualFold(a, "events") }) {
		return nil
	}
	var wanted []string
	for _, arg := range args {
		key, value, ok := strings.Cut(arg, "=")
		if ok && (strings.EqualFold(key, "nodes") || strings.EqualFold(key, "node") || strings.EqualFold(key, "nodename")) {
			wanted = mcs.ExpandSlurmHostlist(value)
		}
	}
	rows := slices.Clone(h.events)
	slices.SortFunc(rows, func(a, b event) int {
		switch {
		case a.HoursAgo < b.HoursAgo:
			return -1
		case a.HoursAgo > b.HoursAgo:
			return 1
		}
		return 0
	})
	var lines []string
	for _, e := range rows {
		if wanted != nil && !slices.Contains(wanted, e.Node) {
			continue
		}
		start := h.started.Add(-time.Duration(e.HoursAgo * float64(time.Hour)))
		end := "Unknown"
		if e.EndedHoursAgo > 0 {
			end = h.started.Add(-time.Duration(e.EndedHoursAgo * float64(time.Hour))).UTC().Format("2006-01-02T15:04:05")
		}
		lines = append(lines, strings.Join([]string{e.Node, start.UTC().Format("2006-01-02T15:04:05"), end, e.State, e.Reason, e.User}, "|"))
	}
	out := strings.Join(lines, "\n")
	if out != "" {
		out += "\n"
	}
	return &simcore.CommandResult{Stdout: out}
}

// systemctl answers is-active, status and restart for the configured units.
func (h *handler) systemctl(node string, args []string) *simcore.CommandResult {
	if len(args) != 2 {
		return nil
	}
	index := slices.IndexFunc(h.units, func(u *unit) bool {
		return u.Node == node && (u.Name == args[1] || u.Name+".service" == args[1])
	})
	if index < 0 {
		return nil
	}
	found := h.units[index]
	switch args[0] {
	case "is-active":
		if found.State == unitActive {
			return &simcore.CommandResult{Stdout: unitActive + "\n"}
		}
		return &simcore.CommandResult{Stdout: found.State + "\n", ExitCode: 3}
	case "restart":
		found.State = unitActive
		return &simcore.CommandResult{}
	}
	return nil
}

func main() {
	configPath := flag.String("config", "", "path to the MCS cluster config")
	standPath := flag.String("stand", "", "path to the stand file with jobs, events and units")
	bind := flag.String("bind", "127.0.0.1", "address the SSH endpoint listens on")
	port := flag.Int("port", 2222, "SSH port")
	flag.Parse()

	if *configPath == "" {
		fmt.Fprintln(os.Stderr, "error: --config is required")
		os.Exit(2)
	}
	if workspace := os.Getenv("BUILD_WORKSPACE_DIRECTORY"); workspace != "" {
		for _, path := range []*string{configPath, standPath} {
			if *path != "" && !filepath.IsAbs(*path) {
				*path = filepath.Join(workspace, *path)
			}
		}
	}

	cluster, err := mcs.LoadClusterState(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: load cluster: %v\n", err)
		os.Exit(1)
	}
	mcsrender.RegisterDefaults(cluster)

	var stand standConfig
	if *standPath != "" {
		if _, err = toml.DecodeFile(*standPath, &stand); err != nil {
			fmt.Fprintf(os.Stderr, "error: load stand: %v\n", err)
			os.Exit(1)
		}
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	wrapped := &handler{
		cluster: cluster,
		next:    simcore.NewClusterCommandHandler(cluster),
		logger:  logger,
		started: time.Now(),
		jobs:    stand.Jobs,
		events:  stand.Events,
		units:   stand.Units,
		reads:   stand.Reads,
	}
	for _, command := range stand.Setup {
		if result := wrapped.next.HandleCommand(mcs.ControlNodeName, command); result.ExitCode != 0 {
			fmt.Fprintf(os.Stderr, "error: setup %q: exit %d: %s\n", command, result.ExitCode, result.Stderr)
			os.Exit(1)
		}
	}
	for _, nodeID := range stand.Down {
		if err = cluster.SetNodeSlurmState(nodeID, mcs.SlurmDown, nil); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
	}
	for _, j := range stand.Jobs {
		if j.queued() {
			wrapped.settle(j.Node)
		}
	}

	bridge := simcore.NewSSHBridge(simcore.SSHBridgeConfig{
		Handler:     wrapped,
		BindAddress: *bind,
		Port:        *port,
		User:        "mcs",
		Password:    "mcs",
		Logger:      logger,
	})
	address, err := bridge.Start()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: start SSH bridge: %v\n", err)
		os.Exit(1)
	}
	defer bridge.Stop()

	fmt.Printf("MCS is ready at %s (user: mcs, password: mcs)\n", address)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
}
