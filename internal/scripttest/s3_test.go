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

func TestS3(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "s3_test.star", `load("maestro_test", "test", "assert")

SCRIPT = """
def names(prefix):
    '''List object names.

    Args:
        prefix: string, prefix to list.
    '''
    return objectstore.list(prefix)

def size(path):
    '''Read an object's size.

    Args:
        path: string, object to read.
    '''
    return objectstore.get_file(path).size

def copy(path, prefix):
    '''Copy an object under a prefix.

    Args:
        path: string, object to copy.
        prefix: string, prefix to copy it under.
    '''
    return objectstore.upload_file(objectstore.get_file(path), prefix)
"""

def test_s3():
    bucket = test.s3(objects={
        "logs/a.txt": "alpha",
        "logs/big.bin": {"body": "x", "size": 5000000000},
        "other/b.txt": "beta",
    })
    env = test.environment(mock_db=True, scripts={"store.star": SCRIPT}, config='''
[modules.objectstore]
bucket_name = "test"
access_key_id = "fake"
secret_access_key = "fake"
base_endpoint = "%s"
''' % bucket.url)

    assert.eq(env.call("store.star", "names", args={"prefix": "logs/"}).value, ["logs/a.txt", "logs/big.bin"])
    assert.eq(env.call("store.star", "size", args={"path": "logs/a.txt"}).value, 5)
    assert.eq(env.call("store.star", "size", args={"path": "logs/big.bin"}).value, 5000000000)
    assert.eq(env.call("store.star", "copy", args={"path": "logs/a.txt", "prefix": "copies"}).value, "copies/a.txt")
    assert.eq(bucket.objects(), {"copies/a.txt": "alpha", "logs/a.txt": "alpha", "logs/big.bin": "x", "other/b.txt": "beta"})

    assert.fails(lambda: test.s3(objects={"a": 1}), "must be a string or a dict")
    assert.fails(lambda: test.s3(objects={"a": {"length": 1}}), "unknown object field")
`)
	err := Execute(t.Context(), Case{File: "s3_test.star", Name: "test_s3", Timeout: time.Minute}, Execution{Root: root, Directory: t.TempDir(), Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
}
