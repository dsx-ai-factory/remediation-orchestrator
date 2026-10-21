// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package dpulivetest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// Adapter uses argv and bounded JSON rather than shell interpolation because
// target identifiers and workflow history must never become executable text.
func (l *Live) Adapter(ctx context.Context, r AdapterRequest) (Snapshot, error) {
	payload, err := json.Marshal(r)
	if err != nil {
		return Snapshot{}, err
	}
	cmd := exec.CommandContext(ctx, l.cfg.Adapter[0], l.cfg.Adapter[1:]...)
	cmd.Stdin = bytes.NewReader(payload)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = time.Second
	var stdout limitedBuffer
	stdout.limit = 1024 * 1024
	cmd.Stdout = &stdout
	// Adapter diagnostics can contain credential material. Its evidence protocol
	// must return actionable errors without copying stderr into ticket reports.
	if err := cmd.Run(); err != nil {
		return Snapshot{}, fmt.Errorf("site adapter operation %s failed", r.Operation)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(stdout.Bytes(), &fields); err != nil {
		return Snapshot{}, errors.New("invalid site adapter JSON")
	}
	for _, name := range []string{"revision", "data_hall", "site_id", "host_id", "dpu_ids", "observed_at", "assigned", "protected", "enabled", "ready", "power_submissions", "firmware_submissions"} {
		if value, ok := fields[name]; !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return Snapshot{}, fmt.Errorf("site snapshot missing %s", name)
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(stdout.Bytes()))
	decoder.DisallowUnknownFields()
	var s Snapshot
	if err := decoder.Decode(&s); err != nil {
		return s, errors.New("invalid site adapter snapshot")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return s, errors.New("site adapter returned trailing JSON")
	}
	return s, nil
}

type limitedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > b.limit {
		return 0, errors.New("site adapter response exceeds 1MiB")
	}
	return b.Buffer.Write(p)
}
