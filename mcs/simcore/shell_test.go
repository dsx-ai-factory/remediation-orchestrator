// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package simcore

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
)

// fakeNode answers each cluster command from answers, and any other with
// silent success, recording the commands in order.
type fakeNode struct {
	answers map[string]mcs.CommandResponse

	mu       sync.Mutex
	commands []string
}

func (n *fakeNode) run(t *testing.T, command string, env []string) *CommandResult {
	t.Helper()
	handler := NewClusterCommandHandler(mcs.NewClusterState("node-01"))
	return handler.HandleShellCommand("node-01", command, env, func(command string) (mcs.RendererFunc, []string) {
		n.mu.Lock()
		n.commands = append(n.commands, command)
		n.mu.Unlock()
		return func(mcs.RenderContext) (mcs.CommandResponse, bool, error) {
			return n.answers[command], true, nil
		}, []string{}
	})
}

func TestShellRunsCommandsAsBash(t *testing.T) {
	failure := mcs.CommandResponse{ExitCode: 1}
	for _, tc := range []struct {
		name     string
		command  string
		answers  map[string]mcs.CommandResponse
		stdout   string
		exit     int
		commands []string
	}{
		{
			name: "filter reads a pipe on the host", command: "dmesg | grep -c Xid",
			answers: map[string]mcs.CommandResponse{"dmesg": {Stdout: "Xid 79\nok\nXid 48\n"}},
			stdout:  "2\n", commands: []string{"dmesg"},
		},
		{
			name: "head count option", command: "dmesg | head -1",
			answers: map[string]mcs.CommandResponse{"dmesg": {Stdout: "first\nsecond\n"}},
			stdout:  "first\n", commands: []string{"dmesg"},
		},
		{
			name: "filter given a file reaches the cluster", command: "grep -c Xid /var/log/syslog",
			answers: map[string]mcs.CommandResponse{"grep -c Xid /var/log/syslog": {Stdout: "3\n"}},
			stdout:  "3\n", commands: []string{"grep -c Xid /var/log/syslog"},
		},
		{name: "recursive grep reaches the cluster", command: "grep -r Xid", commands: []string{"grep -r Xid"}},
		{name: "sed in place reaches the cluster", command: "sed -i s/a/b/", commands: []string{"sed -i s/a/b/"}},
		{name: "awk program file reaches the cluster", command: "awk -f prog.awk", commands: []string{"awk -f prog.awk"}},
		{
			name: "gzip round trip on the host", command: "dmesg | gzip -c | gzip -dc",
			answers: map[string]mcs.CommandResponse{"dmesg": {Stdout: "compressed\n"}},
			stdout:  "compressed\n", commands: []string{"dmesg"},
		},
		{
			name: "and or chain follows exit status", command: "probe && echo no || echo yes",
			answers: map[string]mcs.CommandResponse{"probe": failure},
			stdout:  "yes\n", commands: []string{"probe"},
		},
		{
			name:    "bash -c behind sudo with options and params",
			command: `sudo -u root bash -euo pipefail -c 'echo "$0 $1"; tool "$1"' name 'arg one'`,
			stdout:  "name arg one\n", commands: []string{`tool "arg one"`},
		},
		{
			name: "pipefail fails a pipeline", command: "bash -o pipefail -c 'probe | tr a b'",
			answers: map[string]mcs.CommandResponse{"probe": failure},
			exit:    1, commands: []string{"probe"},
		},
		{
			name: "no pipefail takes the last status", command: "bash -c 'probe | tr a b'",
			answers:  map[string]mcs.CommandResponse{"probe": failure},
			commands: []string{"probe"},
		},
		{
			name: "errexit stops the script", command: "bash -e -c 'probe; echo after'",
			answers: map[string]mcs.CommandResponse{"probe": failure},
			exit:    1, commands: []string{"probe"},
		},
		{
			name: "bash -s reads its script from stdin", command: "printf 'tool \"$1\"\\n' | sudo -uroot bash -s -- first",
			commands: []string{"tool first"},
		},
		{
			name: "timeout and env set the child environment", command: "timeout -s KILL 10 env FOO=bar bash -c 'echo $FOO'",
			stdout: "bar\n",
		},
		{name: "a script file reaches the cluster", command: "bash run.sh", commands: []string{"bash run.sh"}},
		{name: "tee copies its input", command: "echo hi | tee -a /etc/x", stdout: "hi\n"},
		{name: "sudo tee writes no file", command: "echo hi | sudo tee /etc/x > /dev/null"},
		{
			name: "file test reaches the cluster", command: "[ -f /etc/x ] && echo yes; test -d /etc || echo missing",
			answers: map[string]mcs.CommandResponse{"test -d /etc": failure},
			stdout:  "yes\nmissing\n", commands: []string{"[ -f /etc/x ]", "test -d /etc"},
		},
		{name: "string test runs in the shell", command: `[ "a" = "b" ] || echo differ`, stdout: "differ\n"},
		{
			name: "integer test loop ends", command: `attempt=0; while [ "$attempt" -lt 50 ]; do attempt=$((attempt+1)); done; echo $attempt`,
			stdout: "50\n",
		},
		{name: "bracket file test sees no file", command: "[[ -f /etc/x ]] || echo missing", stdout: "missing\n"},
		{name: "cd reaches the cluster and keeps the directory", command: "cd /tmp && pwd", stdout: "/home/testuser\n", commands: []string{"cd /tmp"}},
		{
			name: "command -v and type reach the cluster", command: "command -v nvidia-smi; type dcgmi",
			commands: []string{"command -v nvidia-smi", "type dcgmi"},
		},
		{name: "glob stays literal", command: "ls /var/log/*.log", commands: []string{"ls /var/log/*.log"}},
		{
			name: "read redirect is the cluster's cat", command: "grep -c x < /etc/hosts",
			answers: map[string]mcs.CommandResponse{"cat /etc/hosts": {Stdout: "x\nx\ny\n"}},
			stdout:  "2\n", commands: []string{"cat /etc/hosts"},
		},
		{
			name: "missing file fails the redirect", command: "grep x < /etc/missing",
			answers: map[string]mcs.CommandResponse{"cat /etc/missing": failure},
			exit:    1, commands: []string{"cat /etc/missing"},
		},
		{
			name: "process substitution feeds a loop", command: `while read -r line; do echo "got $line"; done < <(dmesg)`,
			answers: map[string]mcs.CommandResponse{"dmesg": {Stdout: "a\nb\n"}},
			stdout:  "got a\ngot b\n", commands: []string{"dmesg"},
		},
		{
			name: "words with spaces or quotes are quoted", command: `tool reason='two words' "it's" plain '' 'a"b\$c'`,
			commands: []string{`tool reason="two words" "it's" plain  "a\"b\\\$c"`},
		},
		{
			name: "return leaves a function the trap calls", command: `f() { for i in 1 2; do return 0; done; echo unreached; }; trap 'f; echo after' EXIT`,
			stdout: "after\n",
		},
		{name: "exit in an EXIT trap sets the status", command: `trap 'echo a; exit 3; echo b' EXIT; exit 0`, stdout: "a\n", exit: 3},
		{name: "an EXIT trap that does not exit keeps the status", command: `trap 'echo t' EXIT; exit 4`, stdout: "t\n", exit: 4},
		{
			name: "exit in an ERR trap ends the shell", command: `trap 'exit 5' ERR; probe; echo after`,
			answers: map[string]mcs.CommandResponse{"probe": failure},
			exit:    5, commands: []string{"probe"},
		},
		{
			name: "traps on signals do nothing", command: `trap 'exit 129' HUP; trap '' INT TERM || echo rejected; trap -- 'echo done' EXIT SIGINT`,
			stdout: "done\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := &fakeNode{answers: tc.answers}
			result := node.run(t, tc.command, nil)
			if result.Stdout != tc.stdout || result.ExitCode != tc.exit {
				t.Errorf("result = %+v, want stdout %q and exit %d", result, tc.stdout, tc.exit)
			}
			if !slices.Equal(node.commands, tc.commands) {
				t.Errorf("cluster commands = %q, want %q", node.commands, tc.commands)
			}
		})
	}
}

func TestShellEnvironment(t *testing.T) {
	node := &fakeNode{}
	result := node.run(t, `echo "$HOME $USER $LOGNAME $SHELL $PATH"; bash -c 'echo "$TOKEN"'`, shellEnvironment("svc", []string{"TOKEN=a b"}))
	if want := "/home/svc svc svc /bin/bash " + shellPath + "\na b\n"; result.Stdout != want || result.ExitCode != 0 {
		t.Errorf("result = %+v, want stdout %q", result, want)
	}
}

func TestShellWritesNoHostFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "written")
	node := &fakeNode{}
	if result := node.run(t, "echo hi > "+path+"; echo again >> "+path, nil); result.ExitCode != 0 {
		t.Fatalf("result = %+v", result)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stat %s = %v, want no file", path, err)
	}
}

// a process substitution no command opens runs to its end before the command
// returns, as bash runs it
func TestShellRunsUnopenedProcessSubstitution(t *testing.T) {
	for _, command := range []string{"tool <(probe)", "tool >(probe)", "tool <(printf x) >(probe) <(probe)"} {
		t.Run(command, func(t *testing.T) {
			node := &fakeNode{}
			if result := node.run(t, command, nil); result.ExitCode != 0 {
				t.Fatalf("result = %+v", result)
			}
			node.mu.Lock()
			commands := slices.Clone(node.commands)
			node.mu.Unlock()
			var fifos []string
			probes := 0
			for _, ran := range commands {
				if ran == "probe" {
					probes++
				} else if paths, ok := strings.CutPrefix(ran, "tool "); ok {
					fifos = strings.Fields(paths)
				}
			}
			if want := strings.Count(command, "probe"); probes != want || len(fifos) != strings.Count(command, "(") {
				t.Fatalf("cluster commands = %q, want tool given each substitution path and %d probe", commands, want)
			}
			for _, fifo := range fifos {
				if _, err := os.Lstat(fifo); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("substitution FIFO %s: stat = %v, want removed", fifo, err)
				}
			}
		})
	}
}
