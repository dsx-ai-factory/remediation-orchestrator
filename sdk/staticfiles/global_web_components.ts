// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Import custom overrides BEFORE @nvidia-elements/core bundle to take precedence
import './global_web_components/maestro_empty_state/define'
import '@nvidia-elements/core/bundles/index.js'

import '@nvidia-elements/code/codeblock/languages/bash.js'
import '@nvidia-elements/code/codeblock/languages/css.js'
import '@nvidia-elements/code/codeblock/languages/go.js'
import '@nvidia-elements/code/codeblock/languages/html.js'
import '@nvidia-elements/code/codeblock/languages/javascript.js'
import '@nvidia-elements/code/codeblock/languages/json.js'
import '@nvidia-elements/code/codeblock/languages/markdown.js'
import '@nvidia-elements/code/codeblock/languages/python.js'
import '@nvidia-elements/code/codeblock/languages/toml.js'
import '@nvidia-elements/code/codeblock/languages/typescript.js'
import '@nvidia-elements/code/codeblock/languages/xml.js'
import '@nvidia-elements/code/codeblock/languages/yaml.js'

import '@nvidia-elements/code/codeblock/define.js'

import { initEnvColor } from './env_color'
initEnvColor()

// Reveal the page once all deferred/module scripts have executed and the DOM is fully built.
// DOMContentLoaded fires after every <script type="module"> has run, so lazily-initialized
// charts (and other module-script DOM) are in place before the opacity transition.
document.addEventListener('DOMContentLoaded', function () {
    document.body.classList.remove('opacity-0')
    requestAnimationFrame(function () {
        document.dispatchEvent(new CustomEvent('maestro:ready'))
    })
})
