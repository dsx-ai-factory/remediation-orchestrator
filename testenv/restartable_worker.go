// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package testenv

import (
	"errors"
	"fmt"
	"sync"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// Keep registrations and the interface stable because modules retain this
// worker while a replacement must have its own SDK caches and pollers.
type restartableWorker struct {
	mu            sync.Mutex
	factory       func() worker.Worker
	current       worker.Worker
	taskQueue     string
	registrations []func(worker.Worker)
	shutdown      func()
	stopped       bool
}

var _ worker.Worker = (*restartableWorker)(nil)

func newRestartableWorker(factory func() worker.Worker) *restartableWorker {
	current := factory()
	return &restartableWorker{factory: factory, current: current, taskQueue: current.TaskQueue()}
}

func (w *restartableWorker) register(registration func(worker.Worker)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	registration(w.current)
	w.registrations = append(w.registrations, registration)
}

func (w *restartableWorker) RegisterWorkflow(name string, fn any) {
	w.register(func(current worker.Worker) { current.RegisterWorkflow(name, fn) })
}

func (w *restartableWorker) RegisterActivity(name string, fn any) {
	w.register(func(current worker.Worker) { current.RegisterActivity(name, fn) })
}

func (w *restartableWorker) RegisterDynamicActivity(fn any) {
	w.register(func(current worker.Worker) { current.RegisterDynamicActivity(fn) })
}

func (w *restartableWorker) RegisterDynamicWorkflow(fn any) {
	w.register(func(current worker.Worker) { current.RegisterDynamicWorkflow(fn) })
}

func (w *restartableWorker) TaskQueue() string {
	// Shutdown can join activities that still need their task queue.
	return w.taskQueue
}

func (w *restartableWorker) Run(interruptCh <-chan any) error {
	w.mu.Lock()
	current := w.current
	w.mu.Unlock()
	return current.Run(interruptCh)
}

func (w *restartableWorker) Start() (func(), error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.startLocked()
}

func (w *restartableWorker) startLocked() (func(), error) {
	if w.stopped {
		return nil, errors.New("test worker has stopped; create a replacement before starting")
	}
	if w.shutdown != nil {
		return w.Stop, nil
	}
	shutdown, err := w.current.Start()
	if err != nil {
		// Startup can fail after some pollers have started. Retire this SDK
		// worker and leave cleanup safe even when replacement startup fails.
		w.stopLocked()
		return nil, err
	}
	w.shutdown = shutdown
	return w.Stop, nil
}

func (w *restartableWorker) Stop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stopLocked()
}

func (w *restartableWorker) stopLocked() {
	if w.stopped {
		return
	}
	if w.shutdown != nil {
		w.shutdown()
		w.shutdown = nil
	} else {
		w.current.Stop()
	}
	w.stopped = true
}

func (w *restartableWorker) restart() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stopLocked()
	w.current = w.factory()
	w.stopped = false
	for _, registration := range w.registrations {
		registration(w.current)
	}
	_, err := w.startLocked()
	return err
}

// RestartTemporalWorker replaces the worker and its SDK caches while preserving
// the environment's registrations, services, task queue, and configuration.
// It waits for the old worker to stop before starting its replacement.
func (env *Environment) RestartTemporalWorker() error {
	env.closeMu.Lock()
	defer env.closeMu.Unlock()
	if env.closed {
		return errors.New("cannot restart temporal worker: environment is closed")
	}
	if env.restartableWorker == nil {
		return errors.New("cannot restart temporal worker: environment is not initialized")
	}
	if err := env.ctx.Err(); err != nil {
		return fmt.Errorf("cannot restart temporal worker: %w", err)
	}
	if err := env.restartableWorker.restart(); err != nil {
		return fmt.Errorf("restart temporal worker: %w", err)
	}
	return nil
}
