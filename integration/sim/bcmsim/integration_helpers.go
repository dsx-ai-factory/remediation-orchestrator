// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package bcmsim

import (
	crand "crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// NewBCMSimulator creates a named simulator with temporary credentials for integration tests.
func NewBCMSimulator(t *testing.T, name string) (*BCMSimulator, error) {
	t.Helper()

	if name == "" {
		return nil, fmt.Errorf("simulator name is required")
	}
	sim := New()
	certFilePath, keyFilePath, err := writeFakeCert(t.TempDir())
	if err != nil {
		return nil, fmt.Errorf("write simulator certificate: %w", err)
	}

	sim.name = name
	sim.certFilePath = certFilePath
	sim.keyFilePath = keyFilePath
	return sim, nil
}

func (s *BCMSimulator) AdditionalModuleConfig(handlerAddress string) (string, string) {
	return "bcm_" + s.name, fmt.Sprintf(`
url = "http://%s"
disable_ssl_verification = true
cert_file = "%s"
cert_key_file = "%s"
wait_for_node_uptime_sleep_duration_override = "1s"
initial_polling_delay_override = "1s"
poll_oci_nodes_interval = "5m"
slurm_cluster_id = "slurm-cluster-001"
`, handlerAddress, s.certFilePath, s.keyFilePath)
}

func writeFakeCert(directory string) (string, string, error) {
	certFile := filepath.Join(directory, "cert.pem")
	keyFile := filepath.Join(directory, "key.pem")

	key, err := rsa.GenerateKey(crand.Reader, 4096)
	if err != nil {
		return "", "", fmt.Errorf("generate private key: %w", err)
	}

	template := x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now(),
		NotAfter:     time.Now().Add(time.Hour * 24 * 180),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}

	certDER, err := x509.CreateCertificate(crand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		return "", "", fmt.Errorf("create certificate: %w", err)
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})

	if err := os.WriteFile(certFile, certPEM, 0o644); err != nil {
		return "", "", fmt.Errorf("write certificate: %w", err)
	}
	if err := os.WriteFile(keyFile, keyPEM, 0o600); err != nil {
		return "", "", fmt.Errorf("write private key: %w", err)
	}

	return certFile, keyFile, nil
}
