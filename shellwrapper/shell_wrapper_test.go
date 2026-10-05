// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package shellwrapper

import (
	"bytes"
	"testing"
)

func TestSystemShellWrapper_CaptureOutput(t *testing.T) {
	testCases := []struct {
		casename     string
		command      string
		args         []string
		expectedout  []byte
		expectedcode int
	}{
		{
			casename:     "echo no params",
			command:      "echo",
			args:         []string{"Hello World"},
			expectedout:  []byte("Hello World\n"),
			expectedcode: 0,
		},
		{
			casename:     "echo params for no newline",
			command:      "echo",
			args:         []string{"-n", "Hello World"},
			expectedout:  []byte("Hello World"),
			expectedcode: 0,
		},
		{
			casename:     "stderr output and nonzero exit",
			command:      "sh",
			args:         []string{"-c", "echo invalid option >&2; exit 2"},
			expectedout:  []byte("invalid option"),
			expectedcode: 2,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.casename, func(t *testing.T) {
			cliwrapper := SystemShellWrapper{Command: tc.command, Args: tc.args}
			gotout, gotcode, _ := cliwrapper.CaptureOutput()
			if !bytes.Contains(gotout, tc.expectedout) || gotcode != tc.expectedcode {
				t.Errorf("CaptureOutput() = (%s, %d); want (%s, %d)", string(gotout), gotcode, string(tc.expectedout), tc.expectedcode)
			}
		})
	}
}

func TestSystemShellWrapper_CaptureStdOut(t *testing.T) {
	testCases := []struct {
		casename     string
		command      string
		args         []string
		expectedout  []byte
		expectederr  []byte
		expectedcode int
	}{
		{
			casename:     "echo no params",
			command:      "echo",
			args:         []string{"Hello World"},
			expectedout:  []byte("Hello World\n"),
			expectederr:  []byte(""),
			expectedcode: 0,
		},
		{
			casename:     "echo params for no newline",
			command:      "echo",
			args:         []string{"-n", "Hello World"},
			expectedout:  []byte("Hello World"),
			expectederr:  []byte(""),
			expectedcode: 0,
		},
		{
			casename:     "stderr output and nonzero exit",
			command:      "sh",
			args:         []string{"-c", "echo invalid option >&2; exit 2"},
			expectedout:  []byte(""),
			expectederr:  []byte("invalid option"),
			expectedcode: 2,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.casename, func(t *testing.T) {
			cliwrapper := SystemShellWrapper{Command: tc.command, Args: tc.args}
			gotout, goterr, gotcode, _ := cliwrapper.CaptureStdOut()
			if !bytes.Contains(gotout, tc.expectedout) || gotcode != tc.expectedcode {
				t.Errorf("CaptureStdOut() = (%s, %d); want (%s, %d)", string(gotout), gotcode, string(tc.expectedout), tc.expectedcode)
			}

			if !bytes.Contains(goterr, tc.expectederr) {
				t.Errorf("CaptureStdOut() = (%s, %d); want (%s, %d)", string(goterr), gotcode, string(tc.expectederr), tc.expectedcode)
			}
		})
	}
}
