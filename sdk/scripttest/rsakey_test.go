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
	"crypto/x509"
	"encoding/pem"
	"os"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlarkstruct"
)

func TestRSAKey(t *testing.T) {
	e := &execution{Execution: Execution{Directory: t.TempDir()}}
	value, err := e.rsaKey(&starlark.Thread{}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	key := value.(*starlarkstruct.Struct)
	path, _ := key.Attr("path")
	encoded, _ := key.Attr("pem")
	written, err := os.ReadFile(string(path.(starlark.String)))
	if err != nil {
		t.Fatal(err)
	}
	if string(written) != string(encoded.(starlark.String)) {
		t.Fatalf("file holds %q, pem is %q", written, encoded)
	}
	block, _ := pem.Decode(written)
	if block == nil {
		t.Fatalf("no PEM block in %q", written)
	}
	if _, err := x509.ParsePKCS1PrivateKey(block.Bytes); err != nil {
		t.Fatal(err)
	}
}
