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

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
)

func TestNebius(t *testing.T) {
	assets, err := dbtest.PostgresConfig(false)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	writeFixture(t, root, "nebius_test.star", `load("maestro_test", "test", "assert")

SCRIPT = """
def hostnames():
    '''Return the bcm_hostname label of every Nebius instance.'''
    return [i.labels.get("bcm_hostname") for i in nebius.list_instances()]
"""

def test_nebius():
    fake = test.grpc_fake({
        "/nebius.iam.v1.TokenExchangeService/Exchange": [{"json": {"accessToken": "token", "tokenType": "Bearer"}}],
        "/nebius.compute.v1.InstanceService/List": [{"json": {"items": [{"metadata": {"id": "instance-1", "labels": {"bcm_hostname": "node-1"}}}]}}],
    })
    config = '[modules.signalstore]\n[modules.nebius]\nPrivateKey = %r\nPublicKeyId = "publickey-test"\nServiceAccountId = "serviceaccount-test"\nDomain = "api.example.test:443"\nTenantID = "project-test"\n' % test.rsa_key().pem
    env = test.environment(nebius=fake, config=config, scripts={"instances.star": SCRIPT})
    assert.eq(env.call("instances.star", "hostnames").value, ["node-1"])

    assert.fails(lambda: test.environment(mock_db=True, nebius=fake.address, scripts={"instances.star": SCRIPT}), "nebius must come from test.grpc_fake")
`)
	err = Execute(t.Context(), Case{File: "nebius_test.star", Name: "test_nebius", Timeout: 2 * time.Minute}, Execution{Root: root, Directory: t.TempDir(), PostgreSQLBinaries: assets.BinariesPath, Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
}
