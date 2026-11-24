// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package enroot

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

type attemptScriptFixture struct {
	args             map[string]string
	script           string
	binDirectory     string
	capturePath      string
	credentialsPath  string
	markerPath       string
	stdinCapturePath string
}

const passthroughTimeoutScript = `#!/bin/bash
set -euo pipefail
while [[ $# -gt 0 ]]; do
	case "$1" in
	--signal=*|--kill-after=*) shift ;;
	*s) shift; break ;;
	*) break ;;
	esac
done
exec "$@"
`

const recordingSudoScript = `#!/bin/bash
set -euo pipefail
{
	printf 'SUDO'
	for argument in "$@"; do printf '\t%s' "$argument"; done
	printf '\n'
} >>"$FAKE_ENROOT_CAPTURE"
preserved_environment=()
while [[ "${1:-}" == --* ]]; do
	if [[ "$1" == --preserve-env=* ]]; then
		IFS=, read -r -a preserved_names <<< "${1#--preserve-env=}"
		for name in "${preserved_names[@]}"; do
			preserved_environment+=("$name=${!name}")
		done
	fi
	shift
done
command="${1:?}"
shift
if [[ "$command" == "enroot" && "${1:-}" == "remove" ]]; then
	if [[ -n "${MAESTRO_CONTAINER_REGISTRY_USER+x}" ||
		-n "${MAESTRO_CONTAINER_REGISTRY_PASSWORD+x}" ||
		-n "${ENROOT_CONFIG_PATH+x}" ]]; then
		printf 'SENSITIVE_ENV\n' >>"$FAKE_ENROOT_CAPTURE"
		exit 75
	fi
fi
if [[ "$command" == "dd" ]]; then
	for argument in "$@"; do
		case "$argument" in
		if=*) chmod u+r "${argument#if=}" ;;
		esac
	done
fi
exec env -i \
	${preserved_environment[@]+"${preserved_environment[@]}"} \
	PATH="$PATH" \
	ENROOT_ALLOW_SUPERUSER="${ENROOT_ALLOW_SUPERUSER:-}" \
	FAKE_CREDENTIALS_PATH="${FAKE_CREDENTIALS_PATH:-}" \
	FAKE_ENROOT_CAPTURE="$FAKE_ENROOT_CAPTURE" \
	FAKE_ENROOT_STDIN_CAPTURE="${FAKE_ENROOT_STDIN_CAPTURE:-}" \
	FAKE_REQUIRE_SUPERUSER="${FAKE_REQUIRE_SUPERUSER:-}" \
	FAKE_ROOT_OUTPUT_LOCKED="${FAKE_ROOT_OUTPUT_LOCKED:-}" \
	"$command" "$@"
`

func writeTestExecutable(t *testing.T, directory, name, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(directory, name), []byte(contents), 0o700); err != nil {
		t.Fatal(err)
	}
}

func newAttemptScriptFixture(t *testing.T) attemptScriptFixture {
	t.Helper()
	root := t.TempDir()
	binDirectory := newFakeBinDirectory(t, nil)
	writeTestExecutable(t, binDirectory, "dd", `#!/bin/bash
set -euo pipefail
input=""
for argument in "$@"; do
	case "$argument" in
		if=*) input="${argument#if=}" ;;
		count=1048577|iflag=nofollow,count_bytes|status=none) ;;
		*) exit 64 ;;
	esac
done
[[ -n "$input" && ! -L "$input" ]] || exit 1
exec /usr/bin/head -c 1048577 "$input"
`)
	writeTestExecutable(t, binDirectory, "mv", `#!/bin/bash
set -euo pipefail
if [[ "${1:-}" == "-T" ]]; then
	shift
	[[ "${1:-}" == "--" ]] && shift
fi
exec /bin/mv "$@"
`)
	writeTestExecutable(t, binDirectory, "enroot", `#!/bin/bash
set -euo pipefail
{
	printf 'CALL'
	for argument in "$@"; do printf '\t%s' "$argument"; done
	printf '\n'
} >>"$FAKE_ENROOT_CAPTURE"
if [[ -n "${FAKE_ENROOT_STDIN_CAPTURE:-}" ]]; then
	cat >>"$FAKE_ENROOT_STDIN_CAPTURE"
fi
case "${1:-}" in
	remove)
		[[ -z "${MAESTRO_CONTAINER_REGISTRY_USER+x}" ]]
		[[ -z "${MAESTRO_CONTAINER_REGISTRY_PASSWORD+x}" ]]
		[[ -z "${ENROOT_CONFIG_PATH+x}" ]]
		exit 0
		;;
	import)
		printf 'IMPORT_ENV\t%s\t%s\t%s\n' \
			"${ENROOT_CONNECT_TIMEOUT:-}" \
			"${ENROOT_TRANSFER_RETRIES:-}" \
			"${ENROOT_TRANSFER_TIMEOUT:-}" >>"$FAKE_ENROOT_CAPTURE"
		credentials_path="${ENROOT_CONFIG_PATH:-}/.credentials"
		[[ -f "$credentials_path" ]] || exit 65
		[[ "$(<"$credentials_path")" == "machine registry.example login test-user password test-password" ]] || exit 66
		printf 'squash' >"$3"
		;;
	create)
		if [[ -n "${FAKE_REQUIRE_SUPERUSER:-}" ]]; then
			[[ "${ENROOT_ALLOW_SUPERUSER:-}" == "y" ]]
		fi
		[[ -z "${MAESTRO_CONTAINER_REGISTRY_USER+x}" ]]
		[[ -z "${MAESTRO_CONTAINER_REGISTRY_PASSWORD+x}" ]]
		[[ -z "${ENROOT_CONFIG_PATH+x}" ]]
		[[ ! -e "$FAKE_CREDENTIALS_PATH" ]]
		printf 'credentials-cleared\n' >>"$FAKE_ENROOT_CAPTURE"
		;;
	start)
		logs=""
		for argument in "$@"; do
			if [[ "$argument" == *:/logs ]]; then logs="${argument%:/logs}"; fi
		done
		if [[ -n "${FAKE_RESULT_SYMLINK_TARGET:-}" ]]; then
			ln -s "$FAKE_RESULT_SYMLINK_TARGET" "$logs/results.json"
		else
			printf '{"result":"PASS","category":"caller","message":"ok"}' >"$logs/results.json"
			if [[ -n "${FAKE_ROOT_OUTPUT_LOCKED:-}" ]]; then
				chmod 000 "$logs/results.json"
			fi
		fi
		;;
	*) exit 64 ;;
esac
`)

	module := &Module{imageImportTimeout: time.Minute, importRetryAllowance: time.Minute}
	request := validRunRequest()
	markerPath := filepath.Join(root, "should-not-run")
	literalMarker := "$(touch " + markerPath + ")"
	request.Command = []string{"/bin/check", "literal argument", literalMarker}
	request.Environment = map[string]string{"VALUE": literalMarker + "\ntrailing newline\n"}
	request.Mounts = []Mount{{Source: "/host/data", Target: "/container/data", ReadOnly: true}}
	request.RegistryCredentials = &RegistryCredentials{
		Username: SecretReference{Placeholder: "{secret:USERNAME}"},
		Password: SecretReference{Placeholder: "{secret:PASSWORD}"},
	}
	paths := runPaths{
		containerName: "maestro-0123456789abcdef",
		logDirectory:  filepath.Join(root, "run-0123456789abcdef", "logs"),
		squashPath:    filepath.Join(root, "run-0123456789abcdef", "image.sqsh"),
	}
	commandArgs, err := module.attemptCommandArgs(request, paths, 1, attemptPlan{protocolVersion: attemptTimeoutProtocolVersion, timeoutPolicy: attemptTimeoutPolicy{
		ImageImportTimeout:   module.imageImportTimeout,
		ImportRetryAllowance: module.importRetryAllowance,
	}})
	if err != nil {
		t.Fatalf("attemptCommandArgs() error = %v", err)
	}
	commandArgs.Environment["MAESTRO_CONTAINER_REGISTRY_USER"] = "test-user"
	commandArgs.Environment["MAESTRO_CONTAINER_REGISTRY_PASSWORD"] = "test-password"
	return attemptScriptFixture{
		args:             commandArgs.Environment,
		script:           commandArgs.Command,
		binDirectory:     binDirectory,
		capturePath:      filepath.Join(root, "enroot-calls"),
		credentialsPath:  filepath.Join(filepath.Dir(paths.squashPath), ".maestro-enroot", ".credentials"),
		markerPath:       markerPath,
		stdinCapturePath: filepath.Join(root, "enroot-stdin"),
	}
}

func (f attemptScriptFixture) run(t *testing.T, overrides map[string]string) string {
	t.Helper()
	return f.runWithStdin(t, overrides, "")
}

func (f attemptScriptFixture) runWithStdin(t *testing.T, overrides map[string]string, stdin string) string {
	t.Helper()
	command := f.command(t, overrides, stdin)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("attempt script error = %v\n%s", err, output)
	}
	return string(output)
}

func (f attemptScriptFixture) command(t *testing.T, overrides map[string]string, stdin string) *exec.Cmd {
	t.Helper()
	environment := make(map[string]string, len(f.args)+len(overrides))
	for name, value := range f.args {
		environment[name] = value
	}
	for name, value := range overrides {
		environment[name] = value
	}
	cmd := runCommandArgs(t, f.binDirectory, command.ExecuteCommandArgs{Command: f.script, Environment: environment},
		"FAKE_ENROOT_CAPTURE="+f.capturePath, "FAKE_CREDENTIALS_PATH="+f.credentialsPath, "FAKE_ENROOT_STDIN_CAPTURE="+f.stdinCapturePath)
	cmd.Stdin = strings.NewReader(stdin)
	return cmd
}

func newFakeBinDirectory(t *testing.T, fakes map[string]string) string {
	t.Helper()
	directory := filepath.Join(t.TempDir(), "bin")
	if err := os.Mkdir(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	defaults := map[string]string{"timeout": passthroughTimeoutScript, "sudo": recordingSudoScript, "mountpoint": "#!/bin/bash\nexit 1\n"}
	for name, contents := range defaults {
		writeTestExecutable(t, directory, name, contents)
	}
	for name, contents := range fakes {
		writeTestExecutable(t, directory, name, contents)
	}
	writeMountTableFixture(t, directory, ordinaryMountTable, 0)
	return directory
}

func runCommandArgs(t *testing.T, binDirectory string, args command.ExecuteCommandArgs, extraEnv ...string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, "bash", "-c", args.Command)
	cmd.Env = append(os.Environ(), "PATH="+binDirectory+":"+os.Getenv("PATH"))
	cmd.Env = append(cmd.Env, extraEnv...)
	for name, value := range args.Environment {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	return cmd
}

func fixtureText(t *testing.T, path string) string {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(contents)
}

func TestAttemptScriptDoesNotExposeScriptStdinToEnroot(t *testing.T) {
	fixture := newAttemptScriptFixture(t)
	output := fixture.runWithStdin(t, nil, "encoded registry credential\nremaining script bytes\n")
	if _, err := parseAttemptOutput(output); err != nil {
		t.Fatalf("parseAttemptOutput() error = %v\n%s", err, output)
	}
	captured := fixtureText(t, fixture.stdinCapturePath)
	if len(captured) != 0 {
		t.Fatalf("enroot inherited script stdin: %q", captured)
	}
}

func TestAttemptScriptMakesItsBackoffTheOnlyImportRetryOwner(t *testing.T) {
	fixture := newAttemptScriptFixture(t)
	fixture.run(t, map[string]string{"MAESTRO_IMPORT_TIMEOUT_SECONDS": "37"})
	captured := fixtureText(t, fixture.capturePath)
	if !strings.Contains(string(captured), "IMPORT_ENV\t30\t0\t37\n") {
		t.Fatalf("enroot import environment = %q, want explicit connect, retry, and transfer controls", captured)
	}
}

func TestAttemptScriptCapsPhaseBudgetsAndReportsTimeout(t *testing.T) {
	phases := []string{"import", "create", "start"}
	for index, phase := range phases {
		t.Run(phase, func(t *testing.T) {
			fixture := newAttemptScriptFixture(t)
			writeTestExecutable(t, fixture.binDirectory, "timeout", `#!/bin/bash
set -euo pipefail
kill_after=""
duration=""
while [[ $# -gt 0 ]]; do
	case "$1" in
	--signal=*) shift ;;
	--kill-after=*) kill_after="${1#*=}"; shift ;;
	*s) duration="$1"; shift; break ;;
	*) exit 64 ;;
	esac
done
if [[ "${1:-}" == enroot ]]; then
	phase="${2:?}"
	printf '%s %s %s\n' "$phase" "$duration" "$kill_after" >>"$FAKE_TIMEOUT_CAPTURE"
	if [[ "$phase" == "$FAKE_TIMEOUT_PHASE" ]]; then exit 124; fi
fi
exec "$@"
`)
			output := fixture.run(t, map[string]string{
				"MAESTRO_CONTAINER_ATTEMPT_TIMEOUT_SECONDS": "25",
				"FAKE_TIMEOUT_CAPTURE":                      fixture.capturePath + ".timeouts",
				"FAKE_TIMEOUT_PHASE":                        phase,
			})
			if want := statusPrefix + phase + ":timeout:124\n"; output != want {
				t.Fatalf("status = %q, want %q", output, want)
			}
			calls := strings.Split(strings.TrimSpace(fixtureText(t, fixture.capturePath+".timeouts")), "\n")
			if len(calls) != index+1 {
				t.Fatalf("phase calls = %q, want execution to stop at %s", calls, phase)
			}
			for i, call := range calls {
				fields := strings.Fields(call)
				if len(fields) != 3 || fields[0] != phases[i] {
					t.Fatalf("phase call = %q, want ordered phase and timeout budgets", call)
				}
				duration, err := time.ParseDuration(fields[1])
				if err != nil || duration <= 0 || duration > 15*time.Second {
					t.Errorf("%s timeout = %q, want positive budget capped at 25s minus 10s termination grace", fields[0], fields[1])
				}
				grace, err := time.ParseDuration(fields[2])
				if err != nil || grace <= 0 || duration+grace > 25*time.Second {
					t.Errorf("%s timeout/grace = %q/%q, want positive grace inside shared 25s budget", fields[0], fields[1], fields[2])
				}
			}
			status, err := parseAttemptOutput(output)
			if err != nil {
				t.Fatal(err)
			}
			result := classifyAttempt(status)
			if result.Result != ResultFail || result.Source != ResultSourceRuntime || result.Category != CategoryTimeout || !result.Retryable || result.ExitCode != 124 {
				t.Fatalf("phase timeout = %#v, want retryable runtime timeout", result)
			}
		})
	}
}

func TestAttemptScriptPreservesLiteralInputsAndClearsCredentials(t *testing.T) {
	fixture := newAttemptScriptFixture(t)
	output := fixture.run(t, nil)
	status, err := parseAttemptOutput(output)
	if err != nil {
		t.Fatalf("parseAttemptOutput() error = %v\n%s", err, output)
	}
	result := classifyAttempt(status)
	if result.Result != ResultPass || result.Category != "caller" {
		t.Fatalf("classifyAttempt() = %#v", result)
	}
	capture := fixtureText(t, fixture.capturePath)
	captured := string(capture)
	if strings.Contains(captured, "SUDO\t") {
		t.Fatalf("default lifecycle unexpectedly used sudo: %q", captured)
	}
	if !strings.Contains(captured, "credentials-cleared") || !strings.Contains(captured, "literal argument") || !strings.Contains(captured, "$(touch "+fixture.markerPath+")") {
		t.Fatalf("enroot calls = %q", captured)
	}
	if _, err := os.Stat(fixture.credentialsPath); !os.IsNotExist(err) {
		t.Fatalf("registry credentials remain after import: %v", err)
	}
	if _, err := os.Stat(fixture.markerPath); !os.IsNotExist(err) {
		t.Fatalf("literal command substitution was executed: %v", err)
	}
}

func TestAttemptScriptRunsPrivilegedLifecycleThroughSudo(t *testing.T) {
	fixture := newAttemptScriptFixture(t)
	output := fixture.run(t, map[string]string{
		"FAKE_REQUIRE_SUPERUSER":        "1",
		"MAESTRO_CONTAINER_RUN_AS_ROOT": "true",
	})
	status, err := parseAttemptOutput(output)
	if err != nil {
		t.Fatalf("parseAttemptOutput() error = %v\n%s", err, output)
	}
	if result := classifyAttempt(status); result.Result != ResultPass {
		t.Fatalf("classifyAttempt() = %#v", result)
	}
	capture := fixtureText(t, fixture.capturePath)
	captured := string(capture)
	for _, command := range []string{"remove", "create", "start"} {
		if !strings.Contains(captured, "SUDO\t--non-interactive\t--preserve-env=ENROOT_ALLOW_SUPERUSER\tenroot\t"+command) {
			t.Fatalf("privileged %s call missing from %q", command, captured)
		}
	}
	if strings.Count(captured, "CALL\tremove") != 2 {
		t.Fatalf("privileged cleanup did not reach Enroot twice: %q", captured)
	}
	if strings.Contains(captured, "SENSITIVE_ENV") {
		t.Fatalf("privileged cleanup received registry environment: %q", captured)
	}
	if strings.Contains(captured, "SUDO\t--non-interactive\t--preserve-env=ENROOT_ALLOW_SUPERUSER\tenroot\timport") {
		t.Fatalf("image import unexpectedly used sudo: %q", captured)
	}
}

func TestAttemptScriptReadsRootOwnedResultSafely(t *testing.T) {
	fixture := newAttemptScriptFixture(t)
	output := fixture.run(t, map[string]string{
		"FAKE_ROOT_OUTPUT_LOCKED":       "1",
		"MAESTRO_CONTAINER_RUN_AS_ROOT": "true",
	})
	status, err := parseAttemptOutput(output)
	if err != nil {
		t.Fatalf("parseAttemptOutput() error = %v\n%s", err, output)
	}
	if result := classifyAttempt(status); result.Result != ResultPass || result.Category != "caller" {
		t.Fatalf("classifyAttempt() = %#v", result)
	}
	capture := fixtureText(t, fixture.capturePath)
	if !strings.Contains(string(capture), "SUDO\t--non-interactive\tdd\tiflag=nofollow,count_bytes") {
		t.Fatalf("root result was not read through the bounded privileged reader: %q", capture)
	}
}

func TestAttemptScriptDoesNotFollowResultSymlink(t *testing.T) {
	fixture := newAttemptScriptFixture(t)
	target := filepath.Join(t.TempDir(), "host-result.json")
	if err := os.WriteFile(target, []byte(`{"result":"PASS","message":"host secret"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	output := fixture.run(t, map[string]string{"FAKE_RESULT_SYMLINK_TARGET": target})
	if strings.Contains(output, "host secret") {
		t.Fatalf("attempt script followed a container-owned result symlink: %q", output)
	}
	status, err := parseAttemptOutput(output)
	if err != nil {
		t.Fatalf("parseAttemptOutput() error = %v", err)
	}
	result := classifyAttempt(status)
	if result.Result != ResultFail || result.Category != CategoryResult {
		t.Fatalf("classifyAttempt() = %#v, want fail-closed result error", result)
	}
}

func TestCleanupScriptRemovesKnownAttemptContainersAndOwnedRunDirectory(t *testing.T) {
	root := t.TempDir()
	binDirectory := newFakeBinDirectory(t, nil)
	writeTestExecutable(t, binDirectory, "enroot", `#!/bin/bash
set -euo pipefail
printf '%s\n' "$*" >>"$FAKE_ENROOT_CAPTURE"
`)
	writeMountTableFixture(t, binDirectory, ordinaryMountTable, 0)
	writeTestExecutable(t, binDirectory, "rm", `#!/bin/bash
set -euo pipefail
arguments=()
for argument in "$@"; do
	case "$argument" in
	--one-file-system|--) ;;
	*) arguments+=("$argument") ;;
	esac
done
exec /bin/rm "${arguments[@]}"
`)

	runDirectory := filepath.Join(root, "run-0123456789abcdef")
	if err := os.MkdirAll(filepath.Join(runDirectory, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDirectory, "image.sqsh"), []byte("squash"), 0o600); err != nil {
		t.Fatal(err)
	}
	lockedDirectory := filepath.Join(runDirectory, "logs", "attempt-1", "container", "locked")
	if err := os.MkdirAll(lockedDirectory, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lockedDirectory, "root.log"), []byte("root output"), 0o000); err != nil {
		t.Fatal(err)
	}
	externalTarget := filepath.Join(root, "external.log")
	if err := os.WriteFile(externalTarget, []byte("external"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(externalTarget, filepath.Join(lockedDirectory, "external-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(lockedDirectory, 0o000); err != nil {
		t.Fatal(err)
	}
	paths := runPaths{
		identifier:    "0123456789abcdef",
		containerName: "maestro-0123456789abcdef",
		logDirectory:  filepath.Join(runDirectory, "logs"),
		squashPath:    filepath.Join(runDirectory, "image.sqsh"),
	}
	args := cleanupCommandArgs("node-1", paths, 2, true)
	if args.Environment["MAESTRO_CONTAINER_RUN_AS_ROOT"] != "true" {
		t.Fatalf("cleanup run-as-root control = %q", args.Environment["MAESTRO_CONTAINER_RUN_AS_ROOT"])
	}
	capturePath := filepath.Join(root, "enroot-calls")
	command := runCommandArgs(t, binDirectory, args, "FAKE_ENROOT_CAPTURE="+capturePath)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("cleanup script error = %v\n%s", err, output)
	}
	captured := fixtureText(t, capturePath)
	for _, fragment := range []string{
		"SUDO\t--non-interactive\t--preserve-env=ENROOT_ALLOW_SUPERUSER\tenroot\tremove\t-f\tmaestro-0123456789abcdef-attempt-1",
		"remove -f maestro-0123456789abcdef-attempt-1",
		"SUDO\t--non-interactive\t--preserve-env=ENROOT_ALLOW_SUPERUSER\tenroot\tremove\t-f\tmaestro-0123456789abcdef-attempt-2",
		"remove -f maestro-0123456789abcdef-attempt-2",
		"SUDO\t--non-interactive\tbash\t-c",
	} {
		if !strings.Contains(string(captured), fragment) {
			t.Fatalf("cleanup calls = %q, want fragment %q", captured, fragment)
		}
	}
	if _, statErr := os.Stat(runDirectory); !os.IsNotExist(statErr) {
		t.Fatalf("run directory remains after cleanup: %v", statErr)
	}
	targetInfo, err := os.Stat(externalTarget)
	if err != nil {
		t.Fatal(err)
	}
	if targetInfo.Mode().Perm() != 0o600 {
		t.Fatalf("cleanup changed symlink target mode to %o", targetInfo.Mode().Perm())
	}
}
