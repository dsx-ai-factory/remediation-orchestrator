// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type { ReactElement } from 'react'
import CodeBlock from '@theme/CodeBlock'

import composeFile from '@site/static/docker-compose.yml?raw'

export default function ComposeBlock(): ReactElement {
    return (
        <CodeBlock language="yaml" title="docker-compose.yml">
            {composeFile}
        </CodeBlock>
    )
}
