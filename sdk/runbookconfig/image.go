// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
