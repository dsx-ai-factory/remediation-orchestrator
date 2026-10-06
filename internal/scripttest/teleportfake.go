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
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"

	"github.com/gravitational/teleport/api/client/proto"
	"github.com/gravitational/teleport/api/types"
	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlarkstruct"
)

// teleportServerName is the name the Teleport client verifies on the auth
// server's certificate.
const teleportServerName = "teleport.cluster.local"

// teleportFake is a Teleport auth server that lists nodes, the only call the
// teleport module makes.
type teleportFake struct {
	proto.UnimplementedAuthServiceServer
	nodes []*types.ServerV2
}

func (e *execution) teleportFake(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if e.loading != 0 {
		return nil, errors.New("create Teleport fakes inside test functions, not during module loading")
	}
	var nodes *starlark.List
	if err := starlark.UnpackArgs("test.teleport_fake", args, kwargs, "nodes", &nodes); err != nil {
		return nil, err
	}
	fake := &teleportFake{}
	for value := range nodes.Elements() {
		node, err := teleportNode(value)
		if err != nil {
			return nil, fmt.Errorf("test.teleport_fake: %w", err)
		}
		fake.nodes = append(fake.nodes, node)
	}
	serverCert, identity, err := teleportCredentials()
	if err != nil {
		return nil, err
	}
	file, err := os.CreateTemp(e.Directory, "teleport-identity-*")
	if err != nil {
		return nil, err
	}
	_, writeErr := file.Write(identity)
	if err = errors.Join(writeErr, file.Close()); err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{Certificates: []tls.Certificate{serverCert}})))
	proto.RegisterAuthServiceServer(server, fake)
	go server.Serve(listener)
	e.closers = append(e.closers, server.Stop)
	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		"address":       starlark.String(listener.Addr().String()),
		"identity_path": starlark.String(file.Name()),
	}), nil
}

// teleportNode reads {"hostname": ..., "name"?: ..., "labels"?: {...}}. The
// name defaults to the hostname.
func teleportNode(value starlark.Value) (*types.ServerV2, error) {
	fields, ok := value.(*starlark.Dict)
	if !ok {
		return nil, fmt.Errorf("nodes must be dicts, got %s", value.Type())
	}
	var name, hostname string
	labels := map[string]string{}
	for key, field := range fields.Entries() {
		ok := true
		switch key {
		case starlark.String("name"):
			name, ok = starlark.AsString(field)
		case starlark.String("hostname"):
			hostname, ok = starlark.AsString(field)
		case starlark.String("labels"):
			var dict *starlark.Dict
			if dict, ok = field.(*starlark.Dict); ok {
				for _, label := range dict.Items() {
					labelKey, keyOK := starlark.AsString(label[0])
					labelValue, valueOK := starlark.AsString(label[1])
					if !keyOK || !valueOK {
						return nil, fmt.Errorf("node labels must map strings to strings, got %s: %s", label[0].Type(), label[1].Type())
					}
					labels[labelKey] = labelValue
				}
			}
		default:
			return nil, fmt.Errorf("unknown node field %s", key)
		}
		if !ok {
			return nil, fmt.Errorf("node field %s has type %s", key, field.Type())
		}
	}
	if hostname == "" {
		return nil, errors.New("a node needs a hostname")
	}
	if name == "" {
		name = hostname
	}
	node, err := types.NewNode(name, types.SubKindTeleportNode, types.ServerSpecV2{Hostname: hostname}, labels)
	if err != nil {
		return nil, err
	}
	return node.(*types.ServerV2), nil
}

// ListResources returns every node matching the request's labels and search
// keywords the way Teleport matches them, in one page.
func (f *teleportFake) ListResources(_ context.Context, request *proto.ListResourcesRequest) (*proto.ListResourcesResponse, error) {
	if request.ResourceType != types.KindNode {
		return nil, fmt.Errorf("the Teleport fake lists only nodes, got %s", request.ResourceType)
	}
	response := &proto.ListResourcesResponse{}
	for _, node := range f.nodes {
		if types.MatchLabels(node, request.Labels) && node.MatchSearch(request.SearchKeywords) {
			response.Resources = append(response.Resources, &proto.PaginatedResource{Resource: &proto.PaginatedResource_Node{Node: node}})
		}
	}
	response.TotalCount = int32(len(response.Resources))
	return response, nil
}

// teleportCredentials returns the auth server's certificate and an identity
// file for the client: its key, the SSH certificate every identity file
// carries, its TLS certificate and the CA that signed both TLS certificates.
func teleportCredentials() (tls.Certificate, []byte, error) {
	certificates, err := newMTLSCertificates(teleportServerName)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	clientPKCS8, err := x509.MarshalPKCS8PrivateKey(certificates.clientKey)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	signer, err := ssh.NewSignerFromKey(certificates.clientKey)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	sshCert := &ssh.Certificate{Key: signer.PublicKey(), CertType: ssh.UserCert, KeyId: "script-test", ValidBefore: ssh.CertTimeInfinity}
	if err := sshCert.SignCert(rand.Reader, signer); err != nil {
		return tls.Certificate{}, nil, err
	}
	identity := slices.Concat(
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: clientPKCS8}),
		ssh.MarshalAuthorizedKey(sshCert),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificates.clientDER}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificates.caDER}),
	)
	return certificates.server, identity, nil
}
