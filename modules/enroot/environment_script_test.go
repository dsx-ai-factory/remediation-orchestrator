// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package enroot

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// This independently authored harness models the public v3.5.0 environ/envfmt
// boundary, including quote removal and ENROOT_* filtering. Actual upstream
// conformance is a separate check; this does not model namespaces or sudo policy.
// https://github.com/NVIDIA/enroot/blob/v3.5.0/src/runtime.sh
// https://github.com/NVIDIA/enroot/blob/v3.5.0/src/common.sh
const environmentRecordingEnroot = `#!/bin/bash
set -euo pipefail
{
	printf 'CALL'
	for argument in "$@"; do printf '\t%s' "$argument"; done
	printf '\n'
} >>"$FAKE_ENROOT_CAPTURE"
[[ -z "${BASH_ENV+x}" && -z "${LD_PRELOAD+x}" && -z "${ENROOT_FAKE_SECRET+x}" ]]
[[ "$PATH" == *bin* ]]
[[ "$1" == start ]] || exit 0
shift
cli_environment=()
while [[ $# -gt 0 ]]; do
	case "$1" in
	--conf)
		printf '%s\n' "$2" >>"$FAKE_ENROOT_CAPTURE.config-path"
		cp "$2" "$FAKE_ENROOT_CAPTURE.config"
		if [[ "$(uname)" == Darwin ]]; then
			stat -f '%Lp' "$(dirname "$2")" "$2"
		else
			stat -c '%a' "$(dirname "$2")" "$2"
		fi >"$FAKE_ENROOT_CAPTURE.modes"
		source "$2"
		shift 2 ;;
	--env) cli_environment+=("$2"); shift 2 ;;
	*) shift ;;
	esac
done
{
	if declare -F environ >/dev/null; then environ; fi
	for entry in "${cli_environment[@]+${cli_environment[@]}}"; do printf '%s\n' "$entry"; done
} >"$FAKE_ENROOT_CAPTURE.raw-environment"
awk '
/^ENROOT_/ {next}
/^[A-Za-z_][A-Za-z_0-9]*=/ {
	separator=index($0,"=")
	key=substr($0,1,separator)
	value=substr($0,separator+1)
	quote=sprintf("%c",39)
	if (substr(value,1,1)=="\"" || substr(value,1,1)==quote) {
		trimmed=value
		sub(/[[:space:]]+$/, "", trimmed)
		last=substr(trimmed,length(trimmed),1)
		if (length(trimmed)>=2 && (last=="\"" || last==quote)) value=substr(trimmed,2,length(trimmed)-2)
	}
	print key value
}' "$FAKE_ENROOT_CAPTURE.raw-environment" >"$FAKE_ENROOT_CAPTURE.environment"
exit "${FAKE_START_EXIT:-0}"
`

func newEnvironmentScriptFixture(t *testing.T) attemptScriptFixture {
	t.Helper()
	fixture := newAttemptScriptFixture(t)
	fixture.script = attemptTimeoutScript
	fixture.args["MAESTRO_CONTAINER_ATTEMPT_TIMEOUT_SECONDS"] = "240"
	fixture.args["MAESTRO_CONTAINER_ENVIRONMENT_COUNT"] = "0"
	writeTestExecutable(t, fixture.binDirectory, "enroot", environmentRecordingEnroot)
	squash := fixture.args["MAESTRO_CONTAINER_SQUASH_PATH"]
	if err := os.MkdirAll(filepath.Dir(squash), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(squash, []byte("squash"), 0o600); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func TestSecretTransport(t *testing.T) {
	type slot struct {
		name, value string
		secret      bool
	}
	type testCase struct {
		name                string
		root                bool
		slots               []slot
		wantStatus          string
		wantEnvironment     *string
		wantConf            bool
		wantRawEnvironment  bool
		wantArgv, forbidden string
	}
	text := func(value string) *string { return &value }
	tests := []testCase{
		{name: "EMPTY", slots: []slot{{"EMPTY", "", true}}, wantEnvironment: text("EMPTY=\n"), wantConf: true},
		{name: "QUOTED", slots: []slot{{"QUOTED", `"two words"`, true}}, wantEnvironment: text("QUOTED=two words\n"), wantConf: true},
		{name: "secret LF rejected", slots: []slot{{"PRIVATE", "secret\nnext", true}}, wantStatus: "start:failed:65"},
		{name: "secret CR rejected", slots: []slot{{"PRIVATE", "secret\rnext", true}}, wantStatus: "start:failed:65"},
		{name: "literal newline retains argv", slots: []slot{{"LITERAL", "first\nSECOND=second\r", false}}, wantArgv: "--env\tLITERAL=first\nSECOND=second\r"},
		{name: "absent secrets", wantEnvironment: text("")},
		{name: "literal without secrets", slots: []slot{{"LITERAL", "literal", false}}, wantEnvironment: text("LITERAL=literal\n"), wantArgv: "--env\tLITERAL=literal"},
		{name: "bare name", slots: []slot{{"PRIVATE", "opaque-secret", true}, {"ZULU", "value\nUNSET_MAESTRO_TEST_NAME", false}}, wantEnvironment: text("PRIVATE=opaque-secret\nZULU=value\nUNSET_MAESTRO_TEST_NAME=\n"), wantConf: true},
		{name: "trailing newlines", slots: []slot{{"PRIVATE", "opaque-secret", true}, {"ZULU", "value\n\n", false}}, wantEnvironment: text("PRIVATE=opaque-secret\nZULU=value\n"), wantConf: true},
		{name: "invalid line", slots: []slot{{"PRIVATE", "opaque-secret", true}, {"ZULU", "value\nnot a name", false}}, wantStatus: "start:failed:1"},
		{name: "empty middle line", slots: []slot{{"PRIVATE", "opaque-secret", true}, {"ZULU", "value\n\nOTHER=value", false}}, wantStatus: "start:failed:1"},
	}
	for _, root := range []bool{false, true} {
		tests = append(tests,
			testCase{
				name: fmt.Sprintf("host isolation/root-%t", root), root: root,
				slots:           []slot{{"PRIVATE_TOKEN", "@SECRET@", true}, {"PATH", "@SECRET@", true}, {"BASH_ENV", "@SECRET@", true}, {"LD_PRELOAD", "@SECRET@", true}, {"ENROOT_FAKE_SECRET", "@SECRET@", true}},
				wantEnvironment: text("PRIVATE_TOKEN=@SECRET@\nPATH=@SECRET@\nBASH_ENV=@SECRET@\nLD_PRELOAD=@SECRET@\n"), wantConf: true, forbidden: "@SECRET@",
			},
			testCase{
				name: fmt.Sprintf("generated slot isolation/root-%t", root), root: root,
				slots: []slot{{"PRIVATE", "opaque-secret", true}, {"ZULU", "literal\nCONTINUED=literal-continued\nMAESTRO_CONTAINER_ENVIRONMENT_0_VALUE\nMAESTRO_CONTAINER_ENVIRONMENT_0_NAME\nMAESTRO_CONTAINER_ENVIRONMENT_0_SECRET\nMAESTRO_CONTAINER_ENVIRONMENT_1_VALUE\nMAESTRO_CONTAINER_ENVIRONMENT_1_NAME\nMAESTRO_CONTAINER_ENVIRONMENT_1_SECRET\nMAESTRO_CONTAINER_ENVIRONMENT_COUNT\nPATH", false}},
				wantEnvironment: text("PRIVATE=opaque-secret\nZULU=literal\nCONTINUED=literal-continued\n" +
					"MAESTRO_CONTAINER_ENVIRONMENT_0_VALUE=\nMAESTRO_CONTAINER_ENVIRONMENT_0_NAME=\nMAESTRO_CONTAINER_ENVIRONMENT_0_SECRET=\n" +
					"MAESTRO_CONTAINER_ENVIRONMENT_1_VALUE=\nMAESTRO_CONTAINER_ENVIRONMENT_1_NAME=\nMAESTRO_CONTAINER_ENVIRONMENT_1_SECRET=\n" +
					"MAESTRO_CONTAINER_ENVIRONMENT_COUNT=\nPATH=@HOST_PATH@\n"), wantConf: true, wantRawEnvironment: true,
			},
			testCase{
				name: fmt.Sprintf("ALPHA-root-%t", root), root: root,
				slots:           []slot{{"ALPHA", "literal\nPRIVATE=literal-override", false}, {"PRIVATE", "opaque-secret", true}},
				wantEnvironment: text("ALPHA=literal\nPRIVATE=literal-override\nPRIVATE=opaque-secret\n"), wantConf: true,
			},
			testCase{
				name: fmt.Sprintf("ZULU-root-%t", root), root: root,
				slots:           []slot{{"PRIVATE", "opaque-secret", true}, {"ZULU", "literal\nPRIVATE=literal-override", false}},
				wantEnvironment: text("PRIVATE=opaque-secret\nZULU=literal\nPRIVATE=literal-override\n"), wantConf: true,
			},
		)
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := newEnvironmentScriptFixture(t)
			secret := "opaque-secret $(touch " + fixture.markerPath + ");'\"\\value"
			expand := func(value string) string {
				return strings.NewReplacer("@SECRET@", secret, "@HOST_PATH@", fixture.binDirectory+":"+os.Getenv("PATH")).Replace(value)
			}
			overrides := map[string]string{"MAESTRO_CONTAINER_RUN_AS_ROOT": strconv.FormatBool(test.root), "MAESTRO_CONTAINER_ENVIRONMENT_COUNT": strconv.Itoa(len(test.slots))}
			for i, slot := range test.slots {
				prefix := fmt.Sprintf("MAESTRO_CONTAINER_ENVIRONMENT_%d_", i)
				overrides[prefix+"NAME"] = slot.name
				overrides[prefix+"VALUE"] = expand(slot.value)
				overrides[prefix+"SECRET"] = strconv.FormatBool(slot.secret)
			}
			output := fixture.run(t, overrides)
			wantStatus := test.wantStatus
			if wantStatus == "" {
				wantStatus = "complete:ok:0"
			}
			if output != statusPrefix+wantStatus+"\n" {
				t.Fatalf("status = %q, want %s", output, wantStatus)
			}
			capture := fixtureText(t, fixture.capturePath)
			if test.wantArgv != "" && !strings.Contains(capture, test.wantArgv) {
				t.Fatalf("argv = %q, want %q", capture, test.wantArgv)
			}
			if test.wantStatus != "" && strings.Contains(capture, "CALL\tstart") {
				t.Fatal("invalid environment reached enroot start")
			}
			if test.wantEnvironment != nil {
				want := expand(*test.wantEnvironment)
				if got := fixtureText(t, fixture.capturePath+".environment"); got != want {
					t.Fatalf("environment = %q, want %q", got, want)
				}
				if test.wantRawEnvironment {
					if got := fixtureText(t, fixture.capturePath+".raw-environment"); got != want {
						t.Fatalf("raw environment = %q, want %q", got, want)
					}
				}
			}
			if test.wantConf {
				if modes := fixtureText(t, fixture.capturePath+".modes"); modes != "700\n600\n" {
					t.Fatalf("configuration modes = %q, want 700/600", modes)
				}
				assertEnvironmentConfigCleaned(t, fixture)
			} else {
				if _, err := os.Stat(fixture.capturePath + ".config"); !os.IsNotExist(err) {
					t.Fatal("environment without callback acquired configuration")
				}
				if strings.Contains(capture, "--conf") {
					t.Fatal("environment without callback acquired configuration argv")
				}
			}
			if test.forbidden != "" {
				forbidden := expand(test.forbidden)
				for _, visible := range []string{output, capture, fixtureText(t, fixture.capturePath+".config")} {
					if strings.Contains(visible, forbidden) {
						t.Fatal("secret exposed in output, argv, or configuration source")
					}
				}
				if err := filepath.WalkDir(fixture.args["MAESTRO_CONTAINER_LOG_DIRECTORY"], func(path string, entry os.DirEntry, walkErr error) error {
					if walkErr != nil {
						return walkErr
					}
					if !entry.IsDir() && strings.Contains(fixtureText(t, path), forbidden) {
						t.Error("uploaded log exposed secret")
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := os.Stat(fixture.markerPath); !os.IsNotExist(err) {
				t.Fatal("secret was evaluated as shell code")
			}
		})
	}
}

func assertEnvironmentConfigCleaned(t *testing.T, fixture attemptScriptFixture) {
	t.Helper()
	for _, path := range strings.Fields(fixtureText(t, fixture.capturePath+".config-path")) {
		if strings.HasPrefix(path, filepath.Dir(fixture.args["MAESTRO_CONTAINER_SQUASH_PATH"])+"/") {
			t.Fatal("configuration is inside the run/upload tree")
		}
		if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
			t.Fatalf("invocation configuration directory remains: %v", err)
		}
	}
}

func TestSecretTransportCleansConfigurationOnHandledSignals(t *testing.T) {
	for _, signal := range []struct {
		name string
		exit int
	}{
		{"HUP", 129}, {"INT", 130}, {"TERM", 143},
	} {
		t.Run(signal.name, func(t *testing.T) {
			fixture := newEnvironmentScriptFixture(t)
			script := strings.Replace(environmentRecordingEnroot, `exit "${FAKE_START_EXIT:-0}"`, "kill -"+signal.name+` "$PPID"`+"\nexit 0", 1)
			writeTestExecutable(t, fixture.binDirectory, "enroot", script)
			command := fixture.command(t, map[string]string{
				"MAESTRO_CONTAINER_ENVIRONMENT_COUNT":    "1",
				"MAESTRO_CONTAINER_ENVIRONMENT_0_NAME":   "PRIVATE",
				"MAESTRO_CONTAINER_ENVIRONMENT_0_VALUE":  "opaque-value",
				"MAESTRO_CONTAINER_ENVIRONMENT_0_SECRET": "true",
			}, "")
			output, err := command.CombinedOutput()
			exit, ok := err.(*exec.ExitError)
			if !ok || exit.ExitCode() != signal.exit {
				t.Fatalf("signal exit = %v, want %d; output = %s", err, signal.exit, output)
			}
			assertEnvironmentConfigCleaned(t, fixture)
		})
	}
}
