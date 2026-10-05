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

set -euo pipefail

if [[ $# -ne 1 ]]; then
	echo "usage: $0 <local-minislurm-image>" >&2
	exit 2
fi

readonly image="$1"
readonly resource_prefix="minislurm-source-smoke-${BASHPID:-$$}"
readonly network="${resource_prefix}-network"
readonly munge_volume="${resource_prefix}-munge"
readonly slurm_volume="${resource_prefix}-slurm"
readonly controller="${resource_prefix}-controller"
readonly worker="${resource_prefix}-worker-1"

cleanup() {
	docker rm --force "${worker}" "${controller}" >/dev/null 2>&1 || true
	docker network rm "${network}" >/dev/null 2>&1 || true
	docker volume rm --force "${munge_volume}" "${slurm_volume}" >/dev/null 2>&1 || true
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

docker image inspect "${image}" >/dev/null
docker network create "${network}" >/dev/null
docker volume create "${munge_volume}" >/dev/null
docker volume create "${slurm_volume}" >/dev/null

SECONDS=0
docker run --detach \
	--name "${controller}" \
	--hostname controller \
	--network "${network}" \
	--network-alias controller \
	--add-host host.docker.internal:host-gateway \
	--volume "${munge_volume}:/etc/munge" \
	--volume "${slurm_volume}:/etc/slurm" \
	"${image}" >/dev/null

controller_ready=false
for _ in $(seq 1 240); do
	if docker exec "${controller}" pgrep -x munged >/dev/null 2>&1 &&
		docker exec "${controller}" pgrep -x slurmctld >/dev/null 2>&1; then
		controller_ready=true
		break
	fi
	sleep 1
done
if [[ "${controller_ready}" != true ]]; then
	docker logs "${controller}"
	echo "controller did not become ready" >&2
	exit 1
fi

docker run --detach \
	--name "${worker}" \
	--hostname worker-1 \
	--network "${network}" \
	--network-alias worker-1 \
	--add-host host.docker.internal:host-gateway \
	--volume "${munge_volume}:/etc/munge" \
	--volume "${slurm_volume}:/etc/slurm:ro" \
	"${image}" >/dev/null

cluster_ready=false
state=""
for _ in $(seq 1 240); do
	state="$(docker exec "${controller}" sinfo --noheader --Node --format='%N %T' 2>/dev/null || true)"
	if grep -Eq '^worker-1 +idle$' <<<"${state}"; then
		cluster_ready=true
		break
	fi
	sleep 1
done
if [[ "${cluster_ready}" != true ]]; then
	docker logs "${controller}"
	docker logs "${worker}"
	echo "worker did not become idle; last state: ${state}" >&2
	exit 1
fi

echo "MiniSlurm ready in ${SECONDS}s"
docker exec "${controller}" sinfo --noheader --Node --format='%N %T'
docker exec "${controller}" srun -N1 hostname
