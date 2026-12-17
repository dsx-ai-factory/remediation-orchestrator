// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nicoadmin_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	nicopb "github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1"
	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/dsx-ai-factory/remediation-orchestrator/moduleloader"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/nico"
	gen "github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/grpc/gen"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nicoadmin"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

const configTemplate = `
[modules.nicoadmin]
admin_grpc_authority = "nico.example.test"
admin_client_cert_path = %q
admin_client_key_path = %q
admin_root_ca_path = %q
request_timeout = "5s"
[[modules.nicoadmin.data_halls]]
cluster = "hall-one"
admin_grpc_addr = %q
`

func load(t *testing.T, config string) (*scriptrt.Runtime, map[string]modules.ModuleFeatures) {
	t.Helper()
	rt, features, err := moduleloader.ConstructDocsRuntimeFromTOML(slogt.New(t), config)
	if err != nil {
		t.Fatal(err)
	}
	for _, feature := range features {
		if closer, ok := feature.Module.(interface{ Close() error }); ok {
			t.Cleanup(func() {
				if err := closer.Close(); err != nil {
					t.Error(err)
				}
			})
		}
	}
	return rt, features
}

func TestModuleIsOptInAndPreservesNicoIdentities(t *testing.T) {
	adminConfig := fmt.Sprintf(configTemplate, "/unused/cert", "/unused/key", "/unused/ca", "unused:443")
	nicoConfig := strings.ReplaceAll(adminConfig, "modules.nicoadmin", "modules.nico")
	baseline, baselineFeatures := load(t, nicoConfig)
	if _, ok := baselineFeatures["nicoadmin"]; ok {
		t.Fatal("nicoadmin loaded without its table")
	}
	combined, combinedFeatures := load(t, nicoConfig+adminConfig)
	before := baselineFeatures["nico"].Activities.Names()
	after := combinedFeatures["nico"].Activities.Names()
	slices.Sort(before)
	slices.Sort(after)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("nico activity names changed")
	}
	if _, ok := combinedFeatures["nico"].Activities.Get("grpc/version"); !ok {
		t.Fatal("legacy activity missing")
	}
	for _, spec := range gen.MethodSpecs() {
		if _, ok := combinedFeatures["nicoadmin"].Activities.Get(spec.Name); !ok {
			t.Errorf("missing activity nicoadmin/%s", spec.Name)
		}
	}
	if got := len(combinedFeatures["nicoadmin"].Activities.Names()); got != len(gen.MethodSpecs()) {
		t.Errorf("registered %d activities, want %d unary RPCs", got, len(gen.MethodSpecs()))
	}
	adminDict := combinedFeatures["nicoadmin"].Module.ToStarDict(nil, nil)
	for _, starType := range combinedFeatures["nicoadmin"].Module.(*nicoadmin.Module).StarTypes() {
		name, err := starType.StarType(combined)
		if err != nil {
			t.Fatal(err)
		}
		if constructor, ok := strings.CutPrefix(name, "nico.grpc."); ok {
			if _, exists := adminDict[constructor]; !exists {
				t.Errorf("missing constructor nicoadmin.%s", constructor)
			}
		}
	}
	for _, forbidden := range []string{"grpc", "dpu_power", "wait_for_dpu_recovery", "dpu_preserving_repair"} {
		if _, ok := combinedFeatures["nicoadmin"].Module.ToStarDict(nil, nil)[forbidden]; ok {
			t.Errorf("exposed %s", forbidden)
		}
	}
	for _, spec := range gen.MessageSpecs() {
		name := "nico.grpc." + spec.Name
		old, err := baseline.GetStarType(name)
		if err != nil {
			continue
		} // Only reachable messages belong to the catalog.
		current, err := combined.GetStarType(name)
		if err != nil {
			t.Fatal(err)
		}
		oldName, _ := old.StarType(baseline)
		newName, _ := current.StarType(combined)
		if oldName != newName || old.ReflectType() != current.ReflectType() {
			t.Errorf("type identity changed for %s", name)
		}
	}
	// Compare the entire documented API, including nested protobuf types.
	nicoDocs := func(rt *scriptrt.Runtime) scriptrt.StarModuleDoc {
		raw, err := scriptrt.GenerateModuleDocs(rt, scriptrt.JSONDocGenerator())
		if err != nil {
			t.Fatal(err)
		}
		var docs scriptrt.StarDocs
		if err := json.Unmarshal([]byte(raw), &docs); err != nil {
			t.Fatal(err)
		}
		for _, doc := range docs {
			if doc.Name == "nico" {
				return doc
			}
		}
		t.Fatal("nico documentation missing")
		return scriptrt.StarModuleDoc{}
	}
	if !reflect.DeepEqual(nicoDocs(baseline), nicoDocs(combined)) {
		t.Fatal("nico public API documentation changed")
	}
	_, emptyFeatures := load(t, "")
	if _, ok := emptyFeatures["nicoadmin"]; ok {
		t.Fatal("empty config enabled nicoadmin")
	}
}

func TestLoadedModuleCallsMTLSServerFromStarlark(t *testing.T) {
	config, server := startServer(t)
	rt, features := load(t, config)
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	for _, name := range features["nicoadmin"].Activities.Names() {
		fn, _ := features["nicoadmin"].Activities.Get(name)
		env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: "nicoadmin/" + name})
	}
	var scheduled []string
	env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
		scheduled = append(scheduled, info.ActivityType.Name)
	})
	env.ExecuteWorkflow(func(ctx workflow.Context) (string, error) {
		repl := scriptrt.NewREPLSession(rt, nil, scriptrt.WithTemporalThreadModifier(ctx))
		machine, _, queryErr := repl.Execute(`nicoadmin.find_machine_ids(
    request=nicoadmin.MachineSearchConfig(include_dpus=True, rack_id=nicoadmin.RackId(id="rack-1")),
    data_hall="hall-one",
).machine_ids[0].id`)
		if queryErr != nil {
			return "", queryErr
		}
		if id, _ := starlark.AsString(machine); id != "machine-1" {
			return "", fmt.Errorf("machine ID = %q", id)
		}
		value, _, err := repl.Execute(`nicoadmin.echo(request=nicoadmin.EchoRequest(message="hello")).message`)
		if err != nil {
			return "", err
		}
		message, _ := starlark.AsString(value)
		return message, nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var message string
	if err := env.GetWorkflowResult(&message); err != nil {
		t.Fatal(err)
	}
	if message != "hello" || server.calls.Load() != 1 {
		t.Fatalf("message=%q calls=%d", message, server.calls.Load())
	}
	if !reflect.DeepEqual(scheduled, []string{"nicoadmin/find_machine_ids", "nicoadmin/echo"}) {
		t.Fatalf("scheduled %v", scheduled)
	}
	if !server.typedRequest.Load() {
		t.Fatal("server did not receive the typed nested request")
	}
	if _, err := scriptrt.GenerateModuleDocs(rt, scriptrt.JSONDocGenerator()); err != nil {
		t.Fatal(err)
	}
}

func TestRoutingRejectsBeforeScheduling(t *testing.T) {
	config := fmt.Sprintf(configTemplate, "/unused/cert", "/unused/key", "/unused/ca", "unused:443")
	for _, test := range []struct{ name, config, hall, want string }{
		{"unknown", config, "unknown", "unknown data hall"},
		{"ambiguous", config + `
[[modules.nicoadmin.data_halls]]
cluster = "hall-two"
admin_grpc_addr = "unused:443"
`, "", "data_hall is required"},
	} {
		t.Run(test.name, func(t *testing.T) {
			rt, _ := load(t, test.config)
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			// A workflow can have frozen the legacy nico route version before
			// it starts using nicoadmin. That must not disable admin routing.
			env.OnGetVersion("nico-grpc-record-data-hall", workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
			started := 0
			env.SetOnActivityStartedListener(func(_ *activity.Info, _ context.Context, _ converter.EncodedValues) { started++ })
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				workflow.GetVersion(ctx, "nico-grpc-record-data-hall", workflow.DefaultVersion, 1)
				repl := scriptrt.NewREPLSession(rt, nil, scriptrt.WithTemporalThreadModifier(ctx))
				_, _, err := repl.Execute(fmt.Sprintf(`nicoadmin.version(request=nicoadmin.VersionRequest(), data_hall=%q)`, test.hall))
				return err
			})
			if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %s", err, test.want)
			}
			if started != 0 {
				t.Fatalf("started %d activities", started)
			}
		})
	}
}

type echoServer struct {
	nicopb.UnimplementedForgeServer
	calls        atomic.Int32
	typedRequest atomic.Bool
}

func (s *echoServer) Echo(_ context.Context, request *nicopb.EchoRequest) (*nicopb.EchoResponse, error) {
	s.calls.Add(1)
	return &nicopb.EchoResponse{Message: request.GetMessage()}, nil
}

func (s *echoServer) FindMachineIds(_ context.Context, request *nicopb.MachineSearchConfig) (*nicopb.MachineIdList, error) {
	s.typedRequest.Store(request.GetIncludeDpus() && request.GetRackId().GetId() == "rack-1")
	return &nicopb.MachineIdList{MachineIds: []*nicopb.MachineId{{Id: "machine-1"}}}, nil
}

func startServer(t *testing.T) (string, *echoServer) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	issue := func(serial int64, usage x509.ExtKeyUsage) ([]byte, *ecdsa.PrivateKey) {
		leafKey, keyErr := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if keyErr != nil {
			t.Fatal(keyErr)
		}
		cert := &x509.Certificate{
			SerialNumber: big.NewInt(serial), DNSNames: []string{"nico.example.test"},
			NotBefore: ca.NotBefore, NotAfter: ca.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage},
		}
		der, certErr := x509.CreateCertificate(rand.Reader, cert, ca, &leafKey.PublicKey, key)
		if certErr != nil {
			t.Fatal(certErr)
		}
		return der, leafKey
	}
	serverDER, serverKey := issue(2, x509.ExtKeyUsageServerAuth)
	clientDER, clientKey := issue(3, x509.ExtKeyUsageClientAuth)
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}))
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{
		MinVersion: tls.VersionTLS12, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots,
		Certificates: []tls.Certificate{{Certificate: [][]byte{serverDER}, PrivateKey: serverKey}},
	})))
	service := &echoServer{}
	nicopb.RegisterForgeServer(server, service)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	dir := t.TempDir()
	write := func(name, kind string, data []byte) string {
		path := filepath.Join(dir, name)
		if writeErr := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}), 0o600); writeErr != nil {
			t.Fatal(writeErr)
		}
		return path
	}
	keyDER, err := x509.MarshalECPrivateKey(clientKey)
	if err != nil {
		t.Fatal(err)
	}
	certPath := write("client.crt", "CERTIFICATE", clientDER)
	keyPath := write("client.key", "EC PRIVATE KEY", keyDER)
	caPath := write("ca.crt", "CERTIFICATE", caDER)
	return fmt.Sprintf(configTemplate, certPath, keyPath, caPath, listener.Addr().String()), service
}
