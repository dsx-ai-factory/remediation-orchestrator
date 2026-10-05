#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

# Copies BCM client certificates through an SSH jump host, then starts a
# two-hop tunnel to the BCM API on the head node.

set -euo pipefail

JUMP_USER="${USER:-}"
JUMP_HOST=""
BCM_HOST=""
LOCAL_PORT="8090"
BCM_REMOTE_PORT="8081"
RUN_TUNNEL=1

usage() {
	cat <<'EOF'
Usage: bcm_tunnel.sh [options]
  -u, --jump-user USER  SSH user for the jump host (default: $USER)
  -j, --jump-host HOST  SSH jump host (required)
  -b, --bcm-host HOST   BCM head node reachable from the jump host (required)
  -p, --port PORT       Local port for the tunnel (default: 8090)
  --no-tunnel           Copy certificates without starting the tunnel
  --help                Show this help

Environment:
  BCM_CERT_PATH         Local destination for the BCM client certificate
  BCM_KEY_PATH          Local destination for the BCM client certificate key
EOF
}

while [[ $# -gt 0 ]]; do
	case "$1" in
	-u | --user | --jump-user)
		JUMP_USER="$2"
		shift 2
		;;
	-j | -h | --host | --jump-host)
		JUMP_HOST="$2"
		shift 2
		;;
	-b | --bcm-host)
		BCM_HOST="$2"
		shift 2
		;;
	-p | --port)
		LOCAL_PORT="$2"
		shift 2
		;;
	--no-tunnel)
		RUN_TUNNEL=0
		shift
		;;
	--help)
		usage
		exit 0
		;;
	*)
		echo "Unknown option: $1" >&2
		usage >&2
		exit 1
		;;
	esac
done

if [[ -z "$JUMP_USER" ]]; then
	echo "Error: --jump-user is required when USER is unset." >&2
	exit 1
fi
if [[ -z "$JUMP_HOST" ]]; then
	echo "Error: --jump-host is required." >&2
	exit 1
fi
if [[ -z "$BCM_HOST" ]]; then
	echo "Error: --bcm-host is required." >&2
	exit 1
fi
if [[ ! "$BCM_HOST" =~ ^[[:alnum:]][[:alnum:].:_-]*$ ]]; then
	echo "Error: --bcm-host contains unsupported characters." >&2
	exit 1
fi
if [[ ! "$LOCAL_PORT" =~ ^[0-9]+$ ]]; then
	echo "Error: --port must be a number." >&2
	exit 1
fi
if [[ -z "${BCM_CERT_PATH:-}" || -z "${BCM_KEY_PATH:-}" ]]; then
	echo "Error: BCM_CERT_PATH and BCM_KEY_PATH must be set to local certificate destinations." >&2
	exit 1
fi

jump_target="${JUMP_USER}@${JUMP_HOST}"

run_on_jump() {
	ssh -o BatchMode=yes -o ConnectTimeout=10 "$jump_target" "$@"
}

echo "Copying BCM client certificates from ${BCM_HOST}..."
run_on_jump "ssh -o StrictHostKeyChecking=accept-new root@${BCM_HOST} cat /root/.cm/admin.pem" >"$BCM_CERT_PATH"
run_on_jump "ssh -o StrictHostKeyChecking=accept-new root@${BCM_HOST} cat /root/.cm/admin.key" >"$BCM_KEY_PATH"
echo "Copied admin.pem -> $BCM_CERT_PATH and admin.key -> $BCM_KEY_PATH"

if [[ "$RUN_TUNNEL" -eq 0 ]]; then
	echo "BCM head node: $BCM_HOST (--no-tunnel: not starting tunnel)"
	exit 0
fi

echo "Starting SSH tunnel: localhost:${LOCAL_PORT} -> ${BCM_HOST}:${BCM_REMOTE_PORT}"
echo "Press Ctrl+C to stop the tunnel."

exec ssh -L "${LOCAL_PORT}:localhost:${LOCAL_PORT}" -t "$jump_target" \
	"ssh -o StrictHostKeyChecking=accept-new -L ${LOCAL_PORT}:localhost:${BCM_REMOTE_PORT} -N root@${BCM_HOST}"
