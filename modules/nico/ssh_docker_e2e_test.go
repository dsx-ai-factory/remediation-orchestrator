// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	temporalworker "go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"golang.org/x/crypto/ssh"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/sshdockersim"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/agentrelay/callhome"
	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/sdk/agentrelay/callhome/v1"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// These tests drive the real SSHBashActivity and CancelSSHBashActivity against
// a real sshd in a Linux container, authenticating with Vault-style user
// certificates via TrustedUserCAKeys. The Agent hop is a direct TCP dial, the
// same substitution modules/ssh's container tests make for Teleport: the
// tunnel transport has its own tests in sdk/agentrelay/callhome.

// containerDialingDispatcher opens a fresh TCP connection to the container per
// OpenTunnel call, the way a healthy Agent serves each dial.
type containerDialingDispatcher struct {
	addr string
}

func (d *containerDialingDispatcher) REST(context.Context, callhome.SessionKey, *callhomev1.RestRequest) (*callhomev1.RestResponse, error) {
	return nil, errors.New("not served in this test")
}

func (d *containerDialingDispatcher) GRPC(context.Context, callhome.SessionKey, *callhomev1.GrpcRequest) (*callhomev1.GrpcResponse, error) {
	return nil, errors.New("not served in this test")
}

func (d *containerDialingDispatcher) OpenTunnel(ctx context.Context, _ callhome.SessionKey, _ string) (net.Conn, error) {
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("Agent tunnel requires a finite session deadline")
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp", d.addr)
}

// sshDockerHarness holds one container-backed module wiring plus a direct SSH
// client to the same container, so node-side assertions run over plain SSH
// rather than a second workflow (a TestWorkflowEnvironment runs one workflow).
type sshDockerHarness struct {
	module      *Module
	probeClient *ssh.Client
}

// newContainerActivities starts a certificate-trusting sshd container and
// returns real activities wired to dial it plus a direct client for probing
// node state. Skips when Docker is unavailable, as the ssh module's container
// suites do.
func newContainerActivities(t *testing.T) (*activities, *ssh.Client) {
	t.Helper()
	signerSource := newSigningCAKeySource(t)
	caLine := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signerSource.caSigner.PublicKey())))

	sim, err := sshdockersim.NewSSHDockerSimulator(
		sshdockersim.WithUsername(defaultSSHUsername),
		sshdockersim.WithContainers("node"),
		// The screening image trusts Maestro's Vault user CA; install the test
		// CA the same way so certificate auth is what the handshake exercises.
		sshdockersim.WithInitScript(fmt.Sprintf(`
printf '%%s\n' '%s' > /etc/ssh/maestro_user_ca.pub
chmod 644 /etc/ssh/maestro_user_ca.pub
echo 'TrustedUserCAKeys /etc/ssh/maestro_user_ca.pub' >> /etc/ssh/sshd_config
`, caLine)),
	)
	if err != nil {
		t.Fatalf("create SSH simulator: %v", err)
	}
	if startErr := sim.Start(t); startErr != nil {
		// Only a missing or unreachable Docker daemon is an environment gap to
		// skip over. Every other startup failure (image load, key setup,
		// container config) is a real break and must fail CI.
		if isDockerUnavailable(startErr) {
			t.Skipf("Docker daemon unavailable: %v", startErr)
		}
		t.Fatalf("start SSH simulator: %v", startErr)
	}

	acts := &activities{
		halls:              []dataHallEntry{{cluster: "dh-agent", siteID: "site-agent", agentCallHome: true}},
		callHomeDispatcher: &containerDialingDispatcher{addr: sim.GetContainerAddress("node")},
		sshSigner:          signerSource,
		sshConfig: &SSHConfig{
			ConnectTimeout:               10 * time.Second,
			CommandRetryWait:             100 * time.Millisecond,
			ExecutionManagementDirectory: "/tmp/maestro-nico-e2e",
		},
	}

	certSigner, err := signerSource.IssueCertificateSigner(context.Background(), defaultSSHUsername)
	if err != nil {
		t.Fatalf("sign probe certificate: %v", err)
	}
	probeClient, err := ssh.Dial("tcp", sim.GetContainerAddress("node"), &ssh.ClientConfig{
		User:            defaultSSHUsername,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(certSigner)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         10 * time.Second,
	})
	if err != nil {
		t.Fatalf("dial probe client: %v", err)
	}
	t.Cleanup(func() { probeClient.Close() })
	return acts, probeClient
}

// isDockerUnavailable reports whether a simulator startup error is only the
// Docker daemon being absent, the one gap worth skipping over rather than
// failing. Every other startup failure is a real break.
func isDockerUnavailable(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "cannot connect to the docker daemon") ||
		strings.Contains(msg, "docker daemon") ||
		strings.Contains(msg, "is the docker daemon running")
}

// runProbeSession runs one command over the direct SSH client and returns its
// trimmed output. Safe to call off the test goroutine, since it never touches
// *testing.T.
func runProbeSession(client *ssh.Client, script string) (string, error) {
	session, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer session.Close()
	out, err := session.Output(script)
	return strings.TrimSpace(string(out)), err
}

// runProbe reads node-side state over the direct SSH client, since the
// processes under test live in the container, not the test process.
func runProbe(t *testing.T, client *ssh.Client, script string) string {
	t.Helper()
	out, err := runProbeSession(client, script)
	if err != nil {
		t.Fatalf("probe command error = %v", err)
	}
	return out
}

func newSSHDockerHarness(t *testing.T, environment *testsuite.TestWorkflowEnvironment) *sshDockerHarness {
	t.Helper()
	acts, probeClient := newContainerActivities(t)

	// Real activities poll the node for seconds at a time; the default test
	// timeout is tuned for mocked instant activities.
	environment.SetTestTimeout(5 * time.Minute)
	environment.SetWorkerOptions(temporalworker.Options{
		BackgroundActivityContext: tenantcontext.WithTenantUUIDInContext(context.Background(), uuid.NewString()),
	})
	environment.RegisterActivityWithOptions(acts.SSHBashActivity, activity.RegisterOptions{Name: "nico/ssh_bash"})
	environment.RegisterActivityWithOptions(acts.CancelSSHBashActivity, activity.RegisterOptions{Name: "nico/cancel_ssh_bash"})

	sshBashTimeout := temporalutil.Timeout{StartToClose: 60 * time.Hour, ScheduleToClose: 72 * time.Hour, HeartbeatTimeout: 3 * time.Minute}
	module := &Module{
		sshBashActFn: temporalutil.NewExecuteActivityFunc(
			"nico", "ssh_bash", acts.SSHBashActivity, sshBashTimeout,
			temporalutil.WithActivityRetryPolicy(&temporal.RetryPolicy{
				InitialInterval: time.Second,
				MaximumInterval: time.Second,
				NonRetryableErrorTypes: []string{
					nicoSSHConfigErrorType, nicoSSHVaultErrorType,
					nicoSSHCommandFailedErrorType, nicoSSHUserTimeoutErrorType,
					nicoSSHSecretNotFoundErrorType, nicoSSHNodeUnreachableErrorType,
				},
			}),
		),
		cancelSSHBashActFn: temporalutil.NewExecuteActivityFunc(
			"nico", "cancel_ssh_bash", acts.CancelSSHBashActivity,
			temporalutil.Timeout{StartToClose: 90 * time.Second, ScheduleToClose: 3 * time.Minute},
		),
	}
	return &sshDockerHarness{module: module, probeClient: probeClient}
}

func (h *sshDockerHarness) run(environment *testsuite.TestWorkflowEnvironment, args SSHBashArgs) (*SSHBashResult, error) {
	var result *SSHBashResult
	environment.ExecuteWorkflow(func(ctx workflow.Context) error {
		var err error
		result, err = h.module.executeSSHBash(ctx, args)
		return err
	})
	return result, environment.GetWorkflowError()
}

func (h *sshDockerHarness) probe(t *testing.T, script string) string {
	t.Helper()
	return runProbe(t, h.probeClient, script)
}

// waitForDeathScript polls a recorded pid in the container until it exits,
// printing dead or alive.
func waitForDeathScript(pidFile string) string {
	return fmt.Sprintf(`
pid=$(cat %s)
for _ in $(seq 1 50); do
	if ! kill -0 "$pid" 2>/dev/null; then echo dead; exit 0; fi
	sleep 0.1
done
echo alive`, pidFile)
}

func TestSSHBashDockerRunsScriptWithCertificateAuth(t *testing.T) {
	environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	harness := newSSHDockerHarness(t, environment)

	result, err := harness.run(environment, SSHBashArgs{
		DataHall: "dh-agent",
		Host:     "node",
		Script:   `printf "value=%s" "$GREETING"; printf "to stderr" >&2; exit 7`,
		Env:      map[string]string{"GREETING": "hello"},
	})
	if err != nil {
		t.Fatalf("workflow error = %v", err)
	}
	if result.ExitCode != 7 {
		t.Errorf("exit code = %d, want 7 (a non-zero exit is data, not an error)", result.ExitCode)
	}
	if result.Stdout != "value=hello" {
		t.Errorf("stdout = %q, want the exported env visible to the script", result.Stdout)
	}
	if !strings.Contains(result.Stderr, "to stderr") {
		t.Errorf("stderr = %q, want the script's stderr captured", result.Stderr)
	}
	if result.Artifacts == nil || result.Artifacts.ExitCodePath == "" {
		t.Errorf("artifacts = %+v, want node-local paths populated", result.Artifacts)
	}
}

func TestSSHBashDockerReattachesToRunningCommand(t *testing.T) {
	environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	harness := newSSHDockerHarness(t, environment)

	// The command blocks on a sentinel the test releases, not on wall-clock, so
	// completion never races the mock clock. The release is driven by a real
	// event, not a timer: when the second activity attempt starts, attempt one
	// has already returned still-running, so releasing now guarantees the
	// command finishes under a reattach rather than under its first launch.
	var releaseOnce sync.Once
	releaseErr := make(chan error, 1)
	environment.SetOnActivityHeartbeatListener(func(info *activity.Info, _ converter.EncodedValues) {
		if info.ActivityType.Name == "nico/ssh_bash" && info.Attempt >= 2 {
			// Off the heartbeat goroutine so the blocking SSH touch does not
			// stall the test environment's dispatch. Any failure goes back to
			// the test goroutine so it fails with the cause instead of hanging.
			releaseOnce.Do(func() {
				go func() {
					_, err := runProbeSession(harness.probeClient, "touch /tmp/reattach-go")
					releaseErr <- err
				}()
			})
		}
	})

	result, err := harness.run(environment, SSHBashArgs{
		DataHall: "dh-agent",
		Host:     "node",
		Script:   `echo launched >> /tmp/reattach-count; while [ ! -f /tmp/reattach-go ]; do sleep 0.1; done; printf done`,
	})
	if err != nil {
		t.Fatalf("workflow error = %v", err)
	}
	// The workflow only completes once the command saw the sentinel, so the
	// release goroutine has run; surface any failure it hit touching the file.
	if releaseFailure := <-releaseErr; releaseFailure != nil {
		t.Fatalf("release the reattach sentinel: %v", releaseFailure)
	}
	if result.ExitCode != 0 || result.Stdout != "done" {
		t.Fatalf("result = %+v, want the completed command's output after reattach", result)
	}
	if got := harness.probe(t, "wc -l < /tmp/reattach-count"); got != "1" {
		t.Errorf("command launched %s times, want exactly 1 (a retry must reattach)", got)
	}
}

func TestSSHBashDockerUserTimeoutKillsProcessGroup(t *testing.T) {
	environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	harness := newSSHDockerHarness(t, environment)

	// Attempt 1 launches and outlives its poll; attempt 2 sees the expired user
	// timeout, probes for completion, kills the whole process group, and fails
	// permanently. The background child must die with the group.
	_, err := harness.run(environment, SSHBashArgs{
		DataHall: "dh-agent",
		Host:     "node",
		Script:   `sleep 600 & echo $! > /tmp/group-child; sleep 600`,
		Timeout:  time.Second,
	})
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || appErr.Type() != nicoSSHUserTimeoutErrorType {
		t.Fatalf("workflow error = %v, want %s", err, nicoSSHUserTimeoutErrorType)
	}
	if got := harness.probe(t, waitForDeathScript("/tmp/group-child")); got != "dead" {
		t.Errorf("background child = %s, want dead with its process group", got)
	}
}

func TestSSHBashDockerUserTimeoutKeepsDescendantsAlive(t *testing.T) {
	environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	harness := newSSHDockerHarness(t, environment)

	// With keep_descendants_alive the kill signals only the session leader, so
	// the background child must survive the timeout.
	_, err := harness.run(environment, SSHBashArgs{
		DataHall:             "dh-agent",
		Host:                 "node",
		Script:               `sleep 600 & echo $! > /tmp/kept-child; sleep 600`,
		Timeout:              time.Second,
		KeepDescendantsAlive: true,
	})
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || appErr.Type() != nicoSSHUserTimeoutErrorType {
		t.Fatalf("workflow error = %v, want %s", err, nicoSSHUserTimeoutErrorType)
	}
	if got := harness.probe(t, `kill -0 "$(cat /tmp/kept-child)" 2>/dev/null && echo alive || echo dead`); got != "alive" {
		t.Errorf("descendant = %s, want alive despite the timeout", got)
	}
	// The leader is gone, so the survivor must be reaped by hand.
	harness.probe(t, `kill -9 "$(cat /tmp/kept-child)" 2>/dev/null; echo done`)
}

func TestSSHBashDockerCancellationTerminatesRemoteProcess(t *testing.T) {
	environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	harness := newSSHDockerHarness(t, environment)

	environment.RegisterDelayedCallback(environment.CancelWorkflow, 2*time.Second)
	_, err := harness.run(environment, SSHBashArgs{
		DataHall: "dh-agent",
		Host:     "node",
		Script:   `echo $$ > /tmp/cancel-target; sleep 600`,
	})
	if err == nil || !temporal.IsCanceledError(err) {
		t.Fatalf("workflow error = %v, want cancellation", err)
	}

	// The real CancelSSHBashActivity recomputed the same management directory
	// from the execution handle and ran the termination script over a fresh
	// tunnel. If the launch had not happened yet, the tombstone prevents it,
	// so either way nothing may be left running.
	script := `
if [ ! -f /tmp/cancel-target ]; then echo dead; exit 0; fi
` + waitForDeathScript("/tmp/cancel-target")
	if got := harness.probe(t, script); got != "dead" {
		t.Errorf("canceled command = %s, want dead after cleanup", got)
	}
}
