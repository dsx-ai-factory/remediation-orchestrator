// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package orchestration

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/workflows"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	knowledgestar "github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// Module is the contract implemented by a fact-driven workflow module.
// Its controller supplies shared mechanics and its schedules are exposed to
// the module loader through core.ScheduleProvider.
type Module interface {
	scriptrt.Module
	core.ScheduleProvider
	OrchestrationController() *Controller
}

// LaunchLifecycle lets a fact-driven workflow module control preparation and bookkeeping
// around a fact-triggered workflow launch. Shared infrastructure owns fact
// discovery, matching, deterministic workflow identity, and the Temporal start.
type LaunchLifecycle interface {
	// PrepareFactLaunch builds workflow arguments and provisional module state.
	// The workflowID is assigned by the shared infrastructure. Returning nil, nil
	// skips this observation without launching a workflow. Preparation must leave
	// acceptance and module-specific work to the workflow.
	// The fact and its properties are read-only; put derived values in PreparedLaunch.
	PrepareFactLaunch(ctx context.Context, entrypoint *scriptrt.Entrypoint, trigger Trigger, fact *knowledge.Fact, workflowID string) (*PreparedLaunch, error)
	// FactLaunchSucceeded records a confirmed Temporal start. The workflow may
	// still be ingesting; this hook does not imply acceptance or completion.
	// Bookkeeping errors are returned to the caller without automatic hook retries.
	FactLaunchSucceeded(ctx context.Context, launch *PreparedLaunch, run client.WorkflowRun) error
	// FactLaunchFailed handles a failed Temporal start. A confirmed start followed
	// by a bookkeeping failure must not invoke this hook or start another execution.
	FactLaunchFailed(ctx context.Context, launch *PreparedLaunch, launchErr error) error
}

// PreparedLaunch carries workflow arguments and provisional state between a
// fact-driven workflow module's launch hooks. State can hold its typed context;
// shared infrastructure must leave its interpretation to that module.
// Store derived values in Args or State without modifying the source observation.
// Copy any observation maps or slices that the module needs to mutate.
type PreparedLaunch struct {
	Args  map[string]any
	State any
}

// Trigger captures the provider-independent selector for an on_fact
// entrypoint. The entrypoint itself retains script, callback, and workflow identity.
// Fact contains the provider system and fixed property filters; FactName retains
// the catalog label for run metadata.
type Trigger struct {
	Source   string            `json:"source"`
	FactName string            `json:"fact_name"`
	Fact     *knowledge.Fact   `json:"fact"`
	Match    map[string]string `json:"match"`
}

// Controller owns fact discovery, matching, scheduling, workflow identity, and
// execution for a fact-driven workflow module. LaunchLifecycle supplies the
// module-specific behavior around a Temporal start.
type Controller struct {
	orchestrationType string
	lifecycle         LaunchLifecycle
	worker            worker.Worker
	config            ControllerConfig
	reconcileFn       temporalutil.ExecuteActivityFunc[struct{}, struct{}]
}

// NewController binds the orchestration type and lifecycle implementation
// to shared mechanics. Scripts cannot override the type through on_fact arguments.
func NewController(orchestrationType string, lifecycle LaunchLifecycle, w worker.Worker, config ControllerConfig) (*Controller, error) {
	if strings.TrimSpace(orchestrationType) == "" {
		return nil, fmt.Errorf("orchestration type must not be empty")
	}
	if lifecycle == nil {
		return nil, fmt.Errorf("orchestration launch lifecycle is required")
	}
	if w == nil {
		return nil, fmt.Errorf("orchestration worker is required")
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	config.applyDefaults()
	c := &Controller{orchestrationType: orchestrationType, lifecycle: lifecycle, worker: w, config: config}
	if config.Runtime != nil {
		runtime := *config.Runtime
		c.config.Runtime = &runtime
	}
	// Both execution and registration-only builds must expose the same handlers.
	c.reconcileFn = temporalutil.RegisterActivity(w, c.orchestrationType,
		"reconcile_fact_triggers", c.activityReconcileFactTriggers,
		temporalutil.Timeout{StartToClose: config.ActivityTimeout, ScheduleToClose: config.ActivityTimeout})
	w.RegisterWorkflow(c.pollWorkflowName(), c.reconcileFactTriggersWorkflow)
	return c, nil
}

// OrchestrationController lets a fact-driven workflow module expose its embedded
// controller through the Module interface.
func (c *Controller) OrchestrationController() *Controller {
	return c
}

// Doc describes the shared bindings inherited by fact-driven workflow modules.
func (c *Controller) Doc() string {
	return "Registers fact-triggered workflows for " + c.orchestrationType + "."
}

// StarTypes allows fact-driven workflow modules to consume provider Knowledge Graph selectors.
func (c *Controller) StarTypes() []scriptrt.StarType {
	return knowledgestar.StarTypes()
}

// ToStarDict exposes on_fact under the fact-driven workflow module's namespace.
func (c *Controller) ToStarDict(s *scriptrt.Session, _ *slog.Logger) scriptrt.StarDict {
	return scriptrt.StarDict{
		"on_fact": scriptrt.MakeStarFn(
			"Register a workflow for a provider fact during top-level script loading.",
			[]scriptrt.Param{
				{Name: "callback_name", Doc: "Unique callback name within this script's on_fact registrations."},
				{Name: "workflow", Doc: "Registered workflow that will perform flow admission."},
				{Name: "source", Doc: "Configured provider publishing the fact."},
				{Name: "fact", Doc: "Knowledge Graph selector selected from the provider's facts catalog."},
				{Name: "match", Doc: "Dictionary of string property names and exact string values required for admission consideration.", Optional: true, Default: starlark.NewDict(0)},
			},
			nil,
			// Registration runs outside Temporal and needs the thread to enforce top-level use.
			func(t *starlark.Thread, callbackName string, wf *workflows.Workflow, source string, factValue starlark.Value, match starlark.Value) error {
				if _, ok := scriptrt.TemporalWorkflowContextFromThread(t); ok {
					return fmt.Errorf("cannot call on_fact from a temporal workflow")
				}
				if t.CallStackDepth() != 2 || t.CallFrame(1).Name != "<toplevel>" {
					return fmt.Errorf("on_fact must be called at script top level")
				}
				name, fact, err := knowledgestar.FactFromStarValue(factValue)
				if err != nil {
					return err
				}
				properties, err := factMatchProperties(match)
				if err != nil {
					return err
				}
				return c.OnFact(s, callbackName, wf, Trigger{
					Source: source, FactName: name, Fact: fact, Match: properties,
				})
			},
			scriptrt.AllowDuringValidation(),
		),
	}
}

func factMatchProperties(value starlark.Value) (map[string]string, error) {
	dict, ok := value.(*starlark.Dict)
	if !ok {
		return nil, fmt.Errorf("on_fact match must be a dictionary of strings")
	}
	properties := make(map[string]string, dict.Len())
	for _, item := range dict.Items() {
		key, keyOK := starlark.AsString(item[0])
		value, valueOK := starlark.AsString(item[1])
		if !keyOK || !valueOK {
			return nil, fmt.Errorf("on_fact match property names and values must be strings")
		}
		properties[key] = value
	}
	return properties, nil
}

// OnFact registers a provider-independent workflow entrypoint in the indexing
// session. Callers use the existing core.PersistEntrypoints path after loading
// the script to persist discovery metadata. This method does not start a workflow.
func (c *Controller) OnFact(s *scriptrt.Session, callbackName string, wf *workflows.Workflow, trigger Trigger) error {
	for _, field := range []struct{ name, value string }{
		{"orchestration_type", c.orchestrationType},
		{"callback_name", callbackName},
		{"source", trigger.Source},
		{"fact_name", trigger.FactName},
	} {
		if strings.TrimSpace(field.value) == "" {
			return fmt.Errorf("on_fact %s must not be empty", field.name)
		}
	}
	if err := knowledgestar.ValidateFactSelector(trigger.Fact); err != nil {
		return fmt.Errorf("on_fact: %w", err)
	}
	if trigger.Source != trigger.Fact.System {
		return fmt.Errorf("on_fact fact %s.%s belongs to source %q, not %q", trigger.Fact.System, trigger.FactName, trigger.Fact.System, trigger.Source)
	}
	if !s.ModuleLoaded(trigger.Source) {
		return fmt.Errorf("on_fact source %q is not loaded", trigger.Source)
	}
	if wf == nil || wf.Spec == nil || wf.Spec.MainFn == nil {
		return fmt.Errorf("on_fact workflow must be registered with register_workflow")
	}
	for _, key := range slices.Sorted(maps.Keys(trigger.Match)) {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("on_fact match property name must not be empty")
		}
	}
	selector := *trigger.Fact
	selector.Properties = slices.Clone(trigger.Fact.Properties)
	trigger.Fact = &selector
	trigger.Match = maps.Clone(trigger.Match)
	_, err := s.RegisterEntrypoint(wf.Spec, callbackName, scriptrt.EntrypointTypeOnFact, nil, map[string]any{
		"opts": trigger, "orchestration_type": c.orchestrationType,
	})
	if err != nil {
		return fmt.Errorf("register on_fact callback %q: %w", callbackName, err)
	}
	return nil
}
