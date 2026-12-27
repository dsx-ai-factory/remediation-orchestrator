#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

SCRIPT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/bcm_tunnel.sh"
TEST_ROOT="$(mktemp -d "${TEST_TMPDIR}/bcm-tunnel-test.XXXXXX")"
trap 'rm -rf "$TEST_ROOT"' EXIT

fail() {
	echo "FAIL: $*" >&2
	exit 1
}

assert_contains() {
	local haystack="$1"
	local needle="$2"
	[[ "$haystack" == *"$needle"* ]] || fail "expected output to contain: $needle"
}

test_explicit_hosts_copy_certificates_without_starting_tunnel() {
	local fake_bin="$TEST_ROOT/bin"
	local cert_file="$TEST_ROOT/admin.pem"
	local key_file="$TEST_ROOT/admin.key"
	mkdir -p "$fake_bin"

	cat >"$fake_bin/ssh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

case "$*" in
*"developer@jump.example.com"*"root@bcm-head.example.com cat /root/.cm/admin.pem"*)
	printf '%s\n' "example certificate"
	;;
*"developer@jump.example.com"*"root@bcm-head.example.com cat /root/.cm/admin.key"*)
	printf '%s\n' "example key"
	;;
*)
	echo "unexpected ssh invocation: $*" >&2
	exit 2
	;;
esac
EOF
	chmod +x "$fake_bin/ssh"

	local output
	output=$(PATH="$fake_bin:$PATH" USER=developer BCM_CERT_PATH="$cert_file" BCM_KEY_PATH="$key_file" \
		"$SCRIPT" --jump-host jump.example.com --bcm-host bcm-head.example.com --no-tunnel)

	[[ "$(<"$cert_file")" == "example certificate" ]] || fail "certificate was not copied"
	[[ "$(<"$key_file")" == "example key" ]] || fail "key was not copied"
	assert_contains "$output" "BCM head node: bcm-head.example.com"
}

test_copied_certificates_are_private() {
	local fake_bin="$TEST_ROOT/private-bin"
	local cert_file="$TEST_ROOT/private-admin.pem"
	local key_file="$TEST_ROOT/private-admin.key"
	mkdir -p "$fake_bin"

	cat >"$fake_bin/ssh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

case "$*" in
*"developer@jump.example.com"*"root@bcm-head.example.com cat /root/.cm/admin.pem"*)
	printf '%s\n' "example certificate"
	;;
*"developer@jump.example.com"*"root@bcm-head.example.com cat /root/.cm/admin.key"*)
	printf '%s\n' "example key"
	;;
*)
	echo "unexpected ssh invocation: $*" >&2
	exit 2
	;;
esac
EOF
	chmod +x "$fake_bin/ssh"

	printf '%s\n' "old certificate" >"$cert_file"
	printf '%s\n' "old key" >"$key_file"
	chmod 0644 "$cert_file" "$key_file"

	(umask 022 && PATH="$fake_bin:$PATH" USER=developer BCM_CERT_PATH="$cert_file" BCM_KEY_PATH="$key_file" \
		"$SCRIPT" --jump-host jump.example.com --bcm-host bcm-head.example.com --no-tunnel >/dev/null)

	[[ "$(<"$cert_file")" == "example certificate" ]] || fail "certificate was not replaced"
	[[ "$(<"$key_file")" == "example key" ]] || fail "key was not replaced"
	[[ -n "$(find "$cert_file" -perm 0600)" ]] || fail "certificate is readable by other users"
	[[ -n "$(find "$key_file" -perm 0600)" ]] || fail "key is readable by other users"
}

test_explicit_hosts_start_two_hop_tunnel() {
	local fake_bin="$TEST_ROOT/tunnel-bin"
	local cert_file="$TEST_ROOT/tunnel-admin.pem"
	local key_file="$TEST_ROOT/tunnel-admin.key"
	mkdir -p "$fake_bin"

	cat >"$fake_bin/ssh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

case "$*" in
*"developer@jump.example.com"*"root@bcm-head.example.com cat /root/.cm/admin.pem"*)
	printf '%s\n' "example certificate"
	;;
*"developer@jump.example.com"*"root@bcm-head.example.com cat /root/.cm/admin.key"*)
	printf '%s\n' "example key"
	;;
*"-L 8090:localhost:8090 -t developer@jump.example.com"*"-L 8090:localhost:8081 -N root@bcm-head.example.com"*)
	printf '%s\n' "tunnel invoked"
	;;
*)
	echo "unexpected ssh invocation: $*" >&2
	exit 2
	;;
esac
EOF
	chmod +x "$fake_bin/ssh"

	local output
	output=$(PATH="$fake_bin:$PATH" USER=developer BCM_CERT_PATH="$cert_file" BCM_KEY_PATH="$key_file" \
		"$SCRIPT" --jump-host jump.example.com --bcm-host bcm-head.example.com)

	assert_contains "$output" "Starting SSH tunnel: localhost:8090 -> bcm-head.example.com:8081"
	assert_contains "$output" "tunnel invoked"
}

test_missing_bcm_host_fails_before_ssh() {
	local output
	if output=$(USER=developer BCM_CERT_PATH="$TEST_ROOT/cert" BCM_KEY_PATH="$TEST_ROOT/key" \
		"$SCRIPT" --jump-host jump.example.com --no-tunnel 2>&1); then
		fail "expected a missing BCM host to fail"
	fi
	assert_contains "$output" "--bcm-host is required"
}

test_help_describes_generic_inputs() {
	local output
	output=$("$SCRIPT" --help)
	assert_contains "$output" "--jump-host"
	assert_contains "$output" "--bcm-host"
	assert_contains "$output" "BCM_CERT_PATH"
	assert_contains "$output" "BCM_KEY_PATH"
}

test_rejects_unsafe_bcm_host_before_ssh() {
	local fake_bin="$TEST_ROOT/unsafe-host-bin"
	mkdir -p "$fake_bin"
	cat >"$fake_bin/ssh" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "ssh should not run" >&2
exit 3
EOF
	chmod +x "$fake_bin/ssh"

	local output
	if output=$(PATH="$fake_bin:$PATH" USER=developer BCM_CERT_PATH="$TEST_ROOT/cert" BCM_KEY_PATH="$TEST_ROOT/key" \
		"$SCRIPT" --jump-host jump.example.com --bcm-host 'bcm.example.com; false' --no-tunnel 2>&1); then
		fail "expected an unsafe BCM host to fail"
	fi
	assert_contains "$output" "--bcm-host contains unsupported characters"
}

test_rejects_non_numeric_port_before_ssh() {
	local fake_bin="$TEST_ROOT/unsafe-port-bin"
	mkdir -p "$fake_bin"
	cat >"$fake_bin/ssh" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "ssh should not run" >&2
exit 3
EOF
	chmod +x "$fake_bin/ssh"

	local output
	if output=$(PATH="$fake_bin:$PATH" USER=developer BCM_CERT_PATH="$TEST_ROOT/cert" BCM_KEY_PATH="$TEST_ROOT/key" \
		"$SCRIPT" --jump-host jump.example.com --bcm-host bcm-head.example.com --port invalid --no-tunnel 2>&1); then
		fail "expected a non-numeric local port to fail"
	fi
	assert_contains "$output" "--port must be a number"
}

test_explicit_hosts_copy_certificates_without_starting_tunnel
test_copied_certificates_are_private
test_explicit_hosts_start_two_hop_tunnel
test_missing_bcm_host_fails_before_ssh
test_help_describes_generic_inputs
test_rejects_unsafe_bcm_host_before_ssh
test_rejects_non_numeric_port_before_ssh
