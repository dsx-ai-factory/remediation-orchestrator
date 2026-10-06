// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

export type ModalButton = {
    label: string
    color?: 'brand' | 'danger' | 'warning' | 'neutral'
    value: string
}

export type DisplayModalOptions<T = void> = {
    title: string
    content?: string
    formContent?: string
    showSubmitErrors?: boolean
    isSubmitEnabled?: (form: Record<string, string>) => boolean
    buttons?: ModalButton[]
    cancelLabel?: string
    onSubmit?: (form: Record<string, string>) => Promise<T>
}

export type ModalResult<T = void> = {
    confirmed: boolean
    form: Record<string, string>
    result?: T
}

export type DisplayModal = <T = void>(
    options: DisplayModalOptions<T>
) => Promise<ModalResult<T>>
