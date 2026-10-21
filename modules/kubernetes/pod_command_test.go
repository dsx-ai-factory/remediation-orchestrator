// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package kubernetes

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"k8s.io/client-go/kubernetes/fake"
)

func TestExecutorPodKeepsArgumentsLiteral(t *testing.T) {
	args := []string{"two words", "", "single'quote", `double"quote`, "; printf injected", "$(printf injected)", "`printf injected`", "line1\nline2", "*.txt", "$HOME"}
	activities := &Activities{}
	pod, err := activities.createExecutorPod(context.Background(), fake.NewSimpleClientset(), "literal-args", executeOnNodeArgs{
		Namespace: "default", NodeName: "node", Image: "example/image:latest",
		Command: `printf '%s\000'`, Args: args,
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd := pod.Spec.Containers[0].Command
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, cmd[0], cmd[1:]...).CombinedOutput()
	if err != nil {
		t.Fatalf("pod command failed: %v: %s", err, output)
	}
	got := strings.Split(strings.TrimSuffix(string(output), "\x00"), "\x00")
	if !reflect.DeepEqual(got, args) {
		t.Fatalf("received arguments = %q, want %q", got, args)
	}
}

func TestPodShellCommandPreservesPrograms(t *testing.T) {
	cmd := podShellCommand("printf input | tr a-z A-Z", nil)
	output, err := exec.Command(cmd[0], cmd[1:]...).CombinedOutput()
	if err != nil || string(output) != "INPUT" {
		t.Fatalf("pipeline result = %q, error = %v", output, err)
	}
}

func TestExecInPodKeepsArgumentsLiteral(t *testing.T) {
	requests := make(chan []string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/namespaces/default/pods/example/exec" {
			t.Errorf("unexpected request: %s", r.URL.Path)
		}
		requests <- r.URL.Query()["command"]
		http.Error(w, "test stops before SPDY upgrade", http.StatusBadRequest)
	}))
	t.Cleanup(server.Close)
	kubeConfig := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: test
  cluster:
    server: %s
contexts:
- name: test
  context:
    cluster: test
    user: test
users:
- name: test
  user: {}
`, server.URL)
	configPath := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(configPath, []byte(kubeConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	activities := NewActivities(configPath)
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(activities.execInPod)
	args := []string{"", "two words", "single'quote", "; printf injected", "$(printf injected)", "`printf injected`", "line1\nline2"}
	_, err := env.ExecuteActivity(activities.execInPod, execInPodArgs{
		ClusterName: "test", Namespace: "default", PodName: "example",
		Command: `printf '%s\000'`, Args: args,
	})
	if err == nil {
		t.Fatal("expected the test server to reject the SPDY upgrade")
	}
	select {
	case cmd := <-requests:
		output, runErr := exec.Command(cmd[0], cmd[1:]...).CombinedOutput()
		if runErr != nil {
			t.Fatalf("exec command failed: %v: %s", runErr, output)
		}
		got := strings.Split(strings.TrimSuffix(string(output), "\x00"), "\x00")
		if !reflect.DeepEqual(got, args) {
			t.Fatalf("received arguments = %q, want %q", got, args)
		}
	default:
		t.Fatal("exec activity never reached the API server")
	}
}
