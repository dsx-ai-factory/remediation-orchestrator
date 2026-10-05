// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurmutil

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// SecondsSinceEpoch represents SLURM seconds-from-epoch fields that can be encoded in multiple formats.
type SecondsSinceEpoch struct {
	Set      bool  `json:"set"`
	Infinite bool  `json:"infinite"`
	Number   int64 `json:"number"`
}

// UnmarshalJSON handles int, struct, and RFC3339 forms from different SLURM versions/configurations.
func (optNum *SecondsSinceEpoch) UnmarshalJSON(p []byte) error {
	p = bytes.TrimSpace(p)
	if bytes.HasPrefix(p, []byte("{")) && bytes.HasSuffix(p, []byte("}")) {
		type cloneType SecondsSinceEpoch
		x := cloneType(*optNum)
		if err := json.Unmarshal(p, &x); err != nil {
			return err
		}
		*optNum = SecondsSinceEpoch(x)
		return nil
	}

	if bytes.HasPrefix(p, []byte(`"`)) && bytes.HasSuffix(p, []byte(`"`)) {
		str := string(p[1 : len(p)-1])
		var (
			tm  time.Time
			err error
		)
		if strings.Contains(str, "Z") {
			tm, err = time.Parse(time.RFC3339, str)
		} else {
			tm, err = time.Parse("2006-01-02T15:04:05", str)
		}
		if err != nil {
			return err
		}
		optNum.Set = true
		optNum.Infinite = false
		optNum.Number = tm.Unix()
		return nil
	}

	val, err := strconv.ParseInt(string(p), 10, 64)
	if err != nil {
		return err
	}
	optNum.Set = true
	optNum.Infinite = false
	optNum.Number = val
	return nil
}
