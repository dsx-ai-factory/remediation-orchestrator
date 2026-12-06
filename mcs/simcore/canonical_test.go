// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package simcore

import "testing"

func TestCanonicalCommand(t *testing.T) {
	for _, tt := range []struct {
		name, command, want string
	}{
		{
			name:    "simple command",
			command: `sudo $(which scontrol) 'update' 'nodename=n1' 'reason=x y'`,
			want:    `sudo $(which scontrol) update nodename=n1 reason='x y'`,
		},
		{
			name:    "a quoted word stays one word",
			command: `echo 'Testing SSH connection'`,
			want:    `echo 'Testing SSH connection'`,
		},
		{
			name:    "an equals sign after a space is not a key",
			command: `cmd 'a b=c'`,
			want:    `cmd 'a b=c'`,
		},
		{
			name:    "a value holding a key",
			command: `cmd 'reason=a b'`,
			want:    `cmd reason='a b'`,
		},
		{
			name:    "a key before a single-quoted value",
			command: `scontrol update state='DRAIN' nodename='n1' reason='a b'`,
			want:    `scontrol update state=DRAIN nodename=n1 reason='a b'`,
		},
		{
			name:    "a key before a double-quoted value",
			command: `scontrol update state="DRAIN" reason="a \"b\""`,
			want:    `scontrol update state=DRAIN reason='a "b"'`,
		},
		{
			name:    "a key before an expansion stays as sent",
			command: `cmd key="$HOME" --format='%s'`,
			want:    `cmd key="$HOME" --format='%s'`,
		},
		{
			name:    "run call with a trailing arg list",
			command: `run() { sudo ipmitool -H "$1" -U "$2" -P "$REDFISH_PASSWORD" -L OPERATOR "${@:3}"; }; run 'bmc-1' 'admin' 'chassis' 'power' 'status'`,
			want:    `sudo ipmitool -H bmc-1 -U admin -P "$REDFISH_PASSWORD" -L OPERATOR chassis power status`,
		},
		{
			name:    "single quotes keep their dollars",
			command: `run() { sudo ipmitool -L OPERATOR user list 1 | awk -v u="$1" '$2 == u {print $1}'; }; run 'admin'`,
			want:    `sudo ipmitool -L OPERATOR user list 1 | awk -v u=admin '$2 == u {print $1}'`,
		},
		{
			name:    "refs inside a double-quoted string",
			command: `run() { echo "Maestro $1 \| $2" |systemd-cat --priority=info; }; run 'a b' 'c'`,
			want:    `echo 'Maestro a b \| c' |systemd-cat --priority=info`,
		},
		{
			name:    "a ref beside another expansion",
			command: `run() { echo "$HOME $1" | cat; }; run 'a"b'`,
			want:    `echo "$HOME a\"b" | cat`,
		},
		{
			name: "group script with shift",
			command: "run() {\n(\n  timeout 180 sudo $(which scontrol) update state=\"${1}\" nodename=\"${2}\" || { echo \"${3}\"; exit 1; }\n)\necho \"group ${4} exit=$?\"\nshift 4\n" +
				"(\n  timeout 180 sudo $(which scontrol) update state=\"${1}\" nodename=\"${2}\" || { echo \"${3}\"; exit 1; }\n)\necho \"group ${4} exit=$?\"\nshift 4\n\n}; run " +
				"'DRAIN' 'n[1-2]' 'drain failed' 'n[1-2]' 'RESUME' 'n3' 'x' 'n3'",
			want: "(\n  timeout 180 sudo $(which scontrol) update state=DRAIN nodename=n[1-2] || { echo 'drain failed'; exit 1; }\n)\necho \"group n[1-2] exit=$?\"\nshift 4\n" +
				"(\n  timeout 180 sudo $(which scontrol) update state=RESUME nodename=n3 || { echo x; exit 1; }\n)\necho \"group n3 exit=$?\"\nshift 4",
		},
		{
			name:    "set line from ssh.bash args",
			command: "set -- 'n1' 'x y'\nsudo $(which scontrol) update nodename=\"$1\" reason=\"$2\"",
			want:    `sudo $(which scontrol) update nodename=n1 reason='x y'`,
		},
		{
			name:    "set line whose value spans lines",
			command: "set -- 'a\nb'\necho \"$1\" | cat",
			want:    "echo 'a\nb' | cat",
		},
		{
			name:    "a quoted string spanning lines keeps a shift line inside it",
			command: "set -- 'v'\necho \"x\nshift 1\ny\" \"$1\" | cat",
			want:    "echo \"x\nshift 1\ny\" v | cat",
		},
		{
			name:    "a backslash inside double quotes stays before n",
			command: "set -- 'v w'\nprintf \"%s\\n\" \"$1\"",
			want:    "printf \"%s\\n\" 'v w'",
		},
		{
			name:    "a script ending in a newline",
			command: "set -- 'a b'\necho \"$1\"\n",
			want:    "echo 'a b'\n",
		},
		{
			name:    "a run call followed by a newline",
			command: "run() { echo \"$1\"; }; run 'a b'\n",
			want:    "echo 'a b'",
		},
		{
			name:    "the end of the run body inside an arg",
			command: `run() { grep -- "$1" f; }; run '}; run '\''x'\'''`,
			want:    `grep -- '}; run '\''x'\''' f`,
		},
		{
			name:    "quote, dollar and newline in a value that is a word",
			command: "run() { grep -- \"$1\" f; }; run 'a\"b$(c)\nd'",
			want:    "grep -- 'a\"b$(c)\nd' f",
		},
		{
			name:    "quote, dollar and newline in a value inside a string",
			command: "run() { echo \"v=$1.\" | cat; }; run 'a\"b$(c)\nd'",
			want:    "echo v='a\"b$(c)\nd.' | cat",
		},
		{
			name:    "shift past the args stays as sent",
			command: "run() {\n(\n  scontrol update state=\"${1}\"\n)\nshift 2\n}; run 'DRAIN'",
			want:    "run() {\n(\n  scontrol update state=\"${1}\"\n)\nshift 2\n}; run 'DRAIN'",
		},
		{
			name:    "shift count past an int stays as sent",
			command: "run() {\n(\n  scontrol update state=\"${1}\"\n)\nshift 99999999999999999999\n}; run 'DRAIN'",
			want:    "run() {\n(\n  scontrol update state=\"${1}\"\n)\nshift 99999999999999999999\n}; run 'DRAIN'",
		},
		{
			name:    "run with no args",
			command: `run() { hostname; }; run `,
			want:    `hostname`,
		},
		{
			name:    "a trailing arg list with nothing left",
			command: `run() { "$1" "${@:2}"; }; run 'ls'`,
			want:    `ls`,
		},
		{
			name:    "a ref past the args stays as sent",
			command: `run() { grep "$2"; }; run 'a'`,
			want:    `run() { grep "$2"; }; run 'a'`,
		},
		{
			name:    "a shift beside || stays as sent",
			command: "set -- 'a' 'b'\nscontrol ping || shift 1\necho \"$1\"",
			want:    "set -- 'a' 'b'\nscontrol ping || shift 1\necho \"$1\"",
		},
		{
			name:    "an unquoted ref whose value splits stays as sent",
			command: `run() { grep $1 f; }; run 'a b'`,
			want:    `run() { grep $1 f; }; run 'a b'`,
		},
		{
			name:    "an unquoted ref whose value is one word",
			command: `run() { grep $1 f; }; run 'ab'`,
			want:    `grep ab f`,
		},
		{
			name:    "${00} stays as sent",
			command: `run() { echo "${00}" | cat; }; run 'a'`,
			want:    `run() { echo "${00}" | cat; }; run 'a'`,
		},
		{
			name:    "plain command",
			command: "hostname",
			want:    "hostname",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := CanonicalCommand(tt.command); got != tt.want {
				t.Errorf("CanonicalCommand() =\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}
