# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

# Source-built, disposable development fixture. No prebuilt MiniSlurm image.
FROM ubuntu:24.04@sha256:008173c23f95b170204355c12626cb5a965d779a7e1283b09e9cffbb1bf33ca3 AS base

# Bootstrap HTTPS before Ubuntu's ca-certificates package is installed. BuildKit
# verifies this dated Mozilla CA bundle, which that package replaces below.
ADD --chmod=644 --checksum=sha256:a41b5d356aea97a529fe27e0f7316d2f9d946d75927476cf9cf1b90637d00505 https://curl.se/ca/cacert-2026-09-25.pem /etc/ssl/certs/ca-certificates.crt

# Address the dated archive directly rather than selecting it from live indexes.
# APT verifies the signed archive metadata and package hashes on both platforms.
RUN chmod 755 /etc/ssl /etc/ssl/certs && \
    printf 'Types: deb\nURIs: https://snapshot.ubuntu.com/ubuntu/20260929T000000Z\nSuites: noble noble-updates noble-security\nComponents: main universe restricted multiverse\nSigned-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg\n' > /etc/apt/sources.list.d/ubuntu.sources && \
    printf 'APT::Get::Assume-Yes "true";\nAcquire::https::CaInfo "/etc/ssl/certs/ca-certificates.crt";\n' > /etc/apt/apt.conf.d/90minislurm
ENV DEBIAN_FRONTEND=noninteractive

FROM base AS builder
ARG SLURM_VERSION=24.11.6
ARG SLURM_SHA256=0614760306dfbd67eb76a31ed7a49e853fe3cdb48ca28ccdbe699c2e0db05a16
ARG PYXIS_COMMIT=c908f63181e78d6b71a30d71f816009a8709c917
ARG PYXIS_SHA256=8da2e6bee55e54538ff27d01e15cbeca511ae44dd2d3e08eb5c75cd152b9eb82

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates curl build-essential fakeroot devscripts equivs debhelper
WORKDIR /slurm_install
RUN curl -fSL -o slurm.tar.bz2 "https://download.schedmd.com/slurm/slurm-${SLURM_VERSION}.tar.bz2" && \
    echo "${SLURM_SHA256}  slurm.tar.bz2" | sha256sum -c - && \
    tar -xjf slurm.tar.bz2 && \
    cd "slurm-${SLURM_VERSION}" && mk-build-deps -i debian/control
# Use the interpreter, not Perl's emulated script path, for shebang rewriting.
RUN sed -i 's|doit(\$^X,|doit('\''/usr/bin/perl'\'',|' /usr/bin/dh_perl && \
    cd "slurm-${SLURM_VERSION}" && debuild --no-lintian -b -uc -us
RUN apt-get install -y ./*.deb && \
    curl -fSL -o pyxis.tar.gz "https://codeload.github.com/NVIDIA/pyxis/tar.gz/${PYXIS_COMMIT}" && \
    echo "${PYXIS_SHA256}  pyxis.tar.gz" | sha256sum -c - && \
    mkdir /tmp/pyxis && tar -xzf pyxis.tar.gz -C /tmp/pyxis --strip-components=1 && \
    cd /tmp/pyxis && make orig && make deb && \
    cp ../nvslurm-plugin-pyxis_*_*.deb /slurm_install/

FROM base
RUN apt-get update && apt-get install -y --no-install-recommends \
    munge openssh-server curl ca-certificates sudo jq procps iproute2 \
    gnupg fuse-overlayfs squashfuse mariadb-server

# Signed public package repository; select all toolkit components explicitly.
ARG TOOLKIT_VERSION=1.17.8-1
RUN curl -fsSL https://nvidia.github.io/libnvidia-container/gpgkey | \
    gpg --dearmor -o /usr/share/keyrings/nvidia-container-toolkit.gpg && \
    printf 'deb [signed-by=/usr/share/keyrings/nvidia-container-toolkit.gpg] https://nvidia.github.io/libnvidia-container/stable/deb/$(ARCH) /\n' \
    > /etc/apt/sources.list.d/nvidia-container-toolkit.list && \
    apt-get update && apt-get install -y \
    "nvidia-container-toolkit=${TOOLKIT_VERSION}" "nvidia-container-toolkit-base=${TOOLKIT_VERSION}" \
    "libnvidia-container-tools=${TOOLKIT_VERSION}" "libnvidia-container1=${TOOLKIT_VERSION}"

RUN arch="$(dpkg --print-architecture)" && \
    case "$arch" in \
      amd64) enroot_sha=28c3e25d0e29f2a044b121cfa729fdc51601c16707937f72fce3b2e2502f6d36; \
             caps_sha=6a70b1cada238fe329ee83f50c6df775513d4977f1bc5aea248bb8d327bdc874 ;; \
      arm64) enroot_sha=e3513c77585f6958f3541a9e0b5055acf9c1fbc69c43b70388c21b11025beead; \
             caps_sha=68612e086c68d733438310e1d31a7f715f0cfd1ed6d3a099db23ad91a64fd093 ;; \
      *) echo "unsupported architecture: $arch" >&2; exit 1 ;; \
    esac && \
    curl -fSL -o /tmp/enroot.deb "https://github.com/NVIDIA/enroot/releases/download/v3.5.0/enroot_3.5.0-1_${arch}.deb" && \
    curl -fSL -o /tmp/enroot-caps.deb "https://github.com/NVIDIA/enroot/releases/download/v3.5.0/enroot+caps_3.5.0-1_${arch}.deb" && \
    echo "$enroot_sha  /tmp/enroot.deb" | sha256sum -c - && \
    echo "$caps_sha  /tmp/enroot-caps.deb" | sha256sum -c - && \
    apt-get install -y /tmp/enroot.deb /tmp/enroot-caps.deb && rm /tmp/enroot*.deb

COPY --from=builder /slurm_install/*.deb /slurm_install/
RUN apt-get install -y /slurm_install/*.deb && \
    mkdir -p /etc/slurm/plugstack.conf.d && \
    ln -s /usr/share/pyxis/pyxis.conf /etc/slurm/plugstack.conf.d/pyxis.conf && \
    printf 'include /etc/slurm/plugstack.conf.d/*\n' > /etc/slurm/plugstack.conf && \
    rm -rf /slurm_install /var/lib/apt/lists/*

RUN groupadd -g 1001 slurm && useradd -u 1001 -g 1001 slurm && \
    mkdir -p /var/spool/slurm/ctld /var/spool/slurm/d /var/log/slurm /var/run/slurmdbd /run/sshd && \
    chown -R slurm:slurm /var/spool/slurm /var/log/slurm /var/run/slurmdbd && \
    echo 'root:minislurm' | chpasswd && \
    printf 'PermitRootLogin yes\nPasswordAuthentication yes\n' > /etc/ssh/sshd_config.d/minislurm.conf && \
    rm -f /etc/ssh/ssh_host_* /etc/munge/munge.key

COPY slurm.conf cgroup.conf slurmdbd.local.conf /etc/slurm/
RUN mv /etc/slurm/slurmdbd.local.conf /etc/slurm/slurmdbd.conf && \
    chown slurm:slurm /etc/slurm/slurmdbd.conf && chmod 600 /etc/slurm/slurmdbd.conf
COPY entrypoint-local.sh /entrypoint-local.sh
RUN chmod +x /entrypoint-local.sh
ENTRYPOINT ["/entrypoint-local.sh"]
