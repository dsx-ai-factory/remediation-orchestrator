// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import React, { useCallback, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import ReactDOM from 'react-dom/client'
import { WorkflowTimelineApp } from './script_workflow_timeline'
import '@nvidia-elements/monaco/editor/define.js'
import { get } from './object_utils'
import { getCallContext } from './repl_call_context'
import {
    isCompatibleCompletionType,
    resolveCompletionObject,
} from './repl_completions'

// --- Constants ---
const POLLING_INTERVAL_MS = 3000
const FORCE_POLL_TIMEOUT_MS = 15000
const COMPLETION_CACHE_TTL_MS = 60000
const VARIABLES_CACHE_TTL_MS = 5000
const SCRIPT_NAMES_CACHE_TTL_MS = 30000

// --- Autocomplete Cache ---
let completionCache = null
let cacheTimestamp = 0
const loadedModuleNames = new Set()
let variablesCache = null
let variablesCacheTimestamp = 0
let scriptNamesCache = null
let scriptNamesCacheTimestamp = 0
const scriptExportsCache = {}
let completionProviderRegistered = false
let completionErrors = []

function invalidateVariablesCache() {
    variablesCache = null
    variablesCacheTimestamp = 0
}

// --- Helper Functions ---
const parseJWT = (token) => {
    try {
        const base64Url = token.split('.')[1]
        const base64 = base64Url.replace(/-/g, '+').replace(/_/g, '/')
        const jsonPayload = decodeURIComponent(
            atob(base64)
                .split('')
                .map(function (c) {
                    return `%${`00${c.charCodeAt(0).toString(16)}`.slice(-2)}`
                })
                .join('')
        )
        return JSON.parse(jsonPayload)
    } catch (e) {
        console.error('Error parsing JWT:', e)
        return null
    }
}

const getJWTFromCookie = () => {
    const cookies = document.cookie.split(';')
    for (let i = 0; i < cookies.length; i++) {
        const cookie = cookies[i].trim()
        if (cookie.startsWith('nvproxyIdToken=')) {
            return cookie.substring('nvproxyIdToken='.length, cookie.length)
        }
    }
    return null
}

const getUserIdentifier = () => {
    const jwtToken = getJWTFromCookie()
    if (jwtToken) {
        const claims = parseJWT(jwtToken)
        if (claims && claims.email) {
            return claims.email
        }
        console.warn('JWT token found but no email claim present')
    }
    return 'local-dev'
}

const formatDuration = (seconds) => {
    if (seconds < 60) return `${seconds}s`
    const m = Math.floor(seconds / 60)
    const s = seconds % 60
    if (m < 60) return `${m}m ${s}s`
    const h = Math.floor(m / 60)
    return `${h}h ${m % 60}m`
}

// --- Starlark Autocomplete for Monaco ---
async function fetchCompletionData(workflowID) {
    const now = Date.now()

    if (!completionCache || now - cacheTimestamp > COMPLETION_CACHE_TTL_MS) {
        try {
            const response = await window.maestro.fetch(
                `/debug/repl/${workflowID}/completions`
            )
            if (!response.ok) {
                await setFetchError('module names', workflowID, response)
                completionCache = null
            }

            completionCache = await response.json()
            cacheTimestamp = now
            loadedModuleNames.clear()
            loadedModuleNames.add('')
        } catch (e) {
            completionErrors.push('Failed to fetch completions')
            completionCache = null
        }
    }

    if (
        !variablesCache ||
        now - variablesCacheTimestamp > VARIABLES_CACHE_TTL_MS
    ) {
        try {
            const response = await window.maestro.fetch(
                `/debug/repl/${workflowID}/variables`
            )
            if (!response.ok) {
                await setFetchError('variables', workflowID, response)
                variablesCache = null
            }
            variablesCache = await response.json()
            variablesCacheTimestamp = now
        } catch (e) {
            completionErrors.push('Failed to fetch variables')
            variablesCache = null
        }
    }
}

async function fetchScriptNames(workflowID) {
    const now = Date.now()
    if (
        !scriptNamesCache ||
        now - scriptNamesCacheTimestamp > SCRIPT_NAMES_CACHE_TTL_MS
    ) {
        try {
            const response = await window.maestro.fetch(
                `/debug/repl/${workflowID}/scripts`
            )
            if (!response.ok) {
                await setFetchError('script names', workflowID, response)
                scriptNamesCache = null
            }
            scriptNamesCache = await response.json()
            scriptNamesCacheTimestamp = now
        } catch (e) {
            completionErrors.push('Failed to fetch script names')
            scriptNamesCache = null
        }
    }
    return scriptNamesCache
}

async function fetchScriptExports(workflowID, scriptName) {
    if (scriptExportsCache[scriptName]) return scriptExportsCache[scriptName]
    try {
        const response = await window.maestro.fetch(
            `/debug/repl/${workflowID}/scripts/${encodeURIComponent(scriptName)}/exports`
        )
        if (!response.ok) {
            await setFetchError('script exports', scriptName, response)
            scriptExportsCache[scriptName] = []
            return []
        }

        const exports = await response.json()
        scriptExportsCache[scriptName] = exports
        return exports
    } catch (e) {
        completionErrors.push(`Error fetching script exports for ${scriptName}`)
        return []
    }
}

/**
 * generateErrorDoc is used to create a module documentation for a module that failed
 * to load completions. The module description will contain the error message.
 * @param {*} moduleName The name of the module to use for the error
 * @param {*} response a response object that we got from the server
 * @returns An empty completion document
 */
async function setFetchError(fetchType, name, response) {
    try {
        const errorResponse = await response.json()

        // an error should be in the format { "error": "error string" } when the
        // error is generated by writeJSONError on the server side. However, this
        // is not enforced.
        const errorString = get(errorResponse, 'error', response.statusText)
        completionErrors.push(
            `Failed to fetch ${fetchType} for ${name}: ${errorString}`
        )
    } catch (_) {
        // don't expose backend errors but only provide a generic error based on
        // the status text.
        completionErrors.push(
            `Failed to fetch ${fetchType} for ${name}: ${response.statusText}`
        )
    }
}

// Large modules arrive in pages. Each page's nextCursor depends on the previous
// response, so the pages are fetched recursively until none remains.
async function fetchModuleDocPages(workflowID, moduleName, cursor) {
    const response = await window.maestro.fetch(
        `/debug/repl/${workflowID}/completions/${encodeURIComponent(moduleName)}?cursor=${cursor}`
    )
    if (!response.ok) {
        await setFetchError('module completions', moduleName, response)
        return null
    }
    const page = await response.json()
    if (page.nextCursor === undefined) return page

    const rest = await fetchModuleDocPages(
        workflowID,
        moduleName,
        page.nextCursor
    )
    if (rest !== null) {
        return {
            ...page,
            constants: [...page.constants, ...rest.constants],
            functions: [...page.functions, ...rest.functions],
            types: [...page.types, ...rest.types],
            nextCursor: rest.nextCursor,
        }
    }
    return null
}

async function ensureModuleLoaded(workflowID, moduleName) {
    if (loadedModuleNames.has(moduleName)) return
    const index = completionCache
        ? completionCache.findIndex((m) => {
              return m.name === moduleName
          })
        : -1
    if (index === -1) return

    // moduleDoc is either a completion document or null
    const moduleDoc = await fetchModuleDocPages(workflowID, moduleName, 0)
    if (moduleDoc === null) {
        return
    }

    delete moduleDoc.nextCursor
    completionCache[index] = moduleDoc
    loadedModuleNames.add(moduleName)
}

// Walks the member path one step at a time; each step may need to load the
// module that defines the next type, so the steps run in sequence.
async function resolveDocumentedMembers(
    workflowID,
    modules,
    objectDoc,
    [memberName, ...remaining]
) {
    if (memberName === undefined) return objectDoc

    // Nested values expose their members through a registered type.
    const member = [
        ...(objectDoc.constants || []),
        ...(objectDoc.attributes || []),
    ].find((candidate) => {
        return candidate.name === memberName
    })
    if (!member) return null

    // Type names are prefixed with the module that defines them.
    await ensureModuleLoaded(workflowID, member.type.split('.')[0])
    const typeDoc = modules
        .flatMap((module) => {
            return module.types || []
        })
        .find((type) => {
            return type.name === member.type
        })
    if (!typeDoc) return null
    return resolveDocumentedMembers(workflowID, modules, typeDoc, remaining)
}

async function resolveDocumentedObject(workflowID, modules, path) {
    const [moduleName, ...members] = path.split('.')
    await ensureModuleLoaded(workflowID, moduleName)
    const moduleDoc = modules.find((module) => module.name === moduleName)
    if (!moduleDoc) return null

    return resolveDocumentedMembers(workflowID, modules, moduleDoc, members)
}

async function resolveDocumentedFunction(workflowID, modules, path) {
    const dot = path.lastIndexOf('.')
    const objectDoc = await resolveDocumentedObject(
        workflowID,
        modules,
        path.slice(0, dot)
    )
    return objectDoc?.functions.find((fn) => fn.name === path.slice(dot + 1))
}

/**
 * raiseError calls the provided callback function if there are errors and clears
 * the errors after the callback was called.
 * @param {*} onError callback function with the sig `(title, message) => void`.
 */
function raiseError(onError) {
    if (onError && completionErrors.length > 0) {
        const description = completionErrors.join(', ')
        onError('Encountered errors while fetching completions', description)
        completionErrors = []
    }
}

function registerStarlarkCompletions(monaco, workflowID, onError) {
    if (completionProviderRegistered) return
    completionProviderRegistered = true

    // Signature help: show function params as you type inside parens
    monaco.languages.registerSignatureHelpProvider('python', {
        signatureHelpTriggerCharacters: ['(', ','],
        provideSignatureHelp: async (model, position) => {
            await fetchCompletionData(workflowID)
            const modules = completionCache
            if (!modules) return null

            const call = getCallContext(
                model.getValue(),
                model.getOffsetAt(position)
            )
            if (!call) return null

            let fn
            if (call.name.includes('.')) {
                fn = await resolveDocumentedFunction(
                    workflowID,
                    modules,
                    call.name
                )
            } else {
                const builtins = modules.find((m) => m.name === '')
                fn = builtins?.functions.find((f) => f.name === call.name)
            }

            if (!fn) return null

            const activeParam = call.keyword
                ? fn.params.findIndex((p) => p.name === call.keyword)
                : call.positionalCount
            const params = fn.params.map((p) => ({
                label: p.optional ? `${p.name}=${p.type}` : p.name,
                documentation: p.doc,
            }))
            const sig = `${fn.name}(${fn.params.map((p) => (p.optional ? `${p.name}=${p.type}` : p.name)).join(', ')})`
            raiseError(onError)
            return {
                value: {
                    signatures: [
                        {
                            label: sig,
                            documentation: fn.doc,
                            parameters: params,
                        },
                    ],
                    activeSignature: 0,
                    activeParameter: Math.max(
                        0,
                        Math.min(activeParam, params.length - 1)
                    ),
                },
                dispose() {},
            }
        },
    })

    monaco.languages.registerCompletionItemProvider('python', {
        triggerCharacters: ['.', '(', ',', '"', ' '],
        provideCompletionItems: async (model, position, context) => {
            await fetchCompletionData(workflowID)
            const modules = completionCache
            if (!modules) return { suggestions: [] }

            const lineText = model.getLineContent(position.lineNumber)
            const col = position.column
            const textUntilPosition = lineText.substring(0, col - 1)
            if (
                context.triggerCharacter === ' ' &&
                !/,\s+$/.test(textUntilPosition)
            ) {
                return { suggestions: [] }
            }
            const wordInfo = model.getWordUntilPosition(position)
            const range = {
                startLineNumber: position.lineNumber,
                endLineNumber: position.lineNumber,
                startColumn: wordInfo.startColumn,
                endColumn: position.column,
            }

            // load() completion: script name (arg 1) or export name (arg 2)
            const loadMatch =
                textUntilPosition.match(/^\s*load\s*\(\s*$/) ||
                textUntilPosition.match(/^\s*load\s*\(\s*"[^"]*$/)
            if (loadMatch) {
                const names = await fetchScriptNames(workflowID)
                const quoted = textUntilPosition.match(
                    /^\s*load\s*\(\s*"([^"]*)$/
                )
                const prefix = quoted ? quoted[1] : ''
                const insertRange = {
                    startLineNumber: position.lineNumber,
                    endLineNumber: position.lineNumber,
                    startColumn: position.column - prefix.length,
                    endColumn: position.column,
                }
                raiseError(onError)
                return {
                    suggestions: (names || []).map((name) => ({
                        label: name,
                        kind: monaco.languages.CompletionItemKind.File,
                        detail: 'script',
                        insertText: name,
                        range: insertRange,
                    })),
                }
            }

            // load() second arg: export name from the named script
            const loadExportMatch = textUntilPosition.match(
                /^\s*load\s*\(\s*"([^"]+\.star)"\s*,\s*"([^"]*)$/
            )
            if (loadExportMatch) {
                const scriptName = loadExportMatch[1]
                const prefix = loadExportMatch[2]
                const exports = await fetchScriptExports(workflowID, scriptName)
                const insertRange = {
                    startLineNumber: position.lineNumber,
                    endLineNumber: position.lineNumber,
                    startColumn: position.column - prefix.length,
                    endColumn: position.column,
                }
                raiseError(onError)
                return {
                    suggestions: exports.map((name) => ({
                        label: name,
                        kind: monaco.languages.CompletionItemKind.Function,
                        detail: `from ${scriptName}`,
                        insertText: name,
                        range: insertRange,
                    })),
                }
            }

            // Dot completion: module.member or a nested member.
            const dotMatch = textUntilPosition.match(/(\w+(?:\.\w+)*)\.(\w*)$/)
            if (dotMatch) {
                const objectDoc = await resolveCompletionObject(
                    (path) =>
                        resolveDocumentedObject(workflowID, modules, path),
                    variablesCache,
                    dotMatch[1]
                )
                if (!objectDoc) return { suggestions: [] }
                const memberRange = {
                    ...range,
                    startColumn: col - (dotMatch[2] || '').length,
                }
                raiseError(onError)
                // Monaco handles fuzzy filtering -- return all members
                return {
                    suggestions: [
                        ...objectDoc.functions.map((fn) => {
                            const sig = `${fn.name}(${fn.params.map((p) => p.name).join(', ')})`
                            return {
                                label: fn.name,
                                kind: monaco.languages.CompletionItemKind
                                    .Function,
                                detail: sig,
                                documentation: fn.doc,
                                insertText: `${fn.name}(`,
                                range: memberRange,
                            }
                        }),
                        ...(
                            objectDoc.constants ||
                            objectDoc.attributes ||
                            []
                        ).map((c) => ({
                            label: c.name,
                            kind: monaco.languages.CompletionItemKind.Constant,
                            detail: c.type,
                            documentation: c.doc,
                            insertText: c.name,
                            range: memberRange,
                        })),
                        ...(objectDoc.types || []).map((t) => ({
                            label: t.name,
                            kind: monaco.languages.CompletionItemKind.Class,
                            documentation: t.doc,
                            insertText: t.name,
                            range: memberRange,
                        })),
                    ],
                }
            }

            // Inside a function call: positional values and keyword arguments.
            const call = getCallContext(
                model.getValue(),
                model.getOffsetAt(position)
            )
            if (call?.name.includes('.')) {
                const functionDoc = await resolveDocumentedFunction(
                    workflowID,
                    modules,
                    call.name
                )
                const callSuggestions = []

                // Required and optional params can both be passed by keyword.
                const params = functionDoc?.params || []
                const available = params.filter((p, index) => {
                    return (
                        index >= call.positionalCount &&
                        !call.keywords.includes(p.name)
                    )
                })
                for (const [index, p] of available.entries()) {
                    callSuggestions.push({
                        label: `${p.name}=`,
                        kind: monaco.languages.CompletionItemKind.Property,
                        detail: p.type,
                        documentation: p.doc,
                        insertText: `${textUntilPosition.endsWith(',') ? ' ' : ''}${p.name}=`,
                        range,
                        sortText: `0_${String(index).padStart(3, '0')}`,
                    })
                }

                const activeParam = call.keyword
                    ? params.find((p) => p.name === call.keyword)
                    : params[call.positionalCount]
                const expectedType = activeParam?.type

                // Session variables as positional/kwarg values, filtered by
                // the expected parameter type at the current position.
                if (variablesCache) {
                    for (const [name, info] of Object.entries(variablesCache)) {
                        if (
                            isCompatibleCompletionType(expectedType, info.type)
                        ) {
                            callSuggestions.push({
                                label: name,
                                kind: monaco.languages.CompletionItemKind
                                    .Variable,
                                detail: info.type,
                                documentation: `Value: ${info.value}`,
                                insertText: name,
                                range,
                                sortText: `1_${name}`,
                            })
                        }
                    }
                }

                // Boolean literals and None — always valid as argument values.
                if (!expectedType || expectedType === 'bool') {
                    for (const lit of ['True', 'False']) {
                        callSuggestions.push({
                            label: lit,
                            kind: monaco.languages.CompletionItemKind.Keyword,
                            insertText: lit,
                            range,
                            sortText: `2_${lit}`,
                        })
                    }
                }
                if (!expectedType) {
                    callSuggestions.push({
                        label: 'None',
                        kind: monaco.languages.CompletionItemKind.Keyword,
                        insertText: 'None',
                        range,
                        sortText: `2_None`,
                    })
                }
                raiseError(onError)
                return { suggestions: callSuggestions }
            }

            if (context.triggerCharacter === ' ') return { suggestions: [] }

            // Top-level: modules, variables, builtins -- return all, let Monaco filter
            const suggestions = []
            const builtins = modules.find((m) => m.name === '') || {
                functions: [],
                constants: [],
            }

            if (variablesCache) {
                for (const [name, info] of Object.entries(variablesCache)) {
                    suggestions.push({
                        label: name,
                        kind: monaco.languages.CompletionItemKind.Variable,
                        detail: info.type,
                        documentation: `Value: ${info.value}`,
                        insertText: name,
                        range,
                        sortText: `0_${name}`,
                    })
                }
            }

            for (const mod of modules) {
                if (!mod.name) continue
                suggestions.push({
                    label: mod.name,
                    kind: monaco.languages.CompletionItemKind.Module,
                    documentation: mod.doc,
                    insertText: mod.name,
                    range,
                    sortText: `1_${mod.name}`,
                })
            }

            for (const fn of builtins.functions) {
                const sig = `${fn.name}(${fn.params.map((p) => p.name).join(', ')})`
                suggestions.push({
                    label: fn.name,
                    kind: monaco.languages.CompletionItemKind.Function,
                    detail: sig,
                    documentation: fn.doc,
                    insertText: `${fn.name}(`,
                    range,
                    sortText: `2_${fn.name}`,
                })
            }

            for (const c of builtins.constants) {
                suggestions.push({
                    label: c.name,
                    kind: monaco.languages.CompletionItemKind.Constant,
                    detail: c.type,
                    documentation: c.doc,
                    insertText: c.name,
                    range,
                    sortText: `2_${c.name}`,
                })
            }

            // Starlark keywords and literals — these are language syntax, not
            // functions, so they never appear in the modules API response.
            const starlarkKeywords = [
                {
                    label: 'load',
                    detail: 'load("script.star", "name")',
                    documentation:
                        'Import an exported name from an uploaded script.',
                    insertText: 'load(',
                    snippet: false,
                },
                {
                    label: 'def',
                    detail: 'def name(args):',
                    insertText: 'def ${1:name}(${2}):\n\t${3:pass}',
                    snippet: true,
                },
                {
                    label: 'for',
                    detail: 'for x in iterable:',
                    insertText: 'for ${1:x} in ${2:iterable}:\n\t${3:pass}',
                    snippet: true,
                },
                {
                    label: 'if',
                    detail: 'if condition:',
                    insertText: 'if ${1:condition}:\n\t${2:pass}',
                    snippet: true,
                },
                {
                    label: 'elif',
                    insertText: 'elif ${1:condition}:\n\t${2:pass}',
                    snippet: true,
                },
                {
                    label: 'else',
                    insertText: 'else:\n\t${1:pass}',
                    snippet: true,
                },
                { label: 'return', insertText: 'return ', snippet: false },
                { label: 'pass', insertText: 'pass', snippet: false },
                { label: 'break', insertText: 'break', snippet: false },
                { label: 'continue', insertText: 'continue', snippet: false },
                { label: 'not', insertText: 'not ', snippet: false },
                { label: 'and', insertText: 'and ', snippet: false },
                { label: 'or', insertText: 'or ', snippet: false },
                { label: 'in', insertText: 'in ', snippet: false },
                {
                    label: 'lambda',
                    detail: 'lambda args: expr',
                    insertText: 'lambda ${1:x}: ${2:x}',
                    snippet: true,
                },
                { label: 'True', insertText: 'True', snippet: false },
                { label: 'False', insertText: 'False', snippet: false },
                { label: 'None', insertText: 'None', snippet: false },
            ]
            for (const kw of starlarkKeywords) {
                suggestions.push({
                    label: kw.label,
                    kind: monaco.languages.CompletionItemKind.Keyword,
                    detail: kw.detail,
                    documentation: kw.documentation,
                    insertText: kw.insertText,
                    insertTextRules: kw.snippet
                        ? monaco.languages.CompletionItemInsertTextRule
                              .InsertAsSnippet
                        : undefined,
                    range,
                    sortText: `3_${kw.label}`,
                })
            }
            raiseError(onError)
            return { suggestions, incomplete: true }
        },
    })
}

const REPL_HISTORY_KEY = 'maestro-repl-history'
const REPL_HISTORY_MAX = 500

function loadHistory() {
    try {
        return JSON.parse(localStorage.getItem(REPL_HISTORY_KEY) || '[]')
    } catch {
        return []
    }
}

function saveHistory(history) {
    try {
        localStorage.setItem(
            REPL_HISTORY_KEY,
            JSON.stringify(history.slice(0, REPL_HISTORY_MAX))
        )
    } catch {
        // localStorage unavailable — silently ignore
    }
}

// --- Monaco Input Component ---
const MonacoInput = React.memo(({ onEditorReady, onSubmit, onError }) => {
    const containerRef = useRef(null)
    const onSubmitRef = useRef(onSubmit)
    const [isReady, setIsReady] = useState(false)
    // History — newest first, persisted in localStorage across page refreshes.
    const historyRef = useRef(loadHistory())
    const historyIndexRef = useRef(-1)
    const draftRef = useRef('')

    useEffect(() => {
        onSubmitRef.current = onSubmit
    }, [onSubmit])

    useEffect(() => {
        const el = containerRef.current
        if (!el) return

        const init = () => {
            if (!el.editor || !el.monaco) return

            const monacoApi = el.monaco
            const editor = el.editor

            const model = monacoApi.editor.createModel('', 'python')
            editor.setModel(model)

            editor.updateOptions({
                minimap: { enabled: false },
                scrollBeyondLastLine: false,
                lineNumbers: 'on',
                wordWrap: 'on',
                fontSize: 14,
                automaticLayout: true,
                wordBasedSuggestions: 'off',
                quickSuggestions: {
                    other: true,
                    comments: false,
                    strings: false,
                },
                scrollbar: { vertical: 'auto', horizontal: 'auto' },
                padding: { top: 0, bottom: 0 },
            })

            // Keep signature help above suggestions inside the editor's shadow root.
            const popupStyles = document.createElement('style')
            popupStyles.textContent = `
                @supports (bottom: anchor(top)) {
                    .monaco-editor { anchor-scope: --repl-suggestions; }
                    .suggest-widget.visible { anchor-name: --repl-suggestions; }
                    .monaco-editor:has(.suggest-widget.visible) .parameter-hints-widget.visible {
                        position-anchor: --repl-suggestions;
                        top: auto !important;
                        bottom: calc(anchor(top) + 4px);
                    }
                }
            `
            editor.getDomNode().append(popupStyles)

            // Auto-resize editor height based on content.
            // Max height is calculated from available viewport space,
            // reserving room for the toolbar, hint text, and some messages.
            const getMaxHeight = () => {
                const main = document.getElementById('repl-root')
                if (!main) return 400
                // Reserve space for toolbar + alert + at least 100px of messages
                const reserved = 150
                return Math.max(100, main.offsetHeight - reserved)
            }

            const updateHeight = () => {
                const contentHeight = editor.getContentHeight()
                const height = Math.min(getMaxHeight(), contentHeight)
                el.style.height = `${height}px`
            }
            editor.onDidContentSizeChange(updateHeight)
            updateHeight()

            // Enter = submit (only when autocomplete is NOT showing)
            // When autocomplete is visible, Enter accepts the suggestion (default Monaco behavior)
            editor.addAction({
                id: 'repl-submit',
                label: 'Submit REPL Command',
                keybindings: [monacoApi.KeyCode.Enter],
                precondition: '!suggestWidgetVisible',
                run: () => {
                    const code = editor.getValue().trim()
                    if (code) {
                        const history = historyRef.current
                        // Avoid consecutive duplicates
                        if (history[0] !== code) {
                            historyRef.current = [code, ...history]
                            saveHistory(historyRef.current)
                        }
                        historyIndexRef.current = -1
                        draftRef.current = ''
                    }
                    onSubmitRef.current?.()
                },
            })

            // Arrow key history navigation — ArrowUp at line 1 goes back,
            // ArrowDown at last line goes forward (restores draft at the end).
            // Skipped when the autocomplete suggestion list is open.
            editor.onKeyDown((e) => {
                // SuggestModel state: 0 = Idle (hidden), non-zero = visible.
                // If state is non-zero, let Monaco handle arrow keys for the list.
                try {
                    const sc = editor.getContribution(
                        'editor.contrib.suggestController'
                    )
                    if (sc?.model?.state) return
                } catch {
                    /* ignore — fall through to history nav */
                }

                const model = editor.getModel()
                const position = editor.getPosition()
                const history = historyRef.current

                if (
                    e.keyCode === monacoApi.KeyCode.UpArrow &&
                    !e.shiftKey &&
                    !e.ctrlKey &&
                    !e.metaKey &&
                    position.lineNumber === 1
                ) {
                    const nextIndex = historyIndexRef.current + 1
                    if (nextIndex >= history.length) return
                    if (historyIndexRef.current === -1) {
                        draftRef.current = editor.getValue()
                    }
                    historyIndexRef.current = nextIndex
                    editor.setValue(history[nextIndex])
                    editor.setPosition({
                        lineNumber: 1,
                        column: history[nextIndex].split('\n')[0].length + 1,
                    })
                    e.preventDefault()
                    e.stopPropagation()
                    return
                }

                if (
                    e.keyCode === monacoApi.KeyCode.DownArrow &&
                    !e.shiftKey &&
                    !e.ctrlKey &&
                    !e.metaKey &&
                    position.lineNumber === model.getLineCount()
                ) {
                    if (historyIndexRef.current === -1) return
                    const nextIndex = historyIndexRef.current - 1
                    if (nextIndex < 0) {
                        historyIndexRef.current = -1
                        editor.setValue(draftRef.current)
                        const lines = draftRef.current.split('\n')
                        editor.setPosition({
                            lineNumber: lines.length,
                            column: lines[lines.length - 1].length + 1,
                        })
                    } else {
                        historyIndexRef.current = nextIndex
                        editor.setValue(history[nextIndex])
                        const lines = history[nextIndex].split('\n')
                        editor.setPosition({
                            lineNumber: lines.length,
                            column: lines[lines.length - 1].length + 1,
                        })
                    }
                    e.preventDefault()
                    e.stopPropagation()
                }
            })

            // Ctrl+C (actual Ctrl key, not Cmd) — clear the editor when nothing
            // is selected, matching shell interrupt behaviour.
            editor.addAction({
                id: 'repl-clear-line',
                label: 'Clear Input',
                keybindings: [
                    monacoApi.KeyMod.WinCtrl | monacoApi.KeyCode.KeyC,
                ],
                precondition: '!editorHasSelection',
                run: () => {
                    editor.setValue('')
                    historyIndexRef.current = -1
                    draftRef.current = ''
                },
            })

            // Register completions once
            const workflowID = window.location.pathname.split('/').pop()
            if (workflowID) {
                registerStarlarkCompletions(monacoApi, workflowID, onError)
            }

            setIsReady(true)
            onEditorReady?.(editor, monacoApi)
        }

        if (el.editor && el.monaco) {
            init()
        } else {
            el.addEventListener('ready', init, { once: true })
        }

        return () => el.removeEventListener('ready', init)
        // eslint-disable-next-line react-hooks/exhaustive-deps -- run only on mount
    }, [])

    return (
        <div style={{ flex: 1, minWidth: 0 }}>
            {!isReady && (
                <div
                    nve-layout="row gap:xs align:vertical-center"
                    style={{ height: '21px' }}
                >
                    <nve-progress-ring
                        size="xs"
                        status="accent"
                    ></nve-progress-ring>
                    <span nve-text="body sm muted">Loading editor...</span>
                </div>
            )}
            <nve-monaco-editor
                ref={containerRef}
                style={{
                    display: isReady ? 'block' : 'none',
                    width: '100%',
                    '--min-height': '0px',
                }}
            />
        </div>
    )
})

// --- Elapsed Timer Component ---
const ElapsedTimer = ({ startTime, endTime }) => {
    const [elapsedSeconds, setElapsedSeconds] = useState(
        Math.floor(((endTime || Date.now()) - startTime) / 1000)
    )

    useEffect(() => {
        if (endTime) {
            setElapsedSeconds(Math.floor((endTime - startTime) / 1000))
            return
        }
        const calculateElapsed = () => {
            setElapsedSeconds(Math.floor((Date.now() - startTime) / 1000))
        }
        calculateElapsed()
        const intervalId = setInterval(calculateElapsed, 1000)
        return () => clearInterval(intervalId)
    }, [startTime, endTime])

    return formatDuration(elapsedSeconds)
}

// --- Session Details Panel (rendered via portal into #repl-panel) ---
const SessionDetailsPanel = ({
    workflowID,
    sessionName,
    onSessionNameChange,
    startedBy,
    startTime,
    isRunning,
    messages,
    messageCount,
}) => {
    const handleRename = useCallback(async () => {
        const result = await window.maestro.displayModal({
            title: 'Rename Session',
            formContent: `
                <nve-input style="--control-width: 100%">
                    <label>Session Name</label>
                    <input
                        type="text"
                        name="session_name"
                        value="${window.maestro.escapeHtml(sessionName || '')}"
                        placeholder="Enter session name"
                        maxlength="32"
                    />
                </nve-input>
            `,
            buttons: [{ label: 'Save', color: 'brand' }],
        })
        if (!result.confirmed) return

        try {
            const response = await window.maestro.fetch(
                `/debug/repl/${workflowID}/name`,
                {
                    method: 'PUT',
                    headers: {
                        'Content-Type': 'application/x-www-form-urlencoded',
                    },
                    body: new URLSearchParams({
                        session_name: result.form.session_name || '',
                    }),
                }
            )
            if (!response.ok) {
                const errorData = await response
                    .json()
                    .catch(() => ({ error: response.statusText }))
                window.maestro.displayNotification({
                    title: 'Failed to rename session',
                    description: errorData.error || response.statusText,
                    type: 'error',
                })
                return
            }
            const data = await response.json()
            onSessionNameChange?.(data.session_name)
            window.maestro.displayNotification({
                title: 'Session renamed',
                type: 'success',
            })
        } catch (error) {
            window.maestro.displayNotification({
                title: 'Failed to rename session',
                description: 'Network error. Please try again.',
                type: 'error',
            })
        }
    }, [workflowID, sessionName, onSessionNameChange])

    return (
        <div nve-layout="column gap:md">
            <div nve-layout="column gap:xs">
                <label nve-text="body sm medium muted">Session ID</label>
                <p
                    nve-text="label semibold sm"
                    style={{ wordBreak: 'break-all' }}
                >
                    {workflowID}
                </p>
            </div>
            <div nve-layout="column gap:xs">
                <div nve-layout="row gap:xs align:vertical-center">
                    <label nve-text="body sm medium muted">Session Name</label>
                    <nve-icon-button
                        icon-name="edit"
                        size="xs"
                        container="flat"
                        aria-label="Rename session"
                        onClick={handleRename}
                    ></nve-icon-button>
                </div>
                {sessionName ? (
                    <p nve-text="label semibold sm">{sessionName}</p>
                ) : (
                    <p
                        nve-text="label sm"
                        style={{ color: 'var(--nve-sys-text-muted-color)' }}
                    >
                        Unnamed session
                    </p>
                )}
            </div>
            <div nve-layout="column gap:xs">
                <label nve-text="body sm medium muted">Status</label>
                <nve-badge status={isRunning ? 'running' : 'ignored'}>
                    {isRunning ? 'Active' : 'Inactive'}
                </nve-badge>
            </div>
            {startedBy && (
                <div nve-layout="column gap:xs">
                    <label nve-text="body sm medium muted">Started By</label>
                    <p nve-text="label semibold sm">{startedBy}</p>
                </div>
            )}
            {startTime && (
                <div nve-layout="column gap:xs">
                    <label nve-text="body sm medium muted">Started At</label>
                    <time-renderer
                        data-testid="repl-started-at"
                        timestamp={startTime}
                        nve-text="label semibold sm"
                    ></time-renderer>
                </div>
            )}
            {startTime && (
                <div nve-layout="column gap:xs">
                    <label nve-text="body sm medium muted">Duration</label>
                    <p nve-text="label semibold sm" data-testid="repl-duration">
                        <ElapsedTimer
                            startTime={new Date(startTime).getTime()}
                            endTime={
                                !isRunning && messages.length > 0
                                    ? new Date(
                                          messages[messages.length - 1]
                                              .created_at
                                      ).getTime()
                                    : undefined
                            }
                        />
                    </p>
                </div>
            )}
            <div nve-layout="column gap:xs">
                <label nve-text="body sm medium muted">Commands Executed</label>
                <p nve-text="label semibold sm">{messageCount}</p>
            </div>
        </div>
    )
}

// --- Command Group Component ---
const CommandGroup = ({ commandNumber, isActive, children }) => {
    const anchorId = `cmd-${commandNumber}`
    return (
        <div
            className="repl-command-group group"
            id={anchorId}
            nve-layout="column gap:xxs pad:sm"
            style={
                isActive
                    ? {
                          background:
                              'var(--nve-sys-interaction-highlighted-background)',
                      }
                    : undefined
            }
        >
            {children}
        </div>
    )
}

// --- Individual Message Component ---
const Message = React.memo(({ msg, onCancel, workflowID, commandNumber }) => {
    const [showCellTimeline, setShowCellTimeline] = useState(false)

    const copyLabel = `Copy ${msg.kind === 'user' ? 'command' : 'output'}`

    async function handleCopy(event) {
        await window.maestro.copyToClipboard(msg.content, {
            tooltipTrigger: event.currentTarget,
        })
    }

    const hasCellTimeline =
        msg.kind === 'output' &&
        (msg.execution_status === 'pending' ||
            ((msg.execution_status === 'executed' ||
                msg.execution_status === 'failed') &&
                msg.timeline_events?.length > 0))

    const getKindLabel = (kind) => {
        switch (kind) {
            case 'user':
                return 'INPUT'
            case 'output':
            case 'repl':
                return 'OUTPUT'
            case 'system':
                return 'SYSTEM'
            default:
                return 'UNKNOWN'
        }
    }

    const renderContent = () => {
        switch (msg.kind) {
            case 'user':
            case 'repl':
            case 'output':
                if (msg.execution_status === 'pending') {
                    return (
                        <div nve-layout="row gap:sm align:vertical-center pad:sm">
                            <nve-progress-ring
                                status="accent"
                                size="xs"
                            ></nve-progress-ring>
                            <span nve-text="body sm">Executing...</span>
                            <nve-badge status="running" container="flat">
                                <ElapsedTimer
                                    startTime={new Date(
                                        msg.created_at
                                    ).getTime()}
                                />
                            </nve-badge>
                            <div style={{ flex: 1 }}></div>
                            {onCancel && (
                                <nve-button
                                    size="sm"
                                    interaction="destructive"
                                    onClick={() => onCancel(msg.id)}
                                >
                                    Cancel
                                </nve-button>
                            )}
                        </div>
                    )
                }
                return (
                    <nve-codeblock
                        language={msg.kind === 'repl' ? undefined : 'python'}
                        line-numbers
                        style={
                            msg.execution_status === 'failed'
                                ? {
                                      border: '1px solid var(--nve-sys-status-danger-color)',
                                  }
                                : undefined
                        }
                    >
                        {msg.content}
                    </nve-codeblock>
                )
            case 'system':
                return (
                    <nve-alert
                        status={
                            msg.severity === 'warning' ? 'warning' : 'muted'
                        }
                    >
                        <nve-codeblock>{msg.content}</nve-codeblock>
                    </nve-alert>
                )
            default:
                return (
                    <nve-alert status="warning">
                        Unknown message kind: {msg.kind} - {msg.content}
                    </nve-alert>
                )
        }
    }

    return (
        <div
            className="repl-entry"
            data-message-id={msg.id}
            nve-layout="column align:horizontal-stretch"
        >
            {msg.execution_status !== 'pending' && (
                <div nve-layout="row gap:sm align:vertical-center">
                    <time-renderer
                        timestamp={msg.created_at}
                        nve-text="body sm muted"
                    ></time-renderer>
                    <span
                        nve-text="body sm semibold muted"
                        data-testid="message-sender"
                        data-message-kind={msg.kind}
                    >
                        {msg.kind === 'user' && msg.user_id
                            ? msg.user_id
                            : getKindLabel(msg.kind)}
                    </span>
                    {msg.execution_status === 'executed' && (
                        <nve-badge status="success" container="flat">
                            Completed
                        </nve-badge>
                    )}
                    {msg.execution_status === 'failed' && (
                        <nve-badge status="danger" container="flat">
                            Failed
                        </nve-badge>
                    )}
                    {msg.execution_status === 'cancelled' && (
                        <nve-badge status="warning" container="flat">
                            Cancelled
                        </nve-badge>
                    )}
                    {commandNumber && (
                        <a
                            href={`#cmd-${commandNumber}`}
                            aria-label="Permalink"
                            className="opacity-0 group-hover:opacity-100 transition-opacity no-underline hover:underline"
                            style={{
                                color: 'var(--env-primary-color, var(--nve-sys-text-link-color))',
                            }}
                        >
                            #
                        </a>
                    )}
                    {/* Actions */}
                    {(msg.kind === 'user' ||
                        msg.kind === 'output' ||
                        msg.kind === 'repl') &&
                        msg.execution_status !== 'pending' && (
                            <nve-button-group
                                container="flat"
                                size="sm"
                                style={{ marginLeft: 'auto', flex: '0 0 auto' }}
                            >
                                {hasCellTimeline && (
                                    <nve-icon-button
                                        icon-name="maestro-timeline"
                                        aria-label={
                                            showCellTimeline
                                                ? 'Hide timeline'
                                                : 'View timeline'
                                        }
                                        interestfor="repl-actions-tooltip"
                                        data-tooltip-content={
                                            showCellTimeline
                                                ? 'Hide timeline'
                                                : 'View timeline'
                                        }
                                        selected={showCellTimeline || undefined}
                                        onClick={() =>
                                            setShowCellTimeline((v) => !v)
                                        }
                                    ></nve-icon-button>
                                )}
                                <nve-icon-button
                                    icon-name="copy"
                                    aria-label={copyLabel}
                                    interestfor="repl-actions-tooltip"
                                    data-tooltip-content={copyLabel}
                                    onClick={handleCopy}
                                ></nve-icon-button>
                            </nve-button-group>
                        )}
                </div>
            )}
            <div className="message-content">{renderContent()}</div>
            {hasCellTimeline && showCellTimeline && workflowID && (
                <div
                    data-testid="cell-timeline"
                    style={{
                        minHeight: '500px',
                        height: '500px',
                        borderRadius: 'var(--nve-ref-border-radius-md)',
                        border: '1px solid var(--nve-ref-border-color)',
                        overflow: 'hidden',
                        flexShrink: 0,
                    }}
                >
                    <WorkflowTimelineApp
                        apiUrl={(() => {
                            const tenant = new URLSearchParams(
                                window.location.search
                            ).get('tenant')
                            const base = `/api/v1/repl/debug?workflow_id=${encodeURIComponent(workflowID)}&cell_id=${encodeURIComponent(msg.id)}`
                            return tenant
                                ? `${base}&tenant=${encodeURIComponent(tenant)}`
                                : base
                        })()}
                        embedded={true}
                    />
                </div>
            )}
        </div>
    )
})

// Snippets dropdown above the editor; injects the picked snippet at the cursor.
function SnippetToolbar({ editorRef }) {
    const snippets = window._maestroSnippets || []
    if (snippets.length === 0) {
        return null
    }

    function insertSnippet(id) {
        const snippet = snippets.find(function (s) {
            return s.id === id
        })
        const editor = editorRef.current
        if (!snippet || !editor) {
            return
        }
        const selection = editor.getSelection()
        editor.executeEdits('snippet-insert', [
            {
                range: selection,
                text: snippet.content,
                forceMoveMarkers: true,
            },
        ])
        editor.focus()
    }

    return (
        <nve-toolbar
            nve-layout="pad-x:xs"
            content="wrap"
            container="flat"
            style={{ flexShrink: 0 }}
        >
            <nve-button
                popovertarget="snippets-dropdown"
                size="sm"
                container="flat"
            >
                Snippets
                <nve-icon name="caret" direction="down" size="sm"></nve-icon>
            </nve-button>
            <nve-dropdown
                id="snippets-dropdown"
                data-testid="repl-snippets-dropdown"
            >
                <nve-menu>
                    {snippets.map((s) => (
                        <nve-menu-item
                            key={s.id}
                            onClick={() => insertSnippet(s.id)}
                        >
                            {s.name}
                        </nve-menu-item>
                    ))}
                </nve-menu>
            </nve-dropdown>
        </nve-toolbar>
    )
}

// --- Main REPL Application Component ---
function ReplApp({ temporalUIBasePath }) {
    const getSessionsListURL = () => {
        const tenant = new URLSearchParams(window.location.search).get('tenant')
        return tenant
            ? `/debug/repl?tenant=${encodeURIComponent(tenant)}`
            : '/debug/repl'
    }

    const getWorkflowIDFromPath = () => {
        const pathSegments = window.location.pathname.split('/')
        if (
            pathSegments.length >= 4 &&
            pathSegments[1] === 'debug' &&
            pathSegments[2] === 'repl'
        ) {
            return pathSegments[3]
        }
        console.error(
            'Could not extract workflowID from URL path:',
            window.location.pathname
        )
        return null
    }

    const workflowID = getWorkflowIDFromPath()
    const [userID, setUserID] = useState(getUserIdentifier())
    const [messages, setMessages] = useState([])
    const [isRunning, setIsRunning] = useState(true)
    const [isSending, setIsSending] = useState(false)
    const [isLoading, setIsLoading] = useState(true)
    const [error, setError] = useState(null)
    const [pollingIntervalId, setPollingIntervalId] = useState(null)
    const [isForcingPoll, setIsForcingPoll] = useState(false)
    const [forcePollTimeoutId, setForcePollTimeoutId] = useState(null)
    const [startedBy, setStartedBy] = useState('')
    const [startTime, setStartTime] = useState(null)
    const [sessionName, setSessionName] = useState(null)
    const [activeHash, setActiveHash] = useState(window.location.hash.slice(1))

    const inputEditorRef = useRef(null)
    const messagesEndRef = useRef(null)
    const isMountedRef = useRef(false)

    const scrollToBottom = useCallback(() => {
        const container = document.getElementById('repl-output')
        if (container) {
            container.scrollTop = container.scrollHeight
        }
    }, [])

    useEffect(() => {
        const checkForUserUpdates = () => {
            const currentUserID = getUserIdentifier()
            if (currentUserID !== userID) {
                setUserID(currentUserID)
            }
        }
        checkForUserUpdates()
        // eslint-disable-next-line react-hooks/exhaustive-deps -- run only on mount
    }, [])

    const fetchState = useCallback(async () => {
        if (!workflowID) return false
        try {
            const response = await window.maestro.fetch(
                `/debug/repl/${workflowID}/state`
            )
            if (!response.ok) {
                const errorText = await response.text()
                console.error(
                    `Error fetching state: ${response.status} ${response.statusText}`,
                    errorText
                )
                if (response.status === 404) {
                    setError(
                        `Session not found (ID: ${workflowID}). It might be finished or invalid.`
                    )
                    setIsRunning(false)
                } else {
                    setError(
                        `Error fetching session state: ${response.statusText}`
                    )
                }
                return false
            }
            const data = await response.json()
            setIsRunning(data.is_running)
            if (data.started_by) setStartedBy(data.started_by)
            if (data.start_time) setStartTime(data.start_time)
            if ('session_name' in data) setSessionName(data.session_name)
            setMessages((prevMessages) => {
                if (
                    prevMessages.length !== data.messages.length ||
                    (prevMessages.length > 0 &&
                        JSON.stringify(
                            prevMessages[prevMessages.length - 1]
                        ) !==
                            JSON.stringify(
                                data.messages[data.messages.length - 1]
                            ))
                ) {
                    return data.messages
                } else {
                    return prevMessages
                }
            })
            setError(null)
            return true
        } catch (error) {
            console.error('Network error fetching state:', error)
            setError('Network error fetching session state. Check console.')
            return false
        }
    }, [workflowID])

    const handleSubmit = useCallback(async () => {
        if (!inputEditorRef.current || isSending || !isRunning || !workflowID) {
            return
        }

        const code = inputEditorRef.current.getValue()
        if (!code.trim()) {
            return
        }

        setIsSending(true)

        try {
            const response = await window.maestro.fetch(
                `/debug/repl/${workflowID}/message`,
                {
                    method: 'POST',
                    headers: {
                        'Content-Type': 'application/x-www-form-urlencoded',
                    },
                    body: new URLSearchParams({ message: code }),
                }
            )

            if (!response.ok) {
                const errorData = await response.json().catch(() => {
                    return {
                        error: 'Failed to send message and parse error response.',
                    }
                })
                console.error(
                    `Error sending message: ${response.status}`,
                    errorData.error
                )
                window.maestro.displayNotification({
                    title: 'Error sending message',
                    description: errorData.error || response.statusText,
                    type: 'error',
                })
            } else {
                inputEditorRef.current.setValue('')
                inputEditorRef.current.focus()

                if (isRunning) {
                    if (forcePollTimeoutId !== null) {
                        clearTimeout(forcePollTimeoutId)
                    }
                    setIsForcingPoll(true)
                    const timeoutId = setTimeout(() => {
                        setIsForcingPoll(false)
                    }, FORCE_POLL_TIMEOUT_MS)
                    setForcePollTimeoutId(timeoutId)
                    fetchState()
                }
            }
        } catch (error) {
            console.error('Network error sending message:', error)
            window.maestro.displayNotification({
                title: 'Network error sending message',
                description: 'Please try again.',
                type: 'error',
            })
        } finally {
            setIsSending(false)
        }
    }, [workflowID, isSending, isRunning, fetchState, forcePollTimeoutId])

    const handleMonacoError = useCallback((title, description) => {
        window.maestro.displayNotification({
            title: title,
            description: description,
            type: 'error',
        })
    }, [])

    const handleInputEditorMount = useCallback(
        (editor) => {
            inputEditorRef.current = editor
            if (editor && isRunning) {
                editor.focus()
            }
        },
        [isRunning]
    )

    const stopPolling = useCallback(() => {
        if (pollingIntervalId !== null) {
            clearInterval(pollingIntervalId)
            setPollingIntervalId(null)
        }
        if (forcePollTimeoutId !== null) {
            clearTimeout(forcePollTimeoutId)
            setForcePollTimeoutId(null)
        }
        setIsForcingPoll(false)
    }, [pollingIntervalId, forcePollTimeoutId])

    const startPolling = useCallback(() => {
        if (pollingIntervalId === null) {
            const id = setInterval(async () => {
                const success = await fetchState()
                if (!success || !isRunning) {
                    stopPolling()
                }
            }, POLLING_INTERVAL_MS)
            setPollingIntervalId(id)
            fetchState()
        }
    }, [pollingIntervalId, fetchState, isRunning, stopPolling])

    // Initial data load
    useEffect(() => {
        if (!workflowID) {
            setError('Could not determine Workflow ID from URL.')
            setIsLoading(false)
            return
        }
        setIsLoading(true)
        fetchState().finally(() => {
            setIsLoading(false)
        })
        // eslint-disable-next-line react-hooks/exhaustive-deps -- run only on mount
    }, [workflowID])

    // Polling management
    useEffect(() => {
        if (isLoading || error) {
            stopPolling()
            return
        }

        const lastMessage =
            messages.length > 0 ? messages[messages.length - 1] : null
        const shouldPoll =
            isForcingPoll ||
            (isRunning &&
                lastMessage &&
                lastMessage.kind === 'output' &&
                lastMessage.execution_status === 'pending')

        if (shouldPoll) {
            if (
                !isForcingPoll &&
                forcePollTimeoutId !== null &&
                isRunning &&
                lastMessage &&
                lastMessage.kind === 'output' &&
                lastMessage.execution_status === 'pending'
            ) {
                clearTimeout(forcePollTimeoutId)
                setForcePollTimeoutId(null)
            }
            startPolling()
        } else {
            stopPolling()
        }

        return () => {
            stopPolling()
        }
    }, [
        messages,
        isRunning,
        isForcingPoll,
        startPolling,
        stopPolling,
        forcePollTimeoutId,
        isLoading,
        error,
    ])

    // Scroll to hash target or bottom on new messages
    useEffect(() => {
        if (isMountedRef.current && !isLoading) {
            const hash = window.location.hash.slice(1)
            if (hash) {
                const target = document.getElementById(hash)
                if (target) {
                    target.scrollIntoView({
                        behavior: 'smooth',
                        block: 'start',
                    })
                    return
                }
            }
            scrollToBottom()
        }
    }, [messages, scrollToBottom, isLoading])

    useEffect(() => {
        invalidateVariablesCache()
    }, [messages])

    // Mark component as mounted, initialize shared tooltip, track hash
    useEffect(() => {
        isMountedRef.current = true
        window.maestro.useSharedTooltip({ id: 'repl-actions-tooltip' })
        const onHashChange = () => setActiveHash(window.location.hash.slice(1))
        window.addEventListener('hashchange', onHashChange)
        return () => {
            isMountedRef.current = false
            window.removeEventListener('hashchange', onHashChange)
        }
    }, [])

    // Cancel pending messages when session ends
    useEffect(() => {
        if (!isRunning) {
            setMessages((prevMessages) => {
                return prevMessages.map((msg) => {
                    if (
                        msg.execution_status === 'pending' ||
                        msg.execution_status === 'executing'
                    ) {
                        return {
                            ...msg,
                            execution_status: 'cancelled',
                            content: 'Operation cancelled (session ended)',
                        }
                    }
                    return msg
                })
            })
        }
    }, [isRunning])

    const handleEndSession = useCallback(async () => {
        if (!isRunning) return
        const result = await window.maestro.displayModal({
            title: 'End REPL Session',
            content:
                '<p nve-text="body">Are you sure you want to end this REPL session? This action cannot be undone.</p>',
            buttons: [{ label: 'End REPL Session', color: 'danger' }],
        })
        if (!result.confirmed) return
        try {
            setIsSending(true)
            const response = await window.maestro.fetch(
                `/debug/repl/${workflowID}/message`,
                {
                    method: 'POST',
                    headers: {
                        'Content-Type': 'application/x-www-form-urlencoded',
                    },
                    body: new URLSearchParams({ message: '!exit' }),
                }
            )
            if (!response.ok) {
                const errorData = await response.json().catch(() => {
                    return {
                        error: 'Failed to end session and parse error response.',
                    }
                })
                console.error(
                    `Error ending session: ${response.status}`,
                    errorData.error
                )
                window.maestro.displayNotification({
                    title: 'Error ending session',
                    description: errorData.error || response.statusText,
                    type: 'error',
                })
                return
            }
            // Backend waits for workflow to stop before responding,
            // so fetchState will see the final state
            await fetchState()
        } catch (error) {
            console.error('Error ending session:', error)
        } finally {
            setIsSending(false)
        }
    }, [workflowID, isRunning, fetchState])

    const handleCancel = useCallback(
        async (messageId) => {
            if (!workflowID) return

            try {
                const formData = new URLSearchParams()
                formData.append('messageId', messageId)

                const response = await window.maestro.fetch(
                    `/debug/repl/${workflowID}/cancel`,
                    {
                        method: 'POST',
                        headers: {
                            'Content-Type': 'application/x-www-form-urlencoded',
                        },
                        body: formData,
                    }
                )

                if (!response.ok) {
                    const errorData = await response.json().catch(() => {
                        return { error: 'Failed to cancel execution.' }
                    })
                    console.error(
                        `Error cancelling execution: ${response.status}`,
                        errorData.error
                    )
                    window.maestro.displayNotification({
                        title: 'Error cancelling execution',
                        description: errorData.error || response.statusText,
                        type: 'error',
                    })
                }
            } catch (error) {
                console.error('Network error cancelling execution:', error)
                window.maestro.displayNotification({
                    title: 'Network error cancelling execution',
                    description: 'Please try again.',
                    type: 'error',
                })
            }
        },
        [workflowID]
    )

    const userMessageCount = messages.filter((m) => m.kind === 'user').length

    // Filter out seeded system messages from old sessions
    const visibleMessages = messages.filter((m) => m.kind !== 'system')

    // Loading state
    if (isLoading) {
        return (
            <div
                nve-layout="column gap:md align:center"
                style={{ height: '100%', justifyContent: 'center' }}
            >
                <nve-progress-ring status="accent"></nve-progress-ring>
                <span nve-text="body muted">Loading REPL...</span>
            </div>
        )
    }

    // Error state
    if (error) {
        return (
            <div
                nve-layout="column gap:md align:center"
                style={{
                    height: '100%',
                    justifyContent: 'center',
                    padding: 'var(--nve-ref-space-lg)',
                }}
            >
                <nve-alert status="danger">
                    <strong>Error: </strong>
                    {error}
                </nve-alert>
                <nve-button
                    container="flat"
                    onClick={() => {
                        window.location.href = getSessionsListURL()
                    }}
                >
                    Back to Sessions List
                </nve-button>
            </div>
        )
    }

    // Main REPL UI
    // #repl-root is a <main> inside nve-page's default slot.
    // The left panel is rendered via portal into #repl-panel (inside nve-page-panel slot="left").
    const panelElement = document.getElementById('repl-panel')

    // Gate execute / end-session on the repl:write scope and session ownership.
    const canWrite = window.maestroCaps['repl:write'] === true
    const isOwner =
        userID === 'local-dev' ||
        startedBy === 'unknown-user' ||
        userID === startedBy
    const canInteract = canWrite && isOwner

    return (
        <>
            {/* Panel content (portaled into nve-page-panel) */}
            {panelElement &&
                createPortal(
                    <SessionDetailsPanel
                        workflowID={workflowID}
                        sessionName={sessionName}
                        onSessionNameChange={setSessionName}
                        startedBy={startedBy}
                        startTime={startTime}
                        isRunning={isRunning}
                        messages={messages}
                        messageCount={userMessageCount}
                    />,
                    panelElement
                )}

            {/* Toolbar with System Notice */}
            <nve-toolbar
                nve-layout="pad-x:sm"
                content="wrap"
                container="flat"
                style={{ flexShrink: 0 }}
            >
                <nve-alert status="warning">
                    <strong>System Notice:</strong> Use caution when interacting
                    with production systems. The REPL does not have the same
                    safeguards as scripted workflows.
                </nve-alert>
                <temporal-button
                    slot="suffix"
                    workflow-id={workflowID}
                    temporal-ui-base-path={temporalUIBasePath}
                />
                {isRunning && canInteract && (
                    <nve-button
                        slot="suffix"
                        interaction="destructive"
                        size="sm"
                        disabled={isSending || undefined}
                        onClick={handleEndSession}
                        style={{
                            '--color': 'var(--nve-sys-status-danger-color)',
                            '--border':
                                '1px solid var(--nve-sys-status-danger-color)',
                        }}
                    >
                        End Session
                    </nve-button>
                )}
                <nve-button
                    slot="suffix"
                    container="flat"
                    size="sm"
                    onClick={() => {
                        window.location.href = getSessionsListURL()
                    }}
                >
                    Back to Sessions
                </nve-button>
            </nve-toolbar>

            {/* Messages area (scrollable) */}
            <div
                id="repl-output"
                nve-layout="column"
                style={{ flex: 1, overflowY: 'auto' }}
            >
                {visibleMessages.length === 0 ? (
                    <maestro-empty-state
                        icon-name="terminal"
                        heading="REPL Session"
                        description="Welcome to the interactive REPL session. Type code or commands below to execute."
                    ></maestro-empty-state>
                ) : (
                    (() => {
                        const elements = []
                        let commandNum = 0
                        let groupMessages = []

                        const flushGroup = () => {
                            if (groupMessages.length === 0) return
                            commandNum++
                            const num = commandNum
                            const msgs = [...groupMessages]
                            elements.push(
                                <React.Fragment key={`cmd-${num}`}>
                                    {elements.length > 0 && (
                                        <nve-divider></nve-divider>
                                    )}
                                    <CommandGroup
                                        commandNumber={num}
                                        isActive={activeHash === `cmd-${num}`}
                                    >
                                        {msgs.map((m, i) => (
                                            <Message
                                                key={m.id}
                                                msg={m}
                                                workflowID={workflowID}
                                                commandNumber={
                                                    i === 0 ? num : undefined
                                                }
                                                onCancel={
                                                    m.kind === 'output' &&
                                                    m.execution_status ===
                                                        'pending'
                                                        ? handleCancel
                                                        : undefined
                                                }
                                            />
                                        ))}
                                    </CommandGroup>
                                </React.Fragment>
                            )
                            groupMessages = []
                        }

                        visibleMessages.forEach((msg) => {
                            if (msg.kind === 'user') {
                                flushGroup()
                                groupMessages.push(msg)
                            } else if (
                                (msg.kind === 'output' ||
                                    msg.kind === 'repl') &&
                                groupMessages.length > 0
                            ) {
                                groupMessages.push(msg)
                            } else {
                                flushGroup()
                                elements.push(
                                    <React.Fragment key={msg.id}>
                                        {elements.length > 0 && (
                                            <nve-divider></nve-divider>
                                        )}
                                        <Message
                                            msg={msg}
                                            workflowID={workflowID}
                                        />
                                    </React.Fragment>
                                )
                            }
                        })
                        flushGroup()

                        return elements
                    })()
                )}
                <div ref={messagesEndRef} />
            </div>

            {/* Input area (pinned at bottom) */}
            {isRunning && canInteract ? (
                <div
                    nve-layout="column pad:sm align:horizontal-stretch"
                    style={{
                        borderTop: '1px solid var(--nve-ref-border-color)',
                        flexShrink: 0,
                    }}
                >
                    <SnippetToolbar editorRef={inputEditorRef} />
                    <div
                        style={{
                            display: 'flex',
                            gap: 'var(--nve-ref-space-sm)',
                            alignItems: 'flex-end',
                        }}
                    >
                        <div style={{ flex: 1, minWidth: 0 }}>
                            <MonacoInput
                                onEditorReady={handleInputEditorMount}
                                onSubmit={handleSubmit}
                                onError={handleMonacoError}
                            />
                            {isSending ? (
                                <div nve-layout="row gap:xs align:vertical-center pad-top:xs">
                                    <nve-progress-ring
                                        size="xs"
                                        status="accent"
                                    ></nve-progress-ring>
                                    <span nve-text="body sm muted">
                                        Sending...
                                    </span>
                                </div>
                            ) : (
                                <span
                                    nve-text="body sm muted"
                                    nve-layout="pad-top:xs"
                                >
                                    Shift+Enter for newline
                                </span>
                            )}
                        </div>
                        <nve-button
                            interaction="emphasis"
                            disabled={isSending || !isRunning || undefined}
                            onClick={handleSubmit}
                            style={{ flexShrink: 0 }}
                        >
                            <nve-icon name="play"></nve-icon>
                            Execute
                        </nve-button>
                    </div>
                </div>
            ) : isRunning ? (
                <nve-alert-group status="info" nve-layout="pad:md">
                    <nve-alert>
                        You have view-only access to this session. Only the user
                        who started it can interact with it.
                    </nve-alert>
                </nve-alert-group>
            ) : (
                <nve-alert-group status="warning" nve-layout="pad:md">
                    <nve-alert>
                        This session is no longer active.{' '}
                        <a href={getSessionsListURL()} nve-text="link semibold">
                            Return to sessions list
                        </a>{' '}
                        to create a new one.
                    </nve-alert>
                </nve-alert-group>
            )}
        </>
    )
}

// --- Mount Application ---
const rootElement = document.getElementById('repl-root')
if (rootElement) {
    const root = ReactDOM.createRoot(rootElement)
    root.render(
        <React.StrictMode>
            <ReplApp
                temporalUIBasePath={rootElement.dataset.temporalUiBasePath}
            />
        </React.StrictMode>
    )
} else {
    console.error("Root element '#repl-root' not found.")
}
