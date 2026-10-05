// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import type { ReactElement } from 'react'
import { usePluginData } from '@docusaurus/useGlobalData'

import styles from './styles.module.css'

type ReferenceView =
    | 'language-constant'
    | 'language-function'
    | 'language-type-method'
    | 'module-constant'
    | 'module-function'
    | 'maestro-function'
    | 'maestro-type-attribute'
    | 'maestro-type-method'

type LanguageSymbol = {
    name: string
    type?: string
    signature?: string
    description: string
}

type LanguageType = {
    name: string
    description: string
    methods: LanguageSymbol[]
}

type LanguageReference = {
    constants: LanguageSymbol[]
    functions: LanguageSymbol[]
    types: LanguageType[]
}

type GenericDoc = {
    name: string
    type: string
    doc: string
    optional?: boolean
}

type FunctionDoc = {
    name: string
    doc: string
    params?: GenericDoc[] | null
    returns?: GenericDoc[] | null
}

type TypeDoc = {
    name: string
    doc: string
    attributes?: GenericDoc[] | null
    functions?: FunctionDoc[] | null
}

type ModuleDoc = {
    name: string
    doc: string
    constants?: GenericDoc[] | null
    functions?: FunctionDoc[] | null
    types?: TypeDoc[] | null
}

type StarlarkReferenceData = {
    schemaVersion: number
    language: LanguageReference
    coreModules: ModuleDoc[]
    maestroModules: ModuleDoc[]
    maestroGlobals: ModuleDoc
}

type PluginData = {
    reference: StarlarkReferenceData
}

type StarlarkReferenceProps = {
    view: ReferenceView
    name?: string
    moduleName?: string
    typeName?: string
}

export function StarlarkReference({
    view,
    name,
    moduleName,
    typeName,
}: StarlarkReferenceProps): ReactElement {
    const reference = useReference()

    switch (view) {
        case 'language-constant':
            return (
                <LanguageSymbolDetail
                    symbol={findLanguageSymbol(
                        reference.language.constants,
                        name,
                        'constant'
                    )}
                />
            )
        case 'language-function':
            return (
                <LanguageSymbolDetail
                    symbol={findLanguageSymbol(
                        reference.language.functions,
                        name,
                        'function'
                    )}
                />
            )
        case 'language-type-method':
            return (
                <LanguageSymbolDetail
                    symbol={findLanguageSymbol(
                        findLanguageType(reference, typeName).methods,
                        name,
                        'method'
                    )}
                />
            )
        case 'module-constant': {
            const module = findModule(reference, moduleName)
            return (
                <GenericDetail
                    doc={findGenericDoc(
                        module.constants ?? [],
                        name,
                        'constant'
                    )}
                    prefix={module.name}
                />
            )
        }
        case 'module-function': {
            const module = findModule(reference, moduleName)
            return (
                <FunctionDetail
                    fn={findFunctionDoc(
                        module.functions ?? [],
                        name,
                        'function'
                    )}
                    prefix={module.name}
                />
            )
        }
        case 'maestro-function':
            return (
                <FunctionDetail
                    fn={findFunctionDoc(
                        reference.maestroGlobals.functions ?? [],
                        name,
                        'function'
                    )}
                />
            )
        case 'maestro-type-attribute': {
            const typeDoc = findMaestroType(reference, typeName)
            return (
                <GenericDetail
                    doc={findGenericDoc(
                        typeDoc.attributes ?? [],
                        name,
                        'attribute'
                    )}
                    prefix={typeDoc.name}
                />
            )
        }
        case 'maestro-type-method': {
            const typeDoc = findMaestroType(reference, typeName)
            return (
                <FunctionDetail
                    fn={findFunctionDoc(
                        typeDoc.functions ?? [],
                        name,
                        'method'
                    )}
                    prefix={typeDoc.name}
                />
            )
        }
    }

    throw new Error(`Unknown Starlark reference view ${view}`)
}

function useReference(): StarlarkReferenceData {
    const data = usePluginData('starlark-reference-data') as PluginData
    if (!data.reference) {
        throw new Error('Starlark reference data was not loaded')
    }
    return data.reference
}

function findLanguageSymbol(
    symbols: LanguageSymbol[],
    name: string | undefined,
    label: string
): LanguageSymbol {
    const symbolName = requiredName(name, 'name')
    const symbol = symbols.find(function findSymbol(candidate) {
        return candidate.name === symbolName
    })
    if (!symbol) {
        throw new Error(`Unknown Starlark ${label} ${symbolName}`)
    }
    return symbol
}

function findLanguageType(
    reference: StarlarkReferenceData,
    name: string | undefined
): LanguageType {
    const typeName = requiredName(name, 'typeName')
    const typeDoc = reference.language.types.find(function findType(type) {
        return type.name === typeName
    })
    if (!typeDoc) {
        throw new Error(`Unknown Starlark type ${typeName}`)
    }
    return typeDoc
}

function findModule(
    reference: StarlarkReferenceData,
    name: string | undefined
): ModuleDoc {
    const module = requiredName(name, 'moduleName')
    const moduleDoc = [
        ...reference.coreModules,
        ...(reference.maestroModules ?? []),
    ].find(function findModule(candidate) {
        return candidate.name === module
    })
    if (!moduleDoc) {
        throw new Error(`Unknown Starlark module ${module}`)
    }
    return moduleDoc
}

function findGenericDoc(
    docs: GenericDoc[],
    name: string | undefined,
    label: string
): GenericDoc {
    const docName = requiredName(name, 'name')
    const doc = docs.find(function findDoc(candidate) {
        return candidate.name === docName
    })
    if (!doc) {
        throw new Error(`Unknown Starlark ${label} ${docName}`)
    }
    return doc
}

function findFunctionDoc(
    docs: FunctionDoc[],
    name: string | undefined,
    label: string
): FunctionDoc {
    const docName = requiredName(name, 'name')
    const doc = docs.find(function findDoc(candidate) {
        return candidate.name === docName
    })
    if (!doc) {
        throw new Error(`Unknown Starlark ${label} ${docName}`)
    }
    return doc
}

function findMaestroType(
    reference: StarlarkReferenceData,
    name: string | undefined
): TypeDoc {
    const typeName = requiredName(name, 'typeName')
    const modules = [
        reference.maestroGlobals,
        ...(reference.maestroModules ?? []),
    ]
    for (const module of modules) {
        const typeDoc = (module.types ?? []).find(function findType(candidate) {
            return candidate.name === typeName
        })
        if (typeDoc) {
            return typeDoc
        }
    }
    throw new Error(`Unknown type ${typeName}`)
}

function requiredName(value: string | undefined, propName: string): string {
    if (!value) {
        throw new Error(`StarlarkReference requires ${propName}`)
    }
    return value
}

function LanguageSymbolDetail({
    symbol,
}: {
    symbol: LanguageSymbol
}): ReactElement {
    return (
        <div className={styles.memberBlock}>
            <SignatureLine
                signature={symbol.signature ?? symbol.name}
                type={symbol.type}
            />
            <p className={styles.memberDescription}>{symbol.description}</p>
        </div>
    )
}

function GenericDetail({
    doc,
    prefix,
}: {
    doc: GenericDoc
    prefix?: string
}): ReactElement {
    const signature = prefix ? `${prefix}.${doc.name}` : doc.name
    return (
        <div className={styles.memberBlock}>
            <SignatureLine signature={signature} type={doc.type} />
            <p className={styles.memberDescription}>{doc.doc}</p>
        </div>
    )
}

function FunctionDetail({
    fn,
    prefix,
}: {
    fn: FunctionDoc
    prefix?: string
}): ReactElement {
    return (
        <div className={styles.memberBlock}>
            <SignatureLine signature={formatFunctionSignature(fn, prefix)} />
            <p className={styles.memberDescription}>{fn.doc}</p>
            <DocRows label="Parameters" docs={fn.params ?? []} />
            <DocRows label="Returns" docs={fn.returns ?? []} />
        </div>
    )
}

function SignatureLine({
    signature,
    type,
}: {
    signature: string
    type?: string
}): ReactElement {
    return (
        <div className={styles.memberSignature}>
            <code>{signature}</code>
            {type && <TypeBadge type={type} />}
            <nve-copy-button
                className={styles.copyButton}
                value={signature}
                behavior-copy={true}
                container="flat"
                size="sm"
                title={`Copy ${signature}`}
            />
        </div>
    )
}

function TypeBadge({ type }: { type: string }): ReactElement {
    return (
        <nve-badge
            className={styles.typeBadge}
            color="gray-slate"
            container="flat"
        >
            {type}
        </nve-badge>
    )
}

function OptionalBadge(): ReactElement {
    return (
        <nve-badge
            className={styles.optionalBadge}
            color="gray-slate"
            container="flat"
        >
            optional
        </nve-badge>
    )
}

function DocRows({
    label,
    docs,
}: {
    label: string
    docs: GenericDoc[]
}): ReactElement | null {
    if (docs.length === 0) {
        return null
    }

    return (
        <div className={styles.docRows}>
            <div className={styles.docRowsLabel}>{label}</div>
            <div className={styles.docRowsBody}>
                {docs.map(function renderDoc(doc) {
                    return (
                        <div className={styles.docRow} key={doc.name}>
                            <span className={styles.docName}>
                                <code>
                                    {doc.name}
                                    {doc.optional ? '?' : ''}
                                </code>
                                {doc.optional && <OptionalBadge />}
                            </span>
                            <TypeBadge type={doc.type} />
                            <span>{doc.doc}</span>
                        </div>
                    )
                })}
            </div>
        </div>
    )
}

function formatFunctionSignature(
    fn: FunctionDoc,
    prefix: string | undefined
): string {
    const prefixText = prefix && prefix.length > 0 ? `${prefix}.` : ''
    const params = (fn.params ?? [])
        .map(function renderParam(param) {
            return `${param.name}${param.optional ? '?' : ''}`
        })
        .join(', ')
    return `${prefixText}${fn.name}(${params})`
}
