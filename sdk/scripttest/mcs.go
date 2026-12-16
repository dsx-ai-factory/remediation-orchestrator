// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scripttest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
	mcsrender "github.com/dsx-ai-factory/remediation-orchestrator/mcs/render"
	mcsrenderer "github.com/dsx-ai-factory/remediation-orchestrator/mcs/renderer"
	"github.com/dsx-ai-factory/remediation-orchestrator/mcs/simcore"
	"github.com/dsx-ai-factory/remediation-orchestrator/testenv"
	"github.com/dsx-ai-factory/remediation-orchestrator/testenv/mcsenv"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlarkstruct"
)

// mcsCluster is a simulated cluster that the real ssh, command and slurm
// modules of one environment reach through an SSH bridge.
type mcsCluster struct {
	cluster *mcs.ClusterState
	handler *simcore.ClusterCommandHandler
	test    *execution
	env     *testenv.Environment
	// syncInterval is the Slurm module's sync_interval.
	syncInterval string

	mu sync.Mutex
	// Scope routes by node and command substring to avoid intercepting unrelated
	// commands. Keep static stubs separate: transport failures must bypass state
	// changes, while renderers need the state after the command's effects.
	commands  map[string]map[string]*commandResponses
	renderers *mcsrenderer.Table
}

type commandResponses struct {
	results []simcore.CommandResult
	next    int
}

func (e *execution) mcs(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if e.loading != 0 {
		return nil, errors.New("create MCS clusters inside test functions, not during module loading")
	}
	var source string
	syncInterval := "1s"
	if err := starlark.UnpackArgs("test.mcs", args, kwargs, "cluster", &source, "sync_interval?", &syncInterval); err != nil {
		return nil, err
	}
	if _, err := time.ParseDuration(syncInterval); err != nil {
		return nil, fmt.Errorf("test.mcs: sync_interval: %w", err)
	}
	data, err := e.textOrFile(source)
	if err != nil {
		return nil, err
	}
	cfg, err := mcs.ParseClusterConfig(data)
	if err != nil {
		return nil, err
	}
	for i, fault := range cfg.Faults {
		// MCS reports a missing scenario.
		if fault.Scenario == "" {
			continue
		}
		cfg.Faults[i].Scenario, err = e.testFile(fault.Scenario)
		if err != nil {
			return nil, err
		}
		// MCS loads the scenario again when it builds the cluster.
		if _, err = e.loadScenario(cfg.Faults[i].Scenario); err != nil {
			return nil, err
		}
	}
	cluster, err := mcs.NewClusterStateFromConfig(cfg)
	if err != nil {
		return nil, err
	}
	mcsrender.RegisterDefaults(cluster)
	return &mcsCluster{
		cluster:      cluster,
		handler:      simcore.NewClusterCommandHandler(cluster),
		test:         e,
		syncInterval: syncInterval,
		commands:     map[string]map[string]*commandResponses{},
		renderers:    mcsrenderer.NewTable(cluster),
	}, nil
}

// textOrFile reads a value ending in .toml as a path next to the test file and
// returns any other value as TOML text.
func (e *execution) textOrFile(value string) ([]byte, error) {
	if !strings.HasSuffix(value, ".toml") {
		return []byte(value), nil
	}
	path, err := e.testFile(value)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

// loadScenario loads a scenario file or directory and rejects [[sample]] paths
// that escape the repository.
func (e *execution) loadScenario(path string) (*mcs.Scenario, error) {
	// MCS reads the config.toml in a scenario directory, which may be a symlink.
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		if err := e.inRepository(filepath.Join(path, "config.toml")); err != nil {
			return nil, err
		}
	}
	scenario, err := mcs.LoadClusterScenario(path)
	if err != nil {
		return nil, err
	}
	return scenario, e.checkSamples(scenario)
}

// checkSamples rejects [[sample]] paths that escape the repository.
func (e *execution) checkSamples(scenario *mcs.Scenario) error {
	for _, sample := range scenario.Samples {
		path := sample.Path
		if !filepath.IsAbs(path) {
			path = filepath.Join(scenario.BaseDir, path)
		}
		if err := e.inRepository(path); err != nil {
			return fmt.Errorf("sample %q: %w", sample.Path, err)
		}
	}
	return nil
}

// inRepository rejects an absolute path that escapes the repository.
func (e *execution) inRepository(path string) error {
	relative, err := filepath.Rel(e.Root, path)
	if err == nil {
		_, err = resolveFile(e.Root, relative)
	}
	return err
}

// testFile resolves a path next to the test file and rejects one that escapes
// the repository.
func (e *execution) testFile(name string) (string, error) {
	return resolveFile(e.Root, filepath.Join(filepath.Dir(e.file), name))
}

// sync runs a Slurm sync that starts after the latest MCS change. A sync
// already running queues the new one behind it, and may have to run
// env.on_activity callbacks before it can finish.
func (c *mcsCluster) sync(thread *starlark.Thread) error {
	if c.env == nil {
		return nil
	}
	return c.test.waiting(thread, "synchronize MCS", func() error { return mcsenv.Sync(c.env.Context(), c.env.TemporalService.GetClient()) })
}

// HandleCommand preserves whole-command static overrides. Render routes compose
// after each primitive's effects so scripts can use independent adapters.
func (c *mcsCluster) HandleCommand(target, command string) *simcore.CommandResult {
	return c.HandleCommandWithEnvironment(target, command, nil)
}

// NeedsCommandEnvironment keeps ordinary simulations on the streaming SSH path
// so large diagnostic environments are not retained when no adapter uses them.
func (c *mcsCluster) NeedsCommandEnvironment() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.renderers.HasRoutes()
}

// HandleCommandWithEnvironment keeps SSH input local to the invocation so
// concurrent submissions cannot overwrite each other's adapter settings.
func (c *mcsCluster) HandleCommandWithEnvironment(target, command string, environment map[string]string) *simcore.CommandResult {
	result, selected := c.commandRoute(c.nodeKey(target), command)
	if result != nil {
		return result
	}
	return selected.Handle(c.test.ctx, c.handler, target, command, environment, c.runRenderer)
}

// nodeKey shares target resolution so renderer bundles behave the same in
// script tests and standalone services, including bridge control aliases.
func (c *mcsCluster) nodeKey(target string) string {
	return mcsrenderer.RouteTarget(c.cluster, target)
}

func (c *mcsCluster) nodeID(target string) (string, error) {
	nodeID, ok := c.cluster.ResolveNodeID(target)
	if !ok {
		return "", fmt.Errorf("MCS node %q not found", target)
	}
	return nodeID, nil
}

func (c *mcsCluster) String() string        { return "<mcs cluster>" }
func (c *mcsCluster) Type() string          { return "mcs" }
func (c *mcsCluster) Freeze()               {}
func (c *mcsCluster) Truth() starlark.Bool  { return starlark.True }
func (c *mcsCluster) Hash() (uint32, error) { return 0, errors.New("unhashable type: mcs") }

func (c *mcsCluster) AttrNames() []string {
	return []string{"command", "inject", "node", "on_command", "on_render", "queued_job_pressure", "scontrol"}
}

func (c *mcsCluster) Attr(name string) (starlark.Value, error) {
	switch name {
	case "scontrol":
		return starlark.NewBuiltin("mcs.scontrol", c.scontrol), nil
	case "inject":
		return starlark.NewBuiltin("mcs.inject", c.inject), nil
	case "node":
		return starlark.NewBuiltin("mcs.node", c.node), nil
	case "on_command":
		return starlark.NewBuiltin("mcs.on_command", c.onCommand), nil
	case "on_render":
		return starlark.NewBuiltin("mcs.on_render", c.renderers.OnRender), nil
	case "command":
		return starlark.NewBuiltin("mcs.command", c.command), nil
	case "queued_job_pressure":
		return starlark.NewBuiltin("mcs.queued_job_pressure", c.queuedJobPressure), nil
	}
	return nil, nil
}

// scontrol applies an scontrol command the way a script's own command would,
// then syncs.
func (c *mcsCluster) scontrol(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := checkRenderOperation(thread, "mcs.scontrol"); err != nil {
		return nil, err
	}
	var command string
	if err := starlark.UnpackArgs("mcs.scontrol", args, kwargs, "command", &command); err != nil {
		return nil, err
	}
	result := c.handler.HandleCommand(simcore.ControlNode, "scontrol "+command)
	if result.ExitCode != 0 {
		return nil, fmt.Errorf("scontrol %s: %s", command, strings.TrimSpace(result.Stderr))
	}
	return starlark.None, c.sync(thread)
}

// command runs a command on a node of the simulated cluster itself, ignoring
// command and render routes, so out-of-band actions such as a BCM reset always
// reach the cluster, then syncs.
func (c *mcsCluster) command(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := checkRenderOperation(thread, "mcs.command"); err != nil {
		return nil, err
	}
	var target, command string
	if err := starlark.UnpackArgs("mcs.command", args, kwargs, "node", &target, "command", &command); err != nil {
		return nil, err
	}
	nodeID, err := c.nodeID(target)
	if err != nil {
		return nil, err
	}
	result := c.handler.HandleCommand(nodeID, command)
	if err := c.sync(thread); err != nil {
		return nil, err
	}
	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		"stdout": starlark.String(result.Stdout), "stderr": starlark.String(result.Stderr), "exit_code": starlark.MakeInt(result.ExitCode),
	}), nil
}

// queuedJobPressure turns the simulated deep job queue on or off; it acts on
// the next command the cluster applies.
func (c *mcsCluster) queuedJobPressure(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var enabled bool
	if err := starlark.UnpackArgs("mcs.queued_job_pressure", args, kwargs, "enabled", &enabled); err != nil {
		return nil, err
	}
	c.cluster.SetQueuedJobPressure(enabled)
	return starlark.None, nil
}

// inject starts a scenario on a node, then syncs.
func (c *mcsCluster) inject(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := checkRenderOperation(thread, "mcs.inject"); err != nil {
		return nil, err
	}
	var target, source string
	if err := starlark.UnpackArgs("mcs.inject", args, kwargs, "node", &target, "scenario", &source); err != nil {
		return nil, err
	}
	nodeID, err := c.nodeID(target)
	if err != nil {
		return nil, err
	}
	// A value ending in .toml or naming something next to the test file is a
	// scenario file or directory, which resolves its [[sample]] paths from its
	// own directory; scenario text resolves them from the test file's.
	var scenario *mcs.Scenario
	testDir := filepath.Join(c.test.Root, filepath.Dir(c.test.file))
	if _, statErr := os.Lstat(filepath.Join(testDir, source)); statErr == nil || strings.HasSuffix(source, ".toml") {
		var path string
		if path, err = c.test.testFile(source); err == nil {
			scenario, err = c.test.loadScenario(path)
		}
	} else if scenario, err = mcs.ParseScenarioConfig([]byte(source)); err == nil {
		scenario.BaseDir = testDir
		err = c.test.checkSamples(scenario)
	}
	if err != nil {
		return nil, err
	}
	if err := c.cluster.InjectScenario(nodeID, scenario); err != nil {
		return nil, err
	}
	return starlark.None, c.sync(thread)
}

// node returns a node's Slurm view: state as scontrol lists it, reason,
// reservations and partitions.
func (c *mcsCluster) node(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var target string
	if err := starlark.UnpackArgs("mcs.node", args, kwargs, "node", &target); err != nil {
		return nil, err
	}
	nodeID, err := c.nodeID(target)
	if err != nil {
		return nil, err
	}
	node, _ := c.cluster.GetNode(nodeID)
	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		"id":           starlark.String(node.ID),
		"state":        stringList(mcsrender.SlurmStateParts(node)),
		"reason":       starlark.String(node.DrainReason),
		"reservations": stringList(mcsrender.SlurmReservations(node)),
		"partitions":   stringList(mcsrender.SlurmPartitions(node)),
	}), nil
}

// onCommand sets the outputs of a node's commands that contain substring. The
// outputs are served in order and the last repeats; the longest matching
// substring wins, ties go to the one that sorts first, and unmatched commands
// reach the cluster.
func (c *mcsCluster) onCommand(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var target, substring string
	var responses *starlark.List
	if err := starlark.UnpackArgs("mcs.on_command", args, kwargs, "node", &target, "substring", &substring, "responses", &responses); err != nil {
		return nil, err
	}
	node := c.nodeKey(target)
	if node != simcore.ControlNode {
		if _, err := c.nodeID(node); err != nil {
			return nil, err
		}
	}
	if substring == "" || responses.Len() == 0 {
		return nil, errors.New("mcs.on_command needs a substring and at least one response")
	}
	results := make([]simcore.CommandResult, 0, responses.Len())
	for value := range responses.Elements() {
		result, err := commandResult(value)
		if err != nil {
			return nil, fmt.Errorf("mcs.on_command: %w", err)
		}
		results = append(results, result)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.commands[node] == nil {
		c.commands[node] = map[string]*commandResponses{}
	}
	c.commands[node][substring] = &commandResponses{results: results}
	return starlark.None, nil
}

func commandResult(value starlark.Value) (simcore.CommandResult, error) {
	fields, ok := value.(*starlark.Dict)
	if !ok {
		return simcore.CommandResult{}, fmt.Errorf("responses must be dicts, got %s", value.Type())
	}
	var result simcore.CommandResult
	// Separate the transport-only field without modifying caller-owned dictionaries,
	// which may be frozen or reused across registrations.
	responseFields := starlark.NewDict(fields.Len())
	for key, field := range fields.Entries() {
		if key == starlark.String("disconnect") {
			disconnect, ok := field.(starlark.Bool)
			if !ok {
				return simcore.CommandResult{}, fmt.Errorf("response field %s has type %s", key, field.Type())
			}
			result.Disconnect = bool(disconnect)
			continue
		}
		if err := responseFields.SetKey(key, field); err != nil {
			return simcore.CommandResult{}, err
		}
	}
	response, err := mcsrenderer.Response(responseFields)
	if err != nil {
		return simcore.CommandResult{}, err
	}
	result.Stdout, result.Stderr, result.ExitCode = response.Stdout, response.Stderr, response.ExitCode
	return result, nil
}

func stringList(values []string) *starlark.List {
	list := make([]starlark.Value, len(values))
	for i, value := range values {
		list[i] = starlark.String(value)
	}
	return starlark.NewList(list)
}
