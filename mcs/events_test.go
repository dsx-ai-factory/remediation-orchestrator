// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcs

import "testing"

func TestCommandLine(t *testing.T) {
	tests := []struct {
		name string
		cmd  string
		args []string
		want string
	}{
		{
			name: "command only",
			cmd:  "nvidia-smi",
			want: "nvidia-smi",
		},
		{
			name: "command with arguments",
			cmd:  "sudo",
			args: []string{"healthcheck.py", "-v", "--no-slurm"},
			want: "sudo healthcheck.py -v --no-slurm",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CommandLine(tt.cmd, tt.args); got != tt.want {
				t.Errorf("CommandLine(%q, %q) = %q, want %q", tt.cmd, tt.args, got, tt.want)
			}
		})
	}
}
