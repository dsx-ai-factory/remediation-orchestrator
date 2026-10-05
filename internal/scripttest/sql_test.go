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
	"reflect"
	"testing"
)

func TestNormalizeSQLValue(t *testing.T) {
	id := [16]byte{0x12, 0x3e, 0x45, 0x67, 0xe8, 0x9b, 0x12, 0xd3, 0xa4, 0x56, 0x42, 0x66, 0x14, 0x17, 0x40, 0}
	const text = "123e4567-e89b-12d3-a456-426614174000"
	for _, test := range []struct{ value, want any }{
		{id, text},
		{nil, nil},
		{[]any{id, nil, []any{id}}, []any{text, nil, []any{text}}},
		{[]any{int64(9007199254740993), 42.0, true, "text"}, []any{int64(9007199254740993), 42.0, true, "text"}},
		{[]byte{1, 2}, []byte{1, 2}},
	} {
		if got := normalizeSQLValue(test.value); !reflect.DeepEqual(got, test.want) {
			t.Fatalf("normalize(%#v) = %#v, want %#v", test.value, got, test.want)
		}
	}
}
