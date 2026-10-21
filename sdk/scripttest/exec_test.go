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
	"io"
	"testing"
	"time"
)

func TestExec(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "exec_test.star", `load("maestro_test", "test", "assert")

PROGRAM = """
cat config/input.txt
printf '%s\\n' "$GREETING"
mkdir out
cat > out/stdin.txt
echo failed >&2
exit 3
"""

def test_exec():
    result = test.exec(["sh", "-c", PROGRAM], stdin="from stdin", env={"GREETING": "hello"}, files={"config/input.txt": "seeded\n"})
    assert.eq(result.exit_code, 3)
    assert.eq(result.stdout, "seeded\nhello\n")
    assert.eq(result.stderr, "failed\n")
    assert.eq(result.files, {"config/input.txt": "seeded\n", "out/stdin.txt": "from stdin"})
    assert.fails(lambda: test.exec([]), "argv is empty")
    assert.fails(lambda: test.exec(["true"], files={"../escape": ""}), "relative paths")
    assert.fails(lambda: test.exec(["/nonexistent/program"]), "test.exec /nonexistent/program")
`)
	err := Execute(t.Context(), Case{File: "exec_test.star", Name: "test_exec", Timeout: time.Minute}, Execution{Root: root, Directory: t.TempDir(), Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
}
