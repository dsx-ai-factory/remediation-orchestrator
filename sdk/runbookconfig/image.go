// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package runbookconfig holds explicit inputs shared by runbook operations.
package runbookconfig

import "fmt"

// ImageConfig names an operator-supplied container image. Unused optional images
// need not be constructed or validated; a selected image requires every field.
type ImageConfig struct {
	Host string
	Org  string
	Team string
	Name string
	Tag  string
}

// GetFullImagePath validates a selected image without supplying deployment defaults.
func (c *ImageConfig) GetFullImagePath() (string, error) {
	if c.Host == "" {
		return "", fmt.Errorf("ImageConfig invalid: host is empty")
	}
	if c.Org == "" {
		return "", fmt.Errorf("ImageConfig invalid: org is empty")
	}
	if c.Team == "" {
		return "", fmt.Errorf("ImageConfig invalid: team is empty")
	}
	if c.Name == "" {
		return "", fmt.Errorf("ImageConfig invalid: name is empty")
	}
	if c.Tag == "" {
		return "", fmt.Errorf("ImageConfig invalid: tag is empty")
	}

	return fmt.Sprintf("%s/%s/%s/%s:%s", c.Host, c.Org, c.Team, c.Name, c.Tag), nil
}
