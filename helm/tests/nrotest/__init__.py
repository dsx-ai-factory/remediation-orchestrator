# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Mark the shared helpers and fixtures for repository Helm tests as a package.

Test entrypoints import these modules through the ``nrotest`` namespace; this
marker performs no setup and is not part of the deployed application.
"""
