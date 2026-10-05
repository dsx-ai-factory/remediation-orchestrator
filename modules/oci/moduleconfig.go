// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package oci

import (
	"errors"
	"fmt"
	"os"

	"github.com/oracle/oci-go-sdk/v65/common"
)

type BaseModuleConfig struct {
	// General
	UserOCID    string `toml:"user_ocid"`
	TenancyOCID string `toml:"tenancy_ocid"`
	Region      string `toml:"region"`

	// Credentials
	Fingerprint          string `toml:"fingerprint"`
	PrivateKeyFilePath   string `toml:"private_key_file_path"`
	PrivateKeyPassphrase string `toml:"private_key_passphrase"`
}

func (mc BaseModuleConfig) Validate() error {
	if mc.UserOCID == "" {
		return errors.New("user_ocid is required")
	}
	if mc.TenancyOCID == "" {
		return errors.New("tenancy_ocid is required")
	}
	if mc.Region == "" {
		return errors.New("region is required")
	}

	return nil
}

func (mc BaseModuleConfig) RequiredOCIConfig() (common.ConfigurationProvider, error) {
	if mc.PrivateKeyFilePath == "" {
		return nil, errors.New("private_key_file_path is required to initialize OCI client")
	}

	privateKey, err := os.ReadFile(mc.PrivateKeyFilePath)
	if err != nil {
		return nil, fmt.Errorf("read OCI private key file %q: %w", mc.PrivateKeyFilePath, err)
	}

	var privateKeyPassphrase *string
	if mc.PrivateKeyPassphrase != "" {
		privateKeyPassphrase = &mc.PrivateKeyPassphrase
	}

	ociCfg := common.NewRawConfigurationProvider(mc.TenancyOCID, mc.UserOCID, mc.Region, mc.Fingerprint, string(privateKey), privateKeyPassphrase)
	valid, err := common.IsConfigurationProviderValid(ociCfg)
	if !valid {
		return nil, fmt.Errorf("invalid OCI config: %w", err)
	}
	return ociCfg, nil
}
