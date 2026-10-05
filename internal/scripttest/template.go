// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scripttest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema"
	"github.com/dsx-ai-factory/remediation-orchestrator/testenv/postgres"
)

// migratedTemplate returns the run's migrated data directory, migrating it
// first if no case has, so a run without databases never starts PostgreSQL.
func (e *execution) migratedTemplate() (string, error) {
	lock, err := os.OpenFile(filepath.Join(e.PostgreSQLTemplates, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return "", err
	}
	// Closing the file, or the process exiting, releases the lock.
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return "", fmt.Errorf("lock PostgreSQL template: %w", err)
	}
	ready := filepath.Join(e.PostgreSQLTemplates, "ready")
	if path, readErr := os.ReadFile(ready); !errors.Is(readErr, os.ErrNotExist) {
		return string(path), readErr
	}
	instance, err := postgres.Start(e.ctx, postgres.Config{BinariesPath: e.PostgreSQLBinaries, TempDir: e.PostgreSQLTemplates})
	if err != nil {
		return "", err
	}
	if err = schema.Migrate(e.ctx, e.logger, instance.ConnectionURL); err != nil {
		return "", errors.Join(err, instance.Close())
	}
	path, err := instance.Stop()
	if err != nil {
		return "", err
	}
	return path, os.WriteFile(ready, []byte(path), 0o600)
}
