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
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeFixture(t *testing.T, root, name, source string) {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDiscover(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "tests/b_test.star", "TEST_TIMEOUT = \"3m\"\ndef test_b():\n    pass\n")
	writeFixture(t, root, "tests/a_test.star", "load(\"helper.star\", \"test_imported\")\ndef test_a():\n    pass\n")
	writeFixture(t, root, "helper.star", "def test_imported():\n    pass\n")
	cases, err := Discover(root, nil, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 2 || cases[0].ID() != "tests/a_test.star::test_a" || cases[1].Timeout != 3*time.Minute {
		t.Fatalf("%+v", cases)
	}
	cases, err = Discover(root, []string{"tests", "tests/a_test.star"}, "test_a$", time.Second)
	if err != nil || len(cases) != 1 || cases[0].Timeout != time.Second {
		t.Fatalf("%+v, %v", cases, err)
	}
	cases, err = Discover(root, []string{"helper.star"}, "", 0)
	if err != nil || len(cases) != 1 {
		t.Fatalf("%+v, %v", cases, err)
	}
}

func TestDiscoverRejectsInvalidSelection(t *testing.T) {
	for _, source := range []string{
		"def test_bad(arg):\n    pass\n",
		"TEST_TIMEOUT = \"bad\"\ndef test_ok():\n    pass\n",
		"TEST_TIMEOUT = str(3)\ndef test_ok():\n    pass\n",
		"def helper():\n    pass\n",
	} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			writeFixture(t, root, "tests/bad_test.star", source)
			if _, err := Discover(root, nil, "", 0); err == nil {
				t.Fatal("accepted invalid test")
			}
		})
	}
	root := t.TempDir()
	writeFixture(t, root, "tests/ok_test.star", "def test_ok():\n    pass\n")
	for _, args := range [][]string{{"missing.star"}, {"../outside.star"}} {
		if _, err := Discover(root, args, "", 0); err == nil {
			t.Fatal("accepted invalid path")
		}
	}
	for _, filter := range []string{"[", "no_match"} {
		if _, err := Discover(root, nil, filter, 0); err == nil {
			t.Fatal("accepted invalid filter or empty selection")
		}
	}
	outside := t.TempDir()
	writeFixture(t, outside, "escape.star", "def test_escape():\n    pass\n")
	if err := os.Symlink(filepath.Join(outside, "escape.star"), filepath.Join(root, "tests/escape_test.star")); err != nil {
		t.Fatal(err)
	}
	if _, err := Discover(root, nil, "", 0); err == nil {
		t.Fatal("accepted escaping symlink")
	}
}
