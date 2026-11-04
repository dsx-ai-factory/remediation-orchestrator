// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import "fmt"

// ValidatorContract identifies an input/output protocol declared by a validator.
// The zero value leaves existing validators outside any declared protocol.
type ValidatorContract string

// ContractDispatch declares dispatch requests with result-record File references.
const ContractDispatch ValidatorContract = "dispatch"

func (c ValidatorContract) validate(nodeLockMode NodeLockMode) error {
	if c == "" {
		return nil
	}
	if c != ContractDispatch {
		return fmt.Errorf("unknown validator contract %q", c)
	}
	if nodeLockMode.orDefault() != NodeLockAllOrNothing {
		return fmt.Errorf("dispatch contract requires all_or_nothing node locking")
	}
	return nil
}
