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
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlarkstruct"
)

// rsaKey writes a throwaway key into the case directory, because modules
// that sign their requests read a key file or a PEM that a test cannot make.
func (e *execution) rsaKey(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if e.loading != 0 {
		return nil, errors.New("create keys inside test functions, not during module loading")
	}
	if err := starlark.UnpackArgs("test.rsa_key", args, kwargs); err != nil {
		return nil, err
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("test.rsa_key: %w", err)
	}
	encoded := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	file, err := os.CreateTemp(e.Directory, "rsa-key-*.pem")
	if err != nil {
		return nil, fmt.Errorf("test.rsa_key: %w", err)
	}
	_, err = file.Write(encoded)
	if err = errors.Join(err, file.Close()); err != nil {
		return nil, fmt.Errorf("test.rsa_key: %w", err)
	}
	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		"path": starlark.String(file.Name()), "pem": starlark.String(encoded),
	}), nil
}
