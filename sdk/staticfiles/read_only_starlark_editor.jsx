// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import React, { useEffect, useRef, useState } from 'react'
// Keep Monaco page-local because it is a large editor dependency that most Remediation Orchestrator pages do not use.
import '@nvidia-elements/monaco/editor/define.js'

let starlarkDocumentationPromise = null
const registeredDocumentationInstances = new WeakSet()
const registeredThemeInstances = new WeakSet()
const styledEditorElements = new WeakSet()

const starlarkThemes = {
    basic: {
        light: {
            background: '#ffffff',
            foreground: '#2e3440',
            comment: '#434c5e',
            keyword: '#5e81ac',
            number: '#88c0d0',
            string: '#a3be8c',
        },
        dark: {
            background: '#2e3235',
            foreground: '#dddddd',
            comment: '#808080',
            keyword: '#fda331',
            number: '#fda331',
            string: '#b5bd68',
        },
    },
    github: {
        light: {
            background: '#ffffff',
            foreground: '#24292e',
            comment: '#6a737d',
            keyword: '#d73a49',
            number: '#005cc5',
            string: '#032f62',
        },
        dark: {
            background: '#0d1117',
            foreground: '#c9d1d9',
            comment: '#8b949e',
            keyword: '#ff7b72',
            number: '#79c0ff',
            string: '#a5d6ff',
        },
    },
    material: {
        light: {
            background: '#fafafa',
            foreground: '#90a4ae',
            comment: '#90a4ae',
            keyword: '#39adb5',
            number: '#f76d47',
            string: '#91b859',
        },
        dark: {
            background: '#2e3235',
            foreground: '#bdbdbd',
            comment: '#707d8b',
            keyword: '#cf6edf',
            number: '#ffad42',
            string: '#99d066',
        },
    },
    solarized: {
        light: {
            background: '#fdf6e3',
            foreground: '#657b83',
            comment: '#93a1a1',
            keyword: '#859900',
            number: '#d33682',
            string: '#2aa198',
        },
        dark: {
            background: '#002b36',
            foreground: '#839496',
            comment: '#586e75',
            keyword: '#859900',
            number: '#d33682',
            string: '#2aa198',
        },
    },
    tokyo: {
        light: {
            background: '#e1e2e7',
            foreground: '#3760bf',
            comment: '#848cb5',
            keyword: '#007197',
            number: '#b15c00',
            string: '#587539',
        },
        dark: {
            background: '#1a1b26',
            foreground: '#787c99',
            comment: '#444b6a',
            keyword: '#bb9af7',
            number: '#ff9e64',
            string: '#9ece6a',
        },
    },
    vscode: {
        light: {
            background: '#ffffff',
            foreground: '#383a42',
            comment: '#008000',
            keyword: '#0000ff',
            number: '#098658',
            string: '#a31515',
        },
        dark: {
            background: '#1e1e1e',
            foreground: '#9cdcfe',
            comment: '#6a9955',
            keyword: '#569cd6',
            number: '#b5cea8',
            string: '#ce9178',
        },
    },
    xcode: {
        light: {
            background: '#ffffff',
            foreground: '#3d3d3d',
            comment: '#707f8d',
            keyword: '#aa0d91',
            number: '#23575c',
            string: '#d23423',
        },
        dark: {
            background: '#292a30',
            foreground: '#cecfd0',
            comment: '#7f8c98',
            keyword: '#ff7ab2',
            number: '#acf2e4',
            string: '#ff8170',
        },
    },
}

function injectEditorStyles(element) {
    if (styledEditorElements.has(element)) return
    const root = element.shadowRoot
    if (!root) return

    const sheet = new CSSStyleSheet()
    sheet.replaceSync(`
        .selected-starlark-source-line {
            background-color: rgba(250, 204, 21, 0.3) !important;
            box-shadow: inset 3px 0 0 rgb(202, 138, 4);
        }
        :host-context(.dark) .selected-starlark-source-line,
        :host-context(.nv-dark) .selected-starlark-source-line {
            background-color: rgba(250, 204, 21, 0.2) !important;
            box-shadow: inset 3px 0 0 rgb(250, 204, 21);
        }
    `)
    root.adoptedStyleSheets = [...root.adoptedStyleSheets, sheet]
    styledEditorElements.add(element)
}

function fetchStarlarkDocumentation() {
    if (!starlarkDocumentationPromise) {
        starlarkDocumentationPromise = window.maestro
            .fetch('/api/v1/docs/starlark')
            .then(function parseDocumentation(response) {
                if (!response.ok) {
                    throw new Error(
                        `Starlark documentation request failed: ${response.status}`
                    )
                }
                return response.json()
            })
            .catch(function resetDocumentationPromise(error) {
                starlarkDocumentationPromise = null
                throw error
            })
    }
    return starlarkDocumentationPromise
}

function findDocumentedSymbol(documentation, moduleName, symbolName) {
    const candidateModules = moduleName
        ? documentation.filter(function matchModule(module) {
              return module.name === moduleName
          })
        : documentation.filter(function matchAutoLoadedModule(module) {
              return !module.name || module.autoLoaded
          })

    for (const module of candidateModules) {
        const fn = module.functions?.find(function matchFunction(candidate) {
            return candidate.name === symbolName
        })
        if (fn) return { kind: 'function', module, symbol: fn }

        const constant = module.constants?.find(
            function matchConstant(candidate) {
                return candidate.name === symbolName
            }
        )
        if (constant) return { kind: 'constant', module, symbol: constant }

        const type = module.types?.find(function matchType(candidate) {
            return candidate.name === symbolName
        })
        if (type) return { kind: 'type', module, symbol: type }
    }
    return null
}

function functionSignature(documentedSymbol) {
    const params = documentedSymbol.symbol.params || []
    const renderedParams = params.map(function renderParameter(param) {
        const type = param.type ? `: ${param.type}` : ''
        return param.optional
            ? `${param.name}${type} = ...`
            : `${param.name}${type}`
    })
    return `${documentedSymbol.symbol.name}(${renderedParams.join(', ')})`
}

function hoverContents(documentedSymbol, qualifiedName) {
    const contents = []
    if (documentedSymbol.kind === 'function') {
        contents.push({
            value: `\`\`\`python\n${functionSignature(documentedSymbol)}\n\`\`\``,
        })
    } else {
        const type = documentedSymbol.symbol.type
            ? `: ${documentedSymbol.symbol.type}`
            : ''
        contents.push({ value: `**${qualifiedName}${type}**` })
    }
    if (documentedSymbol.symbol.doc) {
        contents.push({ value: documentedSymbol.symbol.doc })
    }
    return contents
}

function registerStarlarkDocumentationProvider(monaco) {
    if (registeredDocumentationInstances.has(monaco)) return
    registeredDocumentationInstances.add(monaco)

    monaco.languages.registerHoverProvider('python', {
        provideHover: async function provideStarlarkHover(model, position) {
            const word = model.getWordAtPosition(position)
            if (!word) return null

            const linePrefix = model
                .getLineContent(position.lineNumber)
                .slice(0, word.startColumn - 1)
            const moduleMatch = /(\w+)\.$/.exec(linePrefix)
            const moduleName = moduleMatch?.[1] || ''
            let documentation
            try {
                documentation = await fetchStarlarkDocumentation()
            } catch (error) {
                console.warn('Failed to load Starlark documentation', error)
                return null
            }
            const documentedSymbol = findDocumentedSymbol(
                documentation,
                moduleName,
                word.word
            )
            if (!documentedSymbol) return null

            const qualifiedName = moduleName
                ? `${moduleName}.${word.word}`
                : word.word
            return {
                contents: hoverContents(documentedSymbol, qualifiedName),
                range: new monaco.Range(
                    position.lineNumber,
                    word.startColumn,
                    position.lineNumber,
                    word.endColumn
                ),
            }
        },
    })
}

function registerStarlarkThemes(monaco) {
    if (registeredThemeInstances.has(monaco)) return
    registeredThemeInstances.add(monaco)

    for (const [themeName, variants] of Object.entries(starlarkThemes)) {
        for (const [variantName, colors] of Object.entries(variants)) {
            monaco.editor.defineTheme(`starlark-${themeName}-${variantName}`, {
                base: variantName === 'dark' ? 'vs-dark' : 'vs',
                inherit: true,
                rules: [
                    { token: 'comment', foreground: colors.comment.slice(1) },
                    { token: 'keyword', foreground: colors.keyword.slice(1) },
                    { token: 'number', foreground: colors.number.slice(1) },
                    { token: 'string', foreground: colors.string.slice(1) },
                ],
                colors: {
                    'editor.background': colors.background,
                    'editor.foreground': colors.foreground,
                },
            })
        }
    }
}

function isDarkTheme() {
    return (
        document.documentElement.getAttribute('nve-theme')?.includes('dark') ||
        document.body.classList.contains('nv-dark')
    )
}

function applyStarlarkTheme(monaco, theme) {
    const safeTheme = starlarkThemes[theme] ? theme : 'github'
    const variant = isDarkTheme() ? 'dark' : 'light'
    monaco.editor.setTheme(`starlark-${safeTheme}-${variant}`)
}

export function ReadOnlyStarlarkEditor({
    ariaLabel = 'Starlark source',
    content = '',
    lineNumber = null,
    revealSelectedLine = true,
    testId,
    theme = 'github',
}) {
    const elementRef = useRef(null)
    const editorRef = useRef(null)
    const monacoRef = useRef(null)
    const modelRef = useRef(null)
    const decorationsRef = useRef(null)
    const [isReady, setIsReady] = useState(false)

    useEffect(function initializeEditor() {
        const element = elementRef.current

        function initialize() {
            if (!element.editor || !element.monaco) {
                throw new Error(
                    'nve-monaco-editor is ready without editor or monaco'
                )
            }
            editorRef.current = element.editor
            monacoRef.current = element.monaco
            injectEditorStyles(element)
            registerStarlarkDocumentationProvider(element.monaco)
            registerStarlarkThemes(element.monaco)
            element.editor.updateOptions({
                automaticLayout: true,
                folding: true,
                fontSize: 12,
                lineHeight: 16,
                glyphMargin: false,
                lineNumbers: 'on',
                minimap: { enabled: false },
                readOnly: true,
                renderLineHighlight: 'none',
                scrollBeyondLastLine: false,
                stickyScroll: { enabled: false },
                wordWrap: 'on',
            })
            setIsReady(true)
        }

        if (element.editor && element.monaco) {
            initialize()
        } else {
            element.addEventListener('ready', initialize, { once: true })
        }

        return function destroyModel() {
            element.removeEventListener('ready', initialize)
            decorationsRef.current?.clear()
            modelRef.current?.dispose()
            decorationsRef.current = null
            modelRef.current = null
            editorRef.current = null
            monacoRef.current = null
        }
    }, [])

    useEffect(
        function updateSourceModel() {
            if (!isReady) return
            const editor = editorRef.current
            const monaco = monacoRef.current
            const previousModel = modelRef.current
            const model = monaco.editor.createModel(content, 'python')
            editor.setModel(model)
            modelRef.current = model
            previousModel?.dispose()
        },
        [content, isReady]
    )

    useEffect(
        function highlightSelectedLine() {
            if (!isReady || !modelRef.current) return
            const editor = editorRef.current
            const monaco = monacoRef.current
            if (!decorationsRef.current) {
                decorationsRef.current = editor.createDecorationsCollection()
            }
            if (
                lineNumber === null ||
                lineNumber < 1 ||
                lineNumber > modelRef.current.getLineCount()
            ) {
                decorationsRef.current.clear()
                return
            }
            decorationsRef.current.set([
                {
                    range: new monaco.Range(lineNumber, 1, lineNumber, 1),
                    options: {
                        className: 'selected-starlark-source-line',
                        isWholeLine: true,
                    },
                },
            ])
            if (revealSelectedLine) {
                editor.revealLineInCenter(lineNumber)
            }
        },
        [content, isReady, lineNumber, revealSelectedLine]
    )

    useEffect(
        function updateTheme() {
            if (!isReady) return
            const monaco = monacoRef.current
            applyStarlarkTheme(monaco, theme)

            function applyPageTheme() {
                applyStarlarkTheme(monaco, theme)
            }
            window.addEventListener('theme-changed', applyPageTheme)
            return function stopWatchingTheme() {
                window.removeEventListener('theme-changed', applyPageTheme)
            }
        },
        [isReady, theme]
    )

    return (
        <div className="relative h-full min-h-0 overflow-hidden">
            {!isReady && (
                <div
                    className="absolute inset-0 z-10 flex items-center justify-center"
                    role="status"
                >
                    Loading Starlark source…
                </div>
            )}
            <nve-monaco-editor
                aria-label={ariaLabel}
                data-language="python"
                data-starlark-theme={theme}
                data-testid={testId}
                ref={elementRef}
                style={{
                    display: 'block',
                    height: '100%',
                    width: '100%',
                }}
            />
        </div>
    )
}
