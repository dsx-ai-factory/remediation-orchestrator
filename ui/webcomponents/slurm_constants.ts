// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Shared Slurm state constants and utilities
// Taken from https://slurm.schedmd.com/scontrol.html#OPT_State_2

import type { ElementsTagColor } from './types'

export type SlurmStateConfig = {
    type: 'state' | 'flag'
    color: ElementsTagColor
    label: string
    description: string
}

export const SLURM_STATE_DEFAULT: SlurmStateConfig = {
    type: 'state',
    color: 'gray-slate',
    label: 'UNKNOWN',
    description: 'Unrecognized Slurm state or flag.',
}

export const SLURM_STATE_MAP: Record<string, SlurmStateConfig> = {
    // =========================================================================
    // States
    // =========================================================================
    ALLOCATED: {
        type: 'state',
        color: 'green-grass',
        label: 'ALLOCATED',
        description:
            'Indicates that the node has all CPUs allocated to job(s) running on the node.',
    },
    DOWN: {
        type: 'state',
        color: 'red-cardinal',
        label: 'DOWN',
        description:
            'The node does not have any running jobs and is unavailable for new work.',
    },
    ERROR: {
        type: 'state',
        color: 'red-cardinal',
        label: 'ERROR',
        description:
            'The node is in an error state. Consult the logs for more information about what caused this state.',
    },
    FUTURE: {
        type: 'state',
        color: 'gray-slate',
        label: 'FUTURE',
        description:
            'The node is currently not fully configured, but expected to be available at some point in the indefinite future for use.',
    },
    IDLE: {
        type: 'state',
        color: 'blue-cobalt',
        label: 'IDLE',
        description:
            'Indicates that the node is available for work but does not currently have any jobs assigned to it.',
    },
    MIXED: {
        type: 'state',
        color: 'purple-lavender',
        label: 'MIXED',
        description:
            'Indicates that the node is in multiple states. For instance if only part of the node is ALLOCATED and the rest of the node is IDLE the state will be MIXED.',
    },
    UNKNOWN: {
        type: 'state',
        color: 'orange-pumpkin',
        label: 'UNKNOWN',
        description:
            'The node has not yet registered with the controller and its state is not known.',
    },

    // =========================================================================
    // Flags
    // =========================================================================
    CLOUD: {
        type: 'flag',
        color: 'gray-slate',
        label: 'CLOUD',
        description:
            'Indicates that the node is configured as a cloud node, to be brought up on demand, but not currently running.',
    },
    COMPLETING: {
        type: 'flag',
        color: 'gray-slate',
        label: 'COMPLETING',
        description:
            'Indicates that the only job on the node or that all jobs on the node are in the process of completing.',
    },
    DRAIN: {
        type: 'flag',
        color: 'red-tomato',
        label: 'DRAIN',
        description:
            'The node is not accepting any new jobs and any currently running jobs will complete.',
    },
    DYNAMIC: {
        type: 'flag',
        color: 'gray-slate',
        label: 'DYNAMIC',
        description:
            'Slurm allows you to define multiple types of nodes in a FUTURE state. When starting slurmd on a node you can specify the -F flag to have the node match and use an existing definition in your slurm.conf file. The DYNAMIC state indicates that the node was started as a Dynamic Future node.',
    },
    INVALID_REG: {
        type: 'flag',
        color: 'gray-slate',
        label: 'INVALID_REG',
        description:
            'The node did not register correctly with the controller. This happens when a node registers with less resources than configured in the slurm.conf file. The node will clear from this state with a valid registration (i.e. a slurmd restart is required).',
    },
    MAINTENANCE: {
        type: 'flag',
        color: 'yellow-nova',
        label: 'MAINTENANCE',
        description:
            'The node is currently in a reservation that includes the maintenance flag.',
    },
    NOT_RESPONDING: {
        type: 'flag',
        color: 'gray-slate',
        label: 'NOT_RESPONDING',
        description: 'Node is not responding.',
    },
    PERFCTRS: {
        type: 'flag',
        color: 'gray-slate',
        label: 'PERFCTRS',
        description:
            'Indicates that Network Performance Counters associated with this node are in use, rendering this node as not usable for any other jobs.',
    },
    POWER_DOWN: {
        type: 'flag',
        color: 'gray-slate',
        label: 'POWER_DOWN',
        description: 'Node is pending power down.',
    },
    POWERED_DOWN: {
        type: 'flag',
        color: 'gray-slate',
        label: 'POWERED_DOWN',
        description:
            'Node is currently powered down and not capable of running any jobs.',
    },
    POWERING_DOWN: {
        type: 'flag',
        color: 'gray-slate',
        label: 'POWERING_DOWN',
        description: 'Node is in the process of powering down.',
    },
    POWERING_UP: {
        type: 'flag',
        color: 'gray-slate',
        label: 'POWERING_UP',
        description: 'Node is in the process of powering up.',
    },
    PLANNED: {
        type: 'flag',
        color: 'green-grass',
        label: 'PLANNED',
        description:
            'The node is earmarked for a job that will start in the future.',
    },
    REBOOT_ISSUED: {
        type: 'flag',
        color: 'gray-slate',
        label: 'REBOOT_ISSUED',
        description:
            'A reboot request has been sent to the agent configured to handle this request.',
    },
    REBOOT_REQUESTED: {
        type: 'flag',
        color: 'gray-slate',
        label: 'REBOOT_REQUESTED',
        description:
            "A request to reboot this node has been made, but hasn't been handled yet.",
    },
    RESERVED: {
        type: 'flag',
        color: 'gray-slate',
        label: 'RESERVED',
        description:
            'Indicates the node is in an advanced reservation and not generally available.',
    },
}

/** Get the color for a Slurm state, with fallback to gray-slate */
export function getSlurmStateColor(state: string): ElementsTagColor {
    return SLURM_STATE_MAP[state]?.color ?? SLURM_STATE_DEFAULT.color
}

/** Get the full config for a Slurm state */
export function getSlurmStateConfig(state: string): SlurmStateConfig {
    return (
        SLURM_STATE_MAP[state] ?? {
            ...SLURM_STATE_DEFAULT,
            label: state || SLURM_STATE_DEFAULT.label,
        }
    )
}
