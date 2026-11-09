// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package enroot

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func writeMountTableFixture(t *testing.T, binDirectory, table string, status int) {
	t.Helper()
	// Only the kernel table is replaced; other script reads use the native cat.
	writeTestExecutable(t, binDirectory, "cat", "#!/bin/bash\nif [[ \"$*\" == /proc/self/mountinfo ]]; then\ncat_status="+strconv.Itoa(status)+"\nprintf '%s' '"+strings.ReplaceAll(table, "'", "'\"'\"'")+"'\nexit \"$cat_status\"\nfi\nexec /bin/cat \"$@\"\n")
}

const ordinaryMountTable = "1 0 8:1 / / rw - ext4 /dev/root rw\n"

func TestMaintenanceScriptsRejectMountsAndInvalidTables(t *testing.T) {
	for _, operation := range []string{"cleanup", "handoff"} {
		for _, test := range []struct {
			name    string
			table   string
			status  int
			mounted bool
			nested  bool
		}{
			{name: "ordinary", table: ordinaryMountTable},
			{name: "same device bind", table: ordinaryMountTable, mounted: true},
			{name: "run root bind", table: ordinaryMountTable, mounted: true},
			{name: "same device file bind", table: ordinaryMountTable, mounted: true, nested: true},
			{name: "missing root record", table: "2 1 8:1 / /other rw - ext4 /dev/root rw\n"},
			{name: "missing separator", table: "1 0 8:1 / / rw ext4 /dev/root rw extra\n"},
			{name: "read failure", table: ordinaryMountTable, status: 1},
			{name: "empty"},
			{name: "malformed", table: ordinaryMountTable + "not mountinfo\n"},
			{name: "invalid escape", table: ordinaryMountTable + "2 1 8:1 / /bad\\777 rw - ext4 /dev/root rw\n"},
		} {
			if operation == "cleanup" && test.name == "run root bind" {
				continue // Cleanup already targets the run root in the same-device bind case.
			}
			t.Run(operation+"/"+test.name, func(t *testing.T) {
				root := t.TempDir()
				bin := filepath.Join(root, "bin")
				if err := os.Mkdir(bin, 0o700); err != nil {
					t.Fatal(err)
				}
				writeTestExecutable(t, bin, "timeout", passthroughTimeoutScript)
				writeTestExecutable(t, bin, "sudo", "#!/bin/bash\nshift\nexec \"$@\"\n")
				writeTestExecutable(t, bin, "enroot", "#!/bin/bash\nexit 0\n")
				// Both historical nonmount statuses must have no bearing on the guard.
				writeTestExecutable(t, bin, "mountpoint", "#!/bin/bash\nexit 32\n")
				writeTestExecutable(t, bin, "chmod", "#!/bin/bash\nprintf '%s\\0' \"$0\" \"$@\" >>\"$MUTATION_CAPTURE\"\n")
				writeTestExecutable(t, bin, "chown", "#!/bin/bash\nprintf '%s\\0' \"$0\" \"$@\" >>\"$MUTATION_CAPTURE\"\n")
				writeTestExecutable(t, bin, "rm", "#!/bin/bash\nprintf '%s\\0' \"$0\" \"$@\" >>\"$MUTATION_CAPTURE\"\n")
				run := filepath.Join(root, "space tab\tbackslash\\newline\n", "run-0123456789abcdef")
				logs := filepath.Join(run, "logs")
				if err := os.MkdirAll(logs, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(logs, "output.log"), []byte("output"), 0o600); err != nil {
					t.Fatal(err)
				}
				// pwd -P resolves the macOS temporary-directory alias too.
				physicalLogs, err := filepath.EvalSymlinks(logs)
				if err != nil {
					t.Fatal(err)
				}
				table := test.table
				if test.mounted {
					target := physicalLogs
					if test.nested {
						target = filepath.Join(physicalLogs, "output.log")
					} else if operation == "cleanup" || test.name == "run root bind" {
						target = filepath.Dir(physicalLogs)
					}
					encoded := strings.NewReplacer("\\", "\\134", " ", "\\040", "\t", "\\011", "\n", "\\012").Replace(target)
					table += "2 1 8:1 /same-device-source " + encoded + " rw - ext4 /dev/root rw\n"
				}
				writeMountTableFixture(t, bin, table, test.status)
				paths := runPaths{containerName: "maestro-0123456789abcdef", logDirectory: logs}
				args := cleanupCommandArgs("node", paths, 1, false)
				if operation == "handoff" {
					args = uploadHandoffCommandArgs("node", paths)
				}
				capture := filepath.Join(root, "mutations")
				cmd := exec.Command("bash", "-c", args.Command)
				cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "MUTATION_CAPTURE="+capture)
				for k, v := range args.Environment {
					cmd.Env = append(cmd.Env, k+"="+v)
				}
				output, err := cmd.CombinedOutput()
				wantSuccess := test.name == "ordinary"
				if (err == nil) != wantSuccess {
					t.Fatalf("script error = %v, want success %v: %s", err, wantSuccess, output)
				}
				_, mutationErr := os.Stat(capture)
				if wantSuccess && mutationErr != nil {
					t.Fatal("ordinary tree was not processed")
				}
				if test.nested {
					data, err := os.ReadFile(capture)
					if err != nil {
						t.Fatal(err)
					}
					if strings.Contains(string(data), filepath.Join(logs, "output.log")+"\x00") || strings.Contains(string(data), filepath.Join(bin, "rm")+"\x00") {
						t.Fatal("mounted file was mutated or recursive deletion began")
					}
				} else if !wantSuccess && !os.IsNotExist(mutationErr) {
					t.Fatal("unsafe table permitted filesystem mutation")
				}
			})
		}
	}
}

func TestMountGuardRealLinuxMounts(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux proc mount table")
	}
	root := t.TempDir()
	for _, test := range []struct {
		path       string
		wantStatus int
	}{{root, 0}, {filepath.Join(root, "missing"), 74}, {"/proc", 73}, {"/", 73}} {
		t.Run(test.path, func(t *testing.T) {
			command := exec.Command("bash", "-c", mountGuardScript+"\nreject_mountpoint \"$1\"", "mount-guard", test.path)
			output, err := command.CombinedOutput()
			status := 0
			if err != nil {
				exit, ok := err.(*exec.ExitError)
				if !ok {
					t.Fatal(err)
				}
				status = exit.ExitCode()
			}
			if status != test.wantStatus {
				t.Fatalf("guard status = %d, want %d: %s", status, test.wantStatus, output)
			}
		})
	}
	t.Run("same-device bind", func(t *testing.T) {
		table, err := os.ReadFile("/proc/self/mountinfo")
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, line := range strings.Split(string(table), "\n") {
			fields := strings.Fields(line)
			if len(fields) > 4 && fields[4] == "/proc/bus" {
				found = true
			}
		}
		if !found {
			t.Skip("container does not expose the standard /proc/bus bind mount")
		}
		proc, err := exec.Command("stat", "-c", "%d", "/proc").Output()
		if err != nil {
			t.Fatal(err)
		}
		bus, err := exec.Command("stat", "-c", "%d", "/proc/bus").Output()
		if err != nil {
			t.Fatal(err)
		}
		if string(proc) != string(bus) {
			t.Skip("/proc/bus has a separate device")
		}
		command := exec.Command("bash", "-c", mountGuardScript+"\nreject_mountpoint /proc/bus")
		if output, err := command.CombinedOutput(); err == nil {
			t.Fatalf("same-device bind mount accepted: %s", output)
		} else if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 73 {
			t.Fatalf("guard error = %v: %s", err, output)
		}
	})
}
