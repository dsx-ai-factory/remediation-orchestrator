// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptprepare

import (
	"strings"
	"testing"
)

func TestValidateVariables(t *testing.T) {
	tests := []struct {
		name, source, want string
		config             bool
	}{
		{name: "defined before use", source: "X = \"from_config\"\ndef f():\n    return X\n"},
		{name: "undefined", source: "def f():\n    return UNDEFINED_VAR\n", want: `undefined variable "UNDEFINED_VAR"`},
		{name: "redefined", source: "DATACENTER = \"us-east-1\"\nSOME_VAR = \"first\"\nSOME_VAR = \"second\"\n", want: `redefined variable "SOME_VAR"`},
		{name: "runtime provided", source: "def f():\n    return noderegistry.get_node_by_hostname(\"c\", \"h\")\n"},
		{name: "module from config", source: "BCM_DEFAULT_MODULE = bcm_prod\ndef g():\n    return BCM_DEFAULT_MODULE\n"},
		{name: "config-style constant required", source: "def f():\n    return BCM_DEFAULT_MODULE\n", want: `undefined variable "BCM_DEFAULT_MODULE"`},
		{name: "config", config: true, source: "DATACENTER = \"us-east-1\"\nBCM_DEFAULT_MODULE = bcm_primary\n"},
		{name: "lowercase config", config: true, source: "DATACENTER = \"us-east-1\"\nfoo = 1\n", want: `got "foo"`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			validate := validateScriptVariables
			if test.config {
				validate = validateConfigVariables
			}
			err := validate(test.source, "test.star")
			if test.want == "" && err != nil || test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)) {
				t.Fatalf("got %v, want %q", err, test.want)
			}
		})
	}
}
