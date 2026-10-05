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

# A controller and its workers share only the configuration and Munge volumes.
# SSH host keys are generated per container, never baked into the image.
ssh-keygen -A
if [[ "$HOSTNAME" == controller ]]; then
	if [[ ! -f /etc/munge/munge.key ]]; then
		dd if=/dev/urandom bs=1 count=1024 of=/etc/munge/munge.key status=none
	fi
	sed -i 's/^SlurmctldHost=.*/SlurmctldHost=controller/' /etc/slurm/slurm.conf
else
	for _ in $(seq 1 120); do
		[[ -f /etc/munge/munge.key ]] && break
		sleep 1
	done
	[[ -f /etc/munge/munge.key ]] || {
		echo 'Munge key not available' >&2
		exit 1
	}
fi
chown munge:munge /etc/munge/munge.key
chmod 400 /etc/munge/munge.key
service munge start
service ssh start

if [[ "$HOSTNAME" == controller ]]; then
	mkdir -p /run/mysqld
	chown mysql:mysql /run/mysqld
	service mariadb start
	for _ in $(seq 1 30); do
		mariadb -e 'SELECT 1' >/dev/null 2>&1 && break
		sleep 1
	done
	mariadb -e "CREATE USER IF NOT EXISTS 'slurm'@'localhost' IDENTIFIED BY 'slurm';
CREATE DATABASE IF NOT EXISTS slurm_acct_db;
GRANT ALL ON slurm_acct_db.* TO 'slurm'@'localhost';"
	slurmdbd
	for _ in $(seq 1 30); do
		ss -tln | grep -q ':6819' && break
		sleep 1
	done
	ss -tln | grep -q ':6819' || {
		echo 'Accounting service not ready' >&2
		exit 1
	}
	slurmctld
	sacctmgr -i add cluster test
	sacctmgr -i add account default
	sacctmgr -i add user root account=default
	touch /var/log/slurm/slurmctld.log /var/log/slurm/slurmdbd.log
	exec tail -F /var/log/slurm/slurmctld.log /var/log/slurm/slurmdbd.log
else
	# The launcher waits for the controller before creating workers.
	slurmd
	touch /var/log/slurm/slurmd.log
	exec tail -F /var/log/slurm/slurmd.log
fi
