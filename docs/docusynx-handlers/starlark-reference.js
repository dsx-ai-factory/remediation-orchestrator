// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

function text(value, marks) {
    return {
        type: 'text',
        value,
        ...(marks ? { marks } : {}),
    }
}

function paragraph(value) {
    return {
        type: 'paragraph',
        inlines: [text(value)],
    }
}

function signatureParagraph(signature, type) {
    return {
        type: 'paragraph',
        inlines: [
            text(signature, ['code']),
            ...(type ? [text(` — ${type}`)] : []),
        ],
    }
}

function requiredString(props, name) {
    const value = props[name]
    if (typeof value !== 'string' || value.length === 0) {
        throw new Error(`StarlarkReference requires ${name}`)
    }
    return value
}

function findNamed(values, name, label) {
    const value = values.find(function findValue(candidate) {
        return candidate.name === name
    })
    if (!value) {
        throw new Error(`Unknown Starlark ${label} ${name}`)
    }
    return value
}

function findModule(reference, name) {
    return findNamed(
        [...reference.coreModules, ...(reference.maestroModules ?? [])],
        name,
        'module'
    )
}

function findMaestroType(reference, name) {
    const modules = [
        reference.maestroGlobals,
        ...(reference.maestroModules ?? []),
    ]
    for (const module of modules) {
        const type = (module.types ?? []).find(function findType(candidate) {
            return candidate.name === name
        })
        if (type) {
            return type
        }
    }
    throw new Error(`Unknown Starlark type ${name}`)
}

function genericBlocks(doc, prefix) {
    const signature = prefix ? `${prefix}.${doc.name}` : doc.name
    return [signatureParagraph(signature, doc.type), paragraph(doc.doc)]
}

function docList(label, docs) {
    if (docs.length === 0) {
        return []
    }
    return [
        {
            type: 'heading',
            level: 3,
            inlines: [text(label)],
        },
        {
            type: 'list',
            ordered: false,
            items: docs.map(function transformDoc(doc) {
                const optional = doc.optional ? '?' : ''
                return [
                    {
                        type: 'paragraph',
                        inlines: [
                            text(`${doc.name}${optional}`, ['code']),
                            text(` — ${doc.type}: ${doc.doc}`),
                        ],
                    },
                ]
            }),
        },
    ]
}

function functionBlocks(fn, prefix) {
    const prefixText = prefix ? `${prefix}.` : ''
    const params = (fn.params ?? [])
        .map(function renderParam(param) {
            return `${param.name}${param.optional ? '?' : ''}`
        })
        .join(', ')
    const signature = `${prefixText}${fn.name}(${params})`
    return [
        signatureParagraph(signature),
        paragraph(fn.doc),
        ...docList('Parameters', fn.params ?? []),
        ...docList('Returns', fn.returns ?? []),
    ]
}

async function transformStarlarkReference(context) {
    const reference = JSON.parse(
        await context.readSiteFile('static/data/starlark-reference.json')
    )
    const view = requiredString(context.props, 'view')
    const name = requiredString(context.props, 'name')

    switch (view) {
        case 'language-constant': {
            const symbol = findNamed(
                reference.language.constants,
                name,
                'constant'
            )
            return [
                signatureParagraph(
                    symbol.signature ?? symbol.name,
                    symbol.type
                ),
                paragraph(symbol.description),
            ]
        }
        case 'language-function': {
            const symbol = findNamed(
                reference.language.functions,
                name,
                'function'
            )
            return [
                signatureParagraph(
                    symbol.signature ?? symbol.name,
                    symbol.type
                ),
                paragraph(symbol.description),
            ]
        }
        case 'language-type-method': {
            const typeName = requiredString(context.props, 'typeName')
            const type = findNamed(reference.language.types, typeName, 'type')
            const symbol = findNamed(type.methods, name, 'method')
            return [
                signatureParagraph(
                    symbol.signature ?? symbol.name,
                    symbol.type
                ),
                paragraph(symbol.description),
            ]
        }
        case 'module-constant': {
            const module = findModule(
                reference,
                requiredString(context.props, 'moduleName')
            )
            return genericBlocks(
                findNamed(module.constants ?? [], name, 'constant'),
                module.name
            )
        }
        case 'module-function': {
            const module = findModule(
                reference,
                requiredString(context.props, 'moduleName')
            )
            return functionBlocks(
                findNamed(module.functions ?? [], name, 'function'),
                module.name
            )
        }
        case 'maestro-function':
            return functionBlocks(
                findNamed(
                    reference.maestroGlobals.functions ?? [],
                    name,
                    'function'
                )
            )
        case 'maestro-type-attribute': {
            const type = findMaestroType(
                reference,
                requiredString(context.props, 'typeName')
            )
            return genericBlocks(
                findNamed(type.attributes ?? [], name, 'attribute'),
                type.name
            )
        }
        case 'maestro-type-method': {
            const type = findMaestroType(
                reference,
                requiredString(context.props, 'typeName')
            )
            return functionBlocks(
                findNamed(type.functions ?? [], name, 'method'),
                type.name
            )
        }
        default:
            throw new Error(`Unknown Starlark reference view ${view}`)
    }
}

module.exports = {
    transform: transformStarlarkReference,
}
