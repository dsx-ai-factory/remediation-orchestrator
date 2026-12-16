// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scripttest

import (
	"fmt"

	mcsrenderer "github.com/dsx-ai-factory/remediation-orchestrator/mcs/renderer"
	"github.com/dsx-ai-factory/remediation-orchestrator/mcs/simcore"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

const renderCallbackLocal = "maestro_test.mcs.on_render"

// Renderers execute within an in-flight command. Waiting for another workflow
// can create a cycle through that command's route queue.
func checkRenderOperation(thread *starlark.Thread, operation string) error {
	if thread != nil && thread.Local(renderCallbackLocal) != nil {
		return fmt.Errorf("%s is not supported inside mcs.on_render; read call.node/call.nodes and publish responses without starting or waiting for workflows", operation)
	}
	return nil
}

func (c *mcsCluster) commandRoute(node, command string) (*simcore.CommandResult, *mcsrenderer.Invocation) {
	c.mu.Lock()
	defer c.mu.Unlock()
	static := mcsrenderer.MatchingRoutePatterns(command, c.commands[node])
	override := ""
	if len(static) > 0 {
		override = static[0]
	}
	if selected := c.renderers.Reserve(node, command, override); selected != nil {
		return nil, selected
	}
	if len(static) == 0 {
		return nil, nil
	}
	// Static responses model transport failures before any command effects.
	responses := c.commands[node][override]
	result := responses.results[responses.next]
	if responses.next < len(responses.results)-1 {
		responses.next++
	}
	return &result, nil
}

func (c *mcsCluster) runRenderer(name string, call func(*starlark.Thread) error) error {
	return c.test.runCallback(c.test.ctx, name, func(thread *starlark.Thread) error {
		thread.SetLocal(renderCallbackLocal, true)
		return call(thread)
	}, func(err error) error {
		c.test.Error(err)
		return err
	})
}
