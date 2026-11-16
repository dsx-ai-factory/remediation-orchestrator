// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/secrets"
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
	// Room for the follow-up kill exec a failed stream sends; a full channel would block the
	// handler and deadlock the activity.
	requests := make(chan []string, 4)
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
		// Arguments ride stdin now, so the exec argv is only the fixed wrapper; the
		// literal-arguments proof runs the same wrapper and script shape locally.
		if !reflect.DeepEqual(cmd, killablePodWrapper()) {
			t.Fatalf("exec command = %q, want the killable wrapper", cmd)
		}
	default:
		t.Fatal("exec activity never reached the API server")
	}
	pidFile := filepath.Join(t.TempDir(), "cmd.pid")
	wrapper := killablePodWrapper()
	run := exec.Command(wrapper[0], wrapper[1:]...)
	run.Stdin = strings.NewReader(killablePodScript(pidFile, podShellCommand(`printf '%s\000'`, args), nil))
	output, runErr := run.CombinedOutput()
	if runErr != nil {
		t.Fatalf("exec command failed: %v: %s", runErr, output)
	}
	got := strings.Split(strings.TrimSuffix(string(output), "\x00"), "\x00")
	if !reflect.DeepEqual(got, args) {
		t.Fatalf("received arguments = %q, want %q", got, args)
	}
}

func TestPodEnvScriptKeepsValuesLiteral(t *testing.T) {
	env := map[string]string{
		"B_TWO":     "two words",
		"A_QUOTE":   `single'quote "double" $(printf injected)`,
		"C_NEWLINE": "line1\nline2",
	}
	cmd := podShellCommand(`printf '%s\000' "$A_QUOTE" "$B_TWO" "$C_NEWLINE"`, nil)
	run := exec.Command("/bin/sh", "-s")
	run.Stdin = strings.NewReader(podEnvScript(cmd, env))
	output, err := run.CombinedOutput()
	if err != nil {
		t.Fatalf("env script failed: %v: %s", err, output)
	}
	got := strings.Split(strings.TrimSuffix(string(output), "\x00"), "\x00")
	want := []string{env["A_QUOTE"], env["B_TWO"], env["C_NEWLINE"]}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("received values = %q, want %q", got, want)
	}
}

// Secrets only resolve inside an activity that a workflow authorized. The fake server rejects the
// connection upgrade, so tests can read the exec request without a real pod.
func runExecInPod(t *testing.T, secretValues map[string]string, args execInPodArgs) ([]string, error) {
	t.Helper()
	requests := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.URL.String()
		http.Error(w, "test stops before SPDY upgrade", http.StatusBadRequest)
	}))
	t.Cleanup(server.Close)
	activities := NewActivities(writeTestKubeconfig(t, server.URL))
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetContextPropagators([]workflow.ContextPropagator{secrets.NewManager(secretValues, slogt.New(t)).NewContextPropagator()})
	env.RegisterActivity(activities.execInPod)
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = secrets.Provide(ctx, secrets.NamesFromEnvironment(args.Env))
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: time.Minute,
			RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 1},
		})
		return workflow.ExecuteActivity(ctx, activities.execInPod, args).Get(ctx, nil)
	})
	err := env.GetWorkflowError()
	close(requests)
	var urls []string
	for url := range requests {
		urls = append(urls, url)
	}
	return urls, err
}

func TestExecInPodKeepsSecretsOutOfTheRequest(t *testing.T) {
	urls, err := runExecInPod(t, map[string]string{"TOKEN": "s3cret-value"}, execInPodArgs{
		ClusterName: "test", Namespace: "default", PodName: "example",
		Command: "true",
		Env:     map[string]string{"TOKEN": "{secret:TOKEN}"},
		Timeout: 5 * time.Minute,
	})
	if err == nil {
		t.Fatal("expected the test server to reject the SPDY upgrade")
	}
	execRequests := 0
	for _, url := range urls {
		if strings.Contains(url, "s3cret-value") || strings.Contains(url, "TOKEN") {
			t.Fatalf("request URL carries env data: %s", url)
		}
		// The follow-up kill exec shares the path but takes no stdin; only the command
		// exec must carry the killable wrapper on stdin.
		if strings.Contains(url, "/exec") && strings.Contains(url, "stdin=true") {
			execRequests++
			if !strings.Contains(url, "command=-c") {
				t.Fatalf("exec URL = %s, want the killable wrapper", url)
			}
		}
	}
	if execRequests == 0 {
		t.Fatal("exec activity never sent an exec request")
	}
}

func TestExecInPodTargetsTheRequestedContainer(t *testing.T) {
	for _, tt := range []struct{ container, want string }{
		{"", "container=executor"},
		{"veracity", "container=veracity"},
	} {
		urls, err := runExecInPod(t, nil, execInPodArgs{
			ClusterName: "test", Namespace: "default", PodName: "example",
			Command: "true", Container: tt.container,
			Timeout: 5 * time.Minute,
		})
		if err == nil {
			t.Fatal("expected the test server to reject the SPDY upgrade")
		}
		found := false
		for _, url := range urls {
			if strings.Contains(url, "/exec") && strings.Contains(url, tt.want) {
				found = true
			}
		}
		if !found {
			t.Fatalf("no exec request carried %q in %q", tt.want, urls)
		}
	}
}

func TestExecInPodRefusesBadEnvBeforeAnyExec(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"missing secret", map[string]string{"TOKEN": "{secret:MISSING}"}, "secret not authorized or loaded"},
		{"option like name", map[string]string{"-S": "x"}, "invalid environment variable name"},
		{"name with equals", map[string]string{"A=B": "x"}, "invalid environment variable name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			urls, err := runExecInPod(t, map[string]string{"OTHER": "value"}, execInPodArgs{
				ClusterName: "test", Namespace: "default", PodName: "example",
				Command: "true",
				Env:     tt.env,
				Timeout: 5 * time.Minute,
			})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
			if len(urls) > 0 {
				t.Fatal("a command with bad env reached the API server")
			}
		})
	}
}

func writeTestKubeconfig(t *testing.T, server string) string {
	t.Helper()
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
`, server)
	configPath := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(configPath, []byte(kubeConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	return configPath
}

func TestModuleTenantPodHandleResolvesTheCluster(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		clusters    []string
		wantCluster string
		wantError   string
	}{
		{"resolves the tenant's one cluster", []string{"alpha"}, "alpha", ""},
		{"refuses a two-cluster tenant", []string{"alpha", "beta"}, "", "exactly one kubernetes cluster; got 2"},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			suite := &testsuite.WorkflowTestSuite{}
			env := suite.NewTestWorkflowEnvironment()
			mod := &Module{config: &ModuleConfig{ClusterNames: tt.clusters}}

			type workflowResult struct {
				Cluster string
				Error   string
			}
			wf := func(ctx workflow.Context) (*workflowResult, error) {
				handle, err := mod.TenantPodHandle(ctx, "veracity", "veracity-home-0")
				if err != nil {
					return &workflowResult{Error: err.Error()}, nil
				}
				return &workflowResult{Cluster: handle.Cluster}, nil
			}
			env.RegisterWorkflow(wf)
			env.ExecuteWorkflow(wf)
			if !env.IsWorkflowCompleted() {
				t.Fatal("workflow did not complete")
			}
			var got workflowResult
			if err := env.GetWorkflowResult(&got); err != nil {
				t.Fatalf("GetWorkflowResult() error = %v", err)
			}
			if tt.wantError != "" {
				if !strings.Contains(got.Error, tt.wantError) {
					t.Fatalf("TenantPodHandle() error = %q, want containing %q", got.Error, tt.wantError)
				}
				return
			}
			if got.Error != "" {
				t.Fatalf("TenantPodHandle() error = %q", got.Error)
			}
			if got.Cluster != tt.wantCluster {
				t.Fatalf("TenantPodHandle() cluster = %q, want %q", got.Cluster, tt.wantCluster)
			}
		})
	}
}

func TestKillablePodScriptRecordsTheCommandPid(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "cmd.pid")
	// The payload prints its own pid; after the exec chain it must equal the recorded one.
	script := killablePodScript(pidFile, podShellCommand("echo $$", nil), map[string]string{"MARKER": "yes"})
	wrapper := killablePodWrapper()
	cmd := exec.Command(wrapper[0], wrapper[1:]...)
	cmd.Stdin = strings.NewReader(script)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("killable script failed: %v: %s", err, output)
	}
	recorded, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("pid file was not written: %v", err)
	}
	fields := strings.Fields(string(recorded))
	if len(fields) < 2 || (fields[0] != "pid" && fields[0] != "group") {
		t.Fatalf("record = %q, want a pid or group scope and a pid", recorded)
	}
	if got := strings.TrimSpace(string(output)); got != fields[1] {
		t.Fatalf("command pid = %s, recorded pid = %s", got, fields[1])
	}
	if _, err := exec.LookPath("setsid"); err == nil && fields[0] != "group" {
		t.Fatalf("record scope = %s, want group where setsid exists", fields[0])
	}
	if !strings.Contains(script, "export MARKER") {
		t.Fatalf("environment exports missing from script:\n%s", script)
	}
}

func TestKillPodCommandKillsTheRecordedProcess(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "cmd.pid")
	wrapper := killablePodWrapper()
	victim := exec.Command(wrapper[0], wrapper[1:]...)
	victim.Stdin = strings.NewReader(killablePodScript(pidFile, podShellCommand("sleep 30", nil), nil))
	if err := victim.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- victim.Wait() }()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(pidFile); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("pid file never appeared")
		}
		time.Sleep(10 * time.Millisecond)
	}

	kill := killPodCommand([]string{pidFile}, false, 10)
	if output, err := exec.Command(kill[0], kill[1:]...).CombinedOutput(); err != nil {
		t.Fatalf("kill command failed: %v: %s", err, output)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the command exited cleanly; the kill never landed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the command survived the kill")
	}
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Fatalf("pid file was not removed: %v", err)
	}

	group := strings.Join(killPodCommand([]string{pidFile}, false, 10), " ")
	spare := strings.Join(killPodCommand([]string{pidFile}, true, 10), " ")
	if !strings.Contains(group, `"-$pid"`) {
		t.Fatalf("group kill missing from %q", group)
	}
	if strings.Contains(spare, `"-$pid"`) {
		t.Fatalf("keep_descendants_alive still kills the group: %q", spare)
	}
	// Broadcast pids must never be signalled; a planted 1 would kill the whole container.
	if !strings.Contains(group, `''|*[!0-9]*|0|1`) {
		t.Fatalf("pid guard missing from %q", group)
	}
}

// procAvailable gates the /proc based exit observation to systems that have it.
var procAvailable = func() bool {
	_, err := os.Stat("/proc/self/stat")
	return err == nil
}()

// processGone treats an unreaped zombie as exited: an orphan stays a zombie when nothing reaps
// it, and a zombie still answers signal probes.
func processGone(pid int) bool {
	if procAvailable {
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			return true
		}
		rest := string(data)
		if i := strings.LastIndex(rest, ") "); i >= 0 {
			rest = rest[i+2:]
		}
		fields := strings.Fields(rest)
		return len(fields) > 0 && (fields[0] == "Z" || fields[0] == "X")
	}
	return syscall.Kill(pid, 0) != nil
}

// recordIdentity builds the start-time identity the launch script would record for pid, so
// tests can hand-write records that pass the kill's fail-closed identity guard.
func recordIdentity(t *testing.T, pid int) string {
	t.Helper()
	if procAvailable {
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			t.Fatal(err)
		}
		rest := string(data)
		if i := strings.LastIndex(rest, ") "); i >= 0 {
			rest = rest[i+2:]
		}
		return "proc:" + strings.Fields(rest)[19]
	}
	out, err := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		t.Fatal(err)
	}
	// Only trailing newlines are stripped, matching the shell's command substitution.
	return "ps:" + strings.TrimRight(string(out), "\n")
}

// startVictim runs script as its own process group leader and returns once pidFile exists.
// Scripts publish readiness files with a rename, so an existing file is always complete.
func startVictim(t *testing.T, script, pidFile string) (*exec.Cmd, chan error) {
	t.Helper()
	victim := exec.Command("/bin/sh", "-c", script)
	victim.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := victim.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-victim.Process.Pid, syscall.SIGKILL) })
	done := make(chan error, 1)
	go func() { done <- victim.Wait() }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(pidFile); err == nil {
			return victim, done
		}
		if time.Now().After(deadline) {
			t.Fatal("the victim never signalled readiness")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestKillPodCommandGroupScopeAndDescendants(t *testing.T) {
	for _, tt := range []struct {
		name          string
		keep          bool
		wantChildDead bool
	}{
		{"group kill takes the child", false, true},
		{"keep_descendants_alive spares the child", true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			pidFile := filepath.Join(dir, "cmd.pid")
			childFile := filepath.Join(dir, "child.pid")
			victim, done := startVictim(t, fmt.Sprintf(`sleep 30 & echo $! > %[1]s.tmp && mv %[1]s.tmp %[1]s; wait`, childFile), childFile)
			data, err := os.ReadFile(childFile)
			if err != nil {
				t.Fatal(err)
			}
			childPid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = syscall.Kill(childPid, syscall.SIGKILL) })
			// Setpgid above makes the victim a leader, so a group record is truthful.
			record := fmt.Sprintf("group %d %s\n", victim.Process.Pid, recordIdentity(t, victim.Process.Pid))
			if err := os.WriteFile(pidFile, []byte(record), 0o600); err != nil {
				t.Fatal(err)
			}
			kill := killPodCommand([]string{pidFile}, tt.keep, 10)
			if output, killErr := exec.Command(kill[0], kill[1:]...).CombinedOutput(); killErr != nil {
				t.Fatalf("kill command failed: %v: %s", killErr, output)
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the victim survived the kill")
			}
			if tt.wantChildDead {
				deadline := time.Now().Add(5 * time.Second)
				for !processGone(childPid) {
					if time.Now().After(deadline) {
						t.Fatal("the child survived the group kill")
					}
					time.Sleep(10 * time.Millisecond)
				}
			} else if processGone(childPid) {
				t.Fatal("the spared child is gone")
			}
		})
	}
}

func TestKillPodCommandEscalatesToSigkill(t *testing.T) {
	dir := t.TempDir()
	readyFile := filepath.Join(dir, "ready")
	victim, done := startVictim(t, fmt.Sprintf(`trap '' TERM; echo $$ > %[1]s.tmp && mv %[1]s.tmp %[1]s; sleep 30`, readyFile), readyFile)
	pidFile := filepath.Join(dir, "cmd.pid")
	record := fmt.Sprintf("pid %d %s\n", victim.Process.Pid, recordIdentity(t, victim.Process.Pid))
	if err := os.WriteFile(pidFile, []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	// A one second grace keeps the escalation observable without a production-length wait.
	kill := killPodCommand([]string{pidFile}, false, 1)
	if output, err := exec.Command(kill[0], kill[1:]...).CombinedOutput(); err != nil {
		t.Fatalf("kill command failed: %v: %s", err, output)
	}
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("the TERM-trapping victim survived the escalation")
	}
}

func TestKillPriorAttemptsSweepsEveryEarlierRecord(t *testing.T) {
	commands := make(chan []string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cmd := r.URL.Query()["command"]; len(cmd) > 0 {
			commands <- cmd
		}
		http.Error(w, "test stops before SPDY upgrade", http.StatusBadRequest)
	}))
	t.Cleanup(server.Close)
	activities := NewActivities(writeTestKubeconfig(t, server.URL))
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	sweep := func(ctx context.Context) error {
		restCfg, err := activities.restConfigForContext("test")
		if err != nil {
			return err
		}
		clientset, err := kubernetes.NewForConfig(restCfg)
		if err != nil {
			return err
		}
		info := activity.GetInfo(ctx)
		info.Attempt = 3
		activities.killPriorAttempts(ctx, restCfg, clientset, execInPodArgs{
			ClusterName: "test", Namespace: "default", PodName: "example", Container: "executor",
		}, info)
		return nil
	}
	env.RegisterActivity(sweep)
	if _, err := env.ExecuteActivity(sweep); err != nil {
		t.Fatal(err)
	}
	close(commands)
	var scripts []string
	for cmd := range commands {
		scripts = append(scripts, strings.Join(cmd, " "))
	}
	if len(scripts) != 1 {
		t.Fatalf("sweep sent %d kill execs, want every earlier attempt in one: %q", len(scripts), scripts)
	}
	for _, record := range []string{"-1.pid", "-2.pid"} {
		if !strings.Contains(scripts[0], record) {
			t.Fatalf("the sweep does not name %s:\n%s", record, scripts[0])
		}
	}
}

func TestKillPodCommandIgnoresTamperedRecords(t *testing.T) {
	dir := t.TempDir()
	readyFile := filepath.Join(dir, "ready")
	victim, _ := startVictim(t, fmt.Sprintf(`echo $$ > %[1]s.tmp && mv %[1]s.tmp %[1]s; sleep 30`, readyFile), readyFile)
	records := []string{
		"pid notanumber",
		"group -7",
		// No identity means no kill: the guard fails closed.
		fmt.Sprintf("pid %d", victim.Process.Pid),
		// A recycled pid has a different start time, so the record must not match.
		fmt.Sprintf("pid %d proc:1", victim.Process.Pid),
		fmt.Sprintf("pid %d ps:never", victim.Process.Pid),
	}
	for _, record := range records {
		pidFile := filepath.Join(dir, "cmd.pid")
		if err := os.WriteFile(pidFile, []byte(record), 0o600); err != nil {
			t.Fatal(err)
		}
		kill := killPodCommand([]string{pidFile}, false, 1)
		if output, err := exec.Command(kill[0], kill[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("kill with record %q failed: %v: %s", record, err, output)
		}
		if err := syscall.Kill(victim.Process.Pid, 0); err != nil {
			t.Fatalf("record %q killed the victim: %v", record, err)
		}
	}
}

func TestExecInPodTimeoutKillsTheCommand(t *testing.T) {
	commands := make(chan []string, 4)
	var execs atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The TTL-validation GET also lands here; only exec requests carry a command.
		if cmd := r.URL.Query()["command"]; len(cmd) > 0 {
			commands <- cmd
			if execs.Add(1) == 1 {
				// Hold the first exec past the client's 500ms user timeout. The SPDY
				// round trip ignores context cancellation, so the server must respond on
				// its own; waiting on r.Context() would deadlock the test.
				select {
				case <-r.Context().Done():
				case <-time.After(2 * time.Second):
				}
			}
		}
		http.Error(w, "test stops before SPDY upgrade", http.StatusBadRequest)
	}))
	t.Cleanup(server.Close)

	activities := NewActivities(writeTestKubeconfig(t, server.URL))
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(activities.execInPod)
	_, err := env.ExecuteActivity(activities.execInPod, execInPodArgs{
		ClusterName: "test", Namespace: "default", PodName: "example",
		Command: "sleep 600", Timeout: 500 * time.Millisecond,
	})
	if err == nil || !strings.Contains(err.Error(), "user timeout expired") {
		t.Fatalf("error = %v, want the user timeout", err)
	}

	var first, kill []string
	select {
	case first = <-commands:
	default:
		t.Fatal("the exec never reached the API server")
	}
	select {
	case kill = <-commands:
	default:
		t.Fatal("the timeout produced no kill exec")
	}
	if !reflect.DeepEqual(first, killablePodWrapper()) {
		t.Fatalf("killable exec command = %q, want the killable wrapper", first)
	}
	killScript := strings.Join(kill, " ")
	if !strings.Contains(killScript, "kill") || !strings.Contains(killScript, "/tmp/.maestro-exec-") {
		t.Fatalf("kill exec = %q, want a kill of the recorded pid", killScript)
	}
}

func TestCappedBufferStopsAtTheCapAndFlagsTheCut(t *testing.T) {
	var small cappedBuffer
	if _, err := small.Write([]byte("small")); err != nil {
		t.Fatal(err)
	}
	if small.buf.String() != "small" || small.truncated {
		t.Fatalf("small write = %q, truncated = %v", small.buf.String(), small.truncated)
	}

	var big cappedBuffer
	for written := 0; written <= defaultMaxLogBytes; written += 64 * 1024 {
		if _, err := big.Write(bytes.Repeat([]byte("x"), 64*1024)); err != nil {
			t.Fatal(err)
		}
	}
	if big.buf.Len() != defaultMaxLogBytes || !big.truncated {
		t.Fatalf("capped length = %d, truncated = %v", big.buf.Len(), big.truncated)
	}
}

func TestKillablePodScriptRefusesAfterAKill(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "cmd.pid")
	// The kill writes this tombstone before the record exists, so a late-starting launch
	// must refuse rather than run unsupervised.
	if err := os.WriteFile(pidFile+".cancel", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	wrapper := killablePodWrapper()
	cmd := exec.Command(wrapper[0], wrapper[1:]...)
	cmd.Stdin = strings.NewReader(killablePodScript(pidFile, podShellCommand("echo ran", nil), nil))
	output, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 143 {
		t.Fatalf("err = %v, want exit 143", err)
	}
	if strings.Contains(string(output), "ran") {
		t.Fatalf("the command ran past the tombstone: %s", output)
	}
}
