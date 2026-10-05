// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import tts from './tiny_timeline'
import tzc from './tz_controls'
import kc from './kui_combobox'
import et from './expanded_timeline'
import tb from './temporal_button'
import fs from './file_size'
import te from './tag_editor'
import mssst from './maestro_slurm_scontrol_state_tag'
import mtst from './maestro_ticket_status_tag'
import mtemst from './maestro_temporal_status_tag'
import matt from './maestro_agent_tool_tag'
import mac from './maestro_agent_choice'
import mc from './maestro_clamp'
import msnit from './maestro_system_node_id_tag'
import mg from './maestro_global'
import registerCustomIcons from './custom-icons'
import es from './environment_switcher'
import rh from './rack_heatmap'
import registerWaffleChart from './waffle_chart'
import registerTimeRangePicker from './time_range_picker'
import registerMaestroLatestScriptTag from './maestro_latest_script_tag'
import registerSlurmBulkActions from './slurm_bulk_actions'
import registerTenantSwitcher from './tenant_switcher'
import * as amplitude from '@amplitude/analytics-browser'
import { ampli } from './ampli'

const amplitudeApiKey = document.querySelector<HTMLMetaElement>(
    'meta[name="amplitude-api-key"]'
)?.content
if (amplitudeApiKey) {
    ampli.load({
        client: {
            apiKey: amplitudeApiKey,
            configuration: {
                autocapture: {
                    pageViews: true,
                    sessions: true,
                    formInteractions: true,
                    fileDownloads: true,
                    elementInteractions: true,
                },
            },
        },
    })

    const userId = document.querySelector<HTMLMetaElement>(
        'meta[name="maestro-user-id"]'
    )?.content
    if (userId) {
        ampli.identify(userId)
    }
} else {
    ampli.load({
        disabled: true,
        client: { instance: amplitude.createInstance() }, // create an instance that does nothing when key is not set
    })
}

mg()
registerCustomIcons()
tts()
tzc()
kc()
et()
tb()
fs()
te()
mssst()
mtst()
mtemst()
matt()
mac()
mc()
msnit()
es()
rh()
registerWaffleChart()
registerTimeRangePicker()
registerMaestroLatestScriptTag()
registerSlurmBulkActions()
registerTenantSwitcher()
