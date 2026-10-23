// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package dbtest

// CleanupTestProcess is seeded before the shared-runtime change lands so
// handwritten TestMain files have a stable call site in every affected package.
func CleanupTestProcess() error {
	return nil
}
