// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jirasim

import (
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
)

// ConnectionName represents a named simulator connection with its own isolated data
type ConnectionName string

// ConnectionTest is the default test connection with TEST and DEMO projects
const ConnectionTest ConnectionName = "test"

// registeredConnections holds the fixture data of connections other packages add.
var registeredConnections = map[ConnectionName]fs.FS{}

// RegisterConnection makes a connection available with the fixture data in
// fsys, laid out like static/test. Packages call this in their init() function.
func RegisterConnection(name ConnectionName, fsys fs.FS) {
	registeredConnections[name] = fsys
}

// AvailableConnections returns the test connection followed by every
// registered connection.
func AvailableConnections() []ConnectionName {
	return append([]ConnectionName{ConnectionTest}, slices.Sorted(maps.Keys(registeredConnections))...)
}

// ValidateConnectionName checks that a connection is available.
func ValidateConnectionName(name ConnectionName) error {
	available := AvailableConnections()
	if slices.Contains(available, name) {
		return nil
	}
	names := make([]string, len(available))
	for i, conn := range available {
		names[i] = string(conn)
	}
	return fmt.Errorf("unknown connection %q, available connections: [%s]",
		name, strings.Join(names, ", "))
}

// connectionFS returns the fixture data of an available connection.
func connectionFS(name ConnectionName) (fs.FS, error) {
	if name == ConnectionTest {
		return fs.Sub(staticFS, "static/test")
	}
	if fsys, ok := registeredConnections[name]; ok {
		return fsys, nil
	}
	return nil, ValidateConnectionName(name)
}
