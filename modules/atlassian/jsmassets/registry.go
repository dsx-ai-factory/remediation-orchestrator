// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package jsmassets

// moduleRegistry maps module names to module instances. When an Object is
// passed to a temporal activity, it will be serialized. The anonymous
// functions that we use as activity definitions aren't serializable.
// So, this mapping allows us to look up the module by name so that we
// can reattach the activity funcs.
var moduleRegistry = make(map[string]*module)
