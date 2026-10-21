// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptruntimedigest

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestComputeCanonicalizesTOML(t *testing.T) {
	first, err := Compute(`
datacenter = "example"

[modules.example]
enabled = true
retries = 3

[secrets]
token = "{env:FIRST_TOKEN}"
`)
	if err != nil {
		t.Fatalf("Compute(first) error = %v", err)
	}

	second, err := Compute(`
datacenter = "example"

[secrets]
token = "{env:ROTATED_TOKEN}"

[modules.example]
retries = 3
enabled = true
`)
	if err != nil {
		t.Fatalf("Compute(second) error = %v", err)
	}

	if !bytes.Equal(first, second) {
		t.Fatalf("equivalent digests differ: %x != %x", first, second)
	}
	if len(first) != Size {
		t.Fatalf("digest length = %d, want %d", len(first), Size)
	}
}

func TestComputeIncludesRuntimeConfiguration(t *testing.T) {
	first, err := Compute("[modules.example]\nenabled = true\n")
	if err != nil {
		t.Fatalf("Compute(first) error = %v", err)
	}
	second, err := Compute("[modules.example]\nenabled = false\n")
	if err != nil {
		t.Fatalf("Compute(second) error = %v", err)
	}
	if bytes.Equal(first, second) {
		t.Fatal("different runtime configurations produced the same digest")
	}
}

func TestComputePreservesTOMLScalarTypes(t *testing.T) {
	tests := []struct {
		name   string
		first  string
		second string
	}{
		{name: "integer and float", first: "value = 1\n", second: "value = 1.0\n"},
		{name: "boolean and string", first: "value = true\n", second: "value = \"true\"\n"},
		{name: "datetime and string", first: "value = 1979-05-27T07:32:00Z\n", second: "value = \"1979-05-27T07:32:00Z\"\n"},
		{name: "array integer and float", first: "value = [1]\n", second: "value = [1.0]\n"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			first, err := Compute(test.first)
			if err != nil {
				t.Fatalf("Compute(first) error = %v", err)
			}
			second, err := Compute(test.second)
			if err != nil {
				t.Fatalf("Compute(second) error = %v", err)
			}
			if bytes.Equal(first, second) {
				t.Fatalf("distinct TOML scalar types produced the same identity: %x", first)
			}
		})
	}
}

func TestComputeCanonicalizesEquivalentScalarSpellings(t *testing.T) {
	first, err := Compute("integer = 1_000\nfloat = 1.0\ntimestamp = 1979-05-27 07:32:00z\n")
	if err != nil {
		t.Fatalf("Compute(first) error = %v", err)
	}
	second, err := Compute("timestamp = 1979-05-27T07:32:00Z\nfloat = 1e0\ninteger = 1000\n")
	if err != nil {
		t.Fatalf("Compute(second) error = %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("equivalent scalar spellings differ: %x != %x", first, second)
	}
}

func TestComputeDoesNotResolveExternalPlaceholders(t *testing.T) {
	got, err := Compute("[modules.example]\ntoken = \"{env:UNSET_TEST_TOKEN}\"\n")
	if err != nil {
		t.Fatalf("Compute() error = %v", err)
	}
	if len(got) != Size {
		t.Fatalf("digest length = %d, want %d", len(got), Size)
	}
}

func TestComputeRejectsInvalidTOML(t *testing.T) {
	if _, err := Compute("not valid TOML"); err == nil {
		t.Fatal("Compute() error = nil, want invalid TOML error")
	}
}

func TestComputeGoldenDigest(t *testing.T) {
	got, err := Compute("datacenter = \"example\"\n[modules.example]\nenabled = true\n")
	if err != nil {
		t.Fatalf("Compute() error = %v", err)
	}

	const want = "741b5e745fca085e89e9f61a121a0dc69e0dbad6f339aacdce6478b1d1309e49"
	if hex.EncodeToString(got) != want {
		t.Fatalf("digest = %x, want %s", got, want)
	}
}
