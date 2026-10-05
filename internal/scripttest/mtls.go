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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"time"
)

// mtlsCertificates are a CA and the server and client certificates it signed.
type mtlsCertificates struct {
	caDER     []byte
	server    tls.Certificate
	clientKey *ecdsa.PrivateKey
	clientDER []byte
}

// newMTLSCertificates makes certificates for a fake that clients reach by
// serverName.
func newMTLSCertificates(serverName string) (mtlsCertificates, error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return mtlsCertificates{}, err
	}
	caTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: serverName + " CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		return mtlsCertificates{}, err
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		return mtlsCertificates{}, err
	}
	leaf := func(serial int64, usage x509.ExtKeyUsage) (*ecdsa.PrivateKey, []byte, error) {
		key, keyErr := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if keyErr != nil {
			return nil, nil, keyErr
		}
		der, certErr := x509.CreateCertificate(rand.Reader, &x509.Certificate{
			SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: serverName}, DNSNames: []string{serverName},
			NotBefore: caTemplate.NotBefore, NotAfter: caTemplate.NotAfter,
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage},
		}, ca, &key.PublicKey, caKey)
		return key, der, certErr
	}
	serverKey, serverDER, err := leaf(2, x509.ExtKeyUsageServerAuth)
	if err != nil {
		return mtlsCertificates{}, err
	}
	clientKey, clientDER, err := leaf(3, x509.ExtKeyUsageClientAuth)
	if err != nil {
		return mtlsCertificates{}, err
	}
	return mtlsCertificates{
		caDER:     caDER,
		server:    tls.Certificate{Certificate: [][]byte{serverDER}, PrivateKey: serverKey},
		clientKey: clientKey,
		clientDER: clientDER,
	}, nil
}
