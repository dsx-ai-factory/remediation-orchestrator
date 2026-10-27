// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package classifiertest provides a hand-labeled golden dataset and accuracy
// harness for measuring screentest failure-classification quality.
//
// Fixtures live at testdata/golden/<cluster>.json. The cluster labels group
// synthetic cases; they do not identify deployments. Values, commands, and
// observations are invented, while classification labels preserve regression cases.
package classifiertest
