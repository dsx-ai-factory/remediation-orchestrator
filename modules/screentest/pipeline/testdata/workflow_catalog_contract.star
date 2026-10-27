# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Synthetic source fixture pins workflow registration independently of Go constants.

def pipeline_main_live():
    pass

pipeline_wf = register_workflow(pipeline_main_live)
