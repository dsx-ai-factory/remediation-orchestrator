// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nicoadmin

import (
	"errors"
	"fmt"
	"strings"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/common"
	nicogrpc "github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/grpc"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// Module exposes the generated unary NICo admin catalog at nicoadmin.<method>.
type Module struct {
	*nicogrpc.Module
	clients   map[string]*client
	hallNames []string
}

func NewModule(cfg *ModuleConfig, w worker.Worker) (*Module, error) {
	if cfg == nil {
		return nil, fmt.Errorf("nicoadmin: nil config")
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("nicoadmin: %w", err)
	}
	m := &Module{clients: make(map[string]*client, len(cfg.DataHalls))}
	for _, hall := range cfg.DataHalls {
		m.clients[hall.Cluster] = &client{config: cfg.connection(hall)}
		m.hallNames = append(m.hallNames, hall.Cluster)
	}
	timeout, err := cfg.requestTimeout()
	if err != nil {
		return nil, err
	}
	m.Module, err = nicogrpc.NewModule(w, m.resolveClient, m.routeDataHall,
		nicogrpc.WithTopLevelNamespace("nicoadmin"), nicogrpc.WithRequestTimeout(timeout))
	if err != nil {
		return nil, fmt.Errorf("nicoadmin: %w", err)
	}
	return m, nil
}

func (m *Module) StarTypes() []scriptrt.StarType {
	return append(m.Module.StarTypes(), common.StarlarkRetryPolicyType())
}

func (m *Module) resolveDataHall(name string) (string, error) {
	if name == "" && len(m.hallNames) == 1 {
		return m.hallNames[0], nil
	}
	if _, ok := m.clients[name]; ok {
		return name, nil
	}
	configured := strings.Join(m.hallNames, ", ")
	if name == "" {
		return "", fmt.Errorf("data_hall is required; configured: %s", configured)
	}
	return "", fmt.Errorf("unknown data hall %q (configured: %s)", name, configured)
}

func (m *Module) routeDataHall(ctx workflow.Context, name string) (string, error) {
	return common.RecordDataHallRoute(ctx, name, m.resolveDataHall)
}

func (m *Module) resolveClient(name string) (nicogrpc.RPCClient, error) {
	name, err := m.resolveDataHall(name)
	if err != nil {
		return nil, err
	}
	return m.clients[name], nil
}

func (m *Module) Close() error {
	var errs []error
	for _, name := range m.hallNames {
		errs = append(errs, m.clients[name].Close())
	}
	return errors.Join(errs...)
}
