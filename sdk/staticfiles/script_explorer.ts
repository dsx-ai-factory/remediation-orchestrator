// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

/**
 * Script explorer: loads NVE Monaco and drives async fetching of versions and content.
 * Scripts list is server-rendered; only versions and editor content are lazy-loaded.
 */
import '@nvidia-elements/monaco/editor/define.js'

// These page-level actions are defined by script_explorer.html.
declare function toggleTagEditor(scriptId: string): void
declare function openUpdateSplitModal(
    versionId: string,
    designation: string,
    currentPercentage: number,
    scriptName: string
): Promise<void>
declare function setStableDesignation(
    versionId: string,
    defaultPct: number | null,
    scriptName: string,
    isLatest: boolean
): Promise<void>
declare function clearStableDesignation(scriptName: string): Promise<void>
declare function clearGreenDesignation(scriptName: string): Promise<void>

type VersionEntry = {
    id: string
    name: string
    created_at: string
    created_by: string
    contents_sha256: string
    tags: string[]
    designation: string
    traffic_percentage: number
    active_workflow_count: number
}
type ScriptContent = {
    id: string
    name: string
    created_at: string
    contents: string
    contents_sha256: string
    created_by: string
    tags: string[]
}
type ScriptDeletionSummary = {
    workflows: { workflow_name: string; disabled: boolean }[]
}
type ScriptBundlePayload = {
    schema_version: number
    manifest: {
        scripts: { root: string }
        [key: string]: unknown
    }
    files: { path: string; content: string }[]
}
type BundleAPIError = {
    error?: { code?: string; message?: string }
}

const API_SCRIPT_VERSIONS = (name: string) =>
    `/api/v1/scripts/${encodeURIComponent(name)}/versions`
const API_SCRIPT_VERSION = (id: string) => `/api/v1/script/version/by-id/${id}`
const API_SCRIPT_DELETION_SUMMARY = function scriptDeletionSummary(
    name: string
): string {
    return `/api/v1/scripts/${encodeURIComponent(name)}/deletion-summary`
}

function withQuery(path: string): string {
    const qs = window.location.search
    return qs ? path + qs : path
}

function getEl<T extends HTMLElement>(id: string): T | null {
    return document.getElementById(id) as T | null
}

function canAdmin(): boolean {
    return window.maestroCaps['script:admin'] === true
}

function canWriteScript(): boolean {
    return window.maestroCaps['script:write'] === true
}

function escapeHtml(s: string): string {
    const div = document.createElement('div')
    div.textContent = s
    return div.innerHTML.replace(/"/g, '&quot;').replace(/'/g, '&#39;')
}

async function loadScriptDeletionSummary(
    name: string
): Promise<ScriptDeletionSummary> {
    const response = await window.maestro.fetch(
        API_SCRIPT_DELETION_SUMMARY(name)
    )
    if (!response.ok) {
        throw new Error(`Failed to load deletion summary: ${response.status}`)
    }
    return (await response.json()) as ScriptDeletionSummary
}

function displayDeletionSummaryError(err: unknown): void {
    window.maestro.displayError({
        title: 'Failed to check script activity',
        error: err instanceof Error ? err : new Error(String(err)),
    })
}

function editBundleURL(): string {
    const tenantID = getEl('script-delete-actions')?.dataset.tenantId
    if (!tenantID) {
        throw new Error('The current tenant ID is missing from the page.')
    }
    return `/api/v1/tenant/${encodeURIComponent(tenantID)}/edit/bundle`
}

async function bundleResponseError(
    response: Response,
    fallback: string
): Promise<Error> {
    let message = fallback
    try {
        const payload = (await response.json()) as BundleAPIError
        if (payload.error?.message) message = payload.error.message
    } catch {
        // The fallback includes the status and remains safe to show.
    }
    if (response.status === 412) {
        message =
            'Scripts changed while this update was being prepared. Reload the page, review the current bundle, and try again.'
    }
    return new Error(message)
}

async function loadScriptBundle(url: string): Promise<{
    bundle: ScriptBundlePayload
    etag: string
}> {
    const snapshotResponse = await window.maestro.fetch(url)
    if (!snapshotResponse.ok) {
        throw await bundleResponseError(
            snapshotResponse,
            `Failed to load the script bundle: ${snapshotResponse.status}`
        )
    }
    const etag = snapshotResponse.headers.get('ETag')
    if (!etag) {
        throw new Error('The script bundle response did not include an ETag.')
    }
    const bundle = (await snapshotResponse.json()) as ScriptBundlePayload
    return { bundle, etag }
}

async function updateScriptBundle(
    update: (bundle: ScriptBundlePayload) => ScriptBundlePayload
): Promise<void> {
    const url = editBundleURL()
    const { bundle, etag } = await loadScriptBundle(url)
    const updatedBundle = update(bundle)

    const updateResponse = await window.maestro.fetch(url, {
        method: 'PUT',
        headers: {
            'Content-Type': 'application/json',
            'If-Match': etag,
        },
        body: JSON.stringify(updatedBundle),
    })
    if (!updateResponse.ok) {
        throw await bundleResponseError(
            updateResponse,
            `Failed to update the script bundle: ${updateResponse.status}`
        )
    }
}

async function deleteScriptFromBundle(name: string): Promise<void> {
    await updateScriptBundle(function removeScript(bundle) {
        const matchingFiles = bundle.files.filter(
            function hasLogicalName(file) {
                return file.path.slice(file.path.lastIndexOf('/') + 1) === name
            }
        )
        if (matchingFiles.length === 0) {
            throw new Error(
                `${name} is not present in the current script bundle.`
            )
        }
        if (matchingFiles.length > 1) {
            throw new Error(
                `${name} appears more than once in the current script bundle.`
            )
        }
        const targetPath = matchingFiles[0].path
        const remainingFiles = bundle.files.filter(
            function retainOtherScripts(file) {
                return file.path !== targetPath
            }
        )
        return { ...bundle, files: remainingFiles }
    })
}

async function registerScriptInBundle(
    name: string,
    content: string,
    existingNames: Set<string>
): Promise<void> {
    await updateScriptBundle(function addScript(bundle) {
        if (
            bundle.files.some(function hasLogicalName(file) {
                return file.path.slice(file.path.lastIndexOf('/') + 1) === name
            })
        ) {
            existingNames.add(name)
            throw new Error(
                `A script named "${name}" already exists. Choose a different name.`
            )
        }
        const targetPath = `${bundle.manifest.scripts.root}/${name}`
        return {
            ...bundle,
            files: [...bundle.files, { path: targetPath, content }],
        }
    })
}

async function registerNewScript(): Promise<void> {
    let bundle: ScriptBundlePayload
    try {
        const snapshot = await loadScriptBundle(editBundleURL())
        bundle = snapshot.bundle
    } catch (err) {
        window.maestro.displayError({
            title: 'Failed to load scripts',
            error: err instanceof Error ? err : new Error(String(err)),
        })
        return
    }
    const existingNames = new Set(
        bundle.files.map(function logicalScriptName(file) {
            return file.path.slice(file.path.lastIndexOf('/') + 1)
        })
    )
    const result = await window.maestro.displayModal({
        title: 'Register script',
        formContent: `<nve-input><label slot="label">Script name</label><input name="name" placeholder="my_validator.star" /></nve-input>
            <nve-alert id="register-script-name-warning" status="warning" role="status" hidden>A script with this name already exists. Choose a different name.</nve-alert>
            <nve-textarea><label slot="label">Script contents</label><textarea name="content" rows="16" placeholder="def validate_group(node_group):&#10;    ..."></textarea></nve-textarea>`,
        showSubmitErrors: true,
        isSubmitEnabled: function isRegistrationValid(form) {
            const name = (form.name || '').trim()
            const duplicate = existingNames.has(name)
            const warning = getEl('register-script-name-warning')
            if (warning) warning.hidden = !duplicate
            return (
                name !== '' && (form.content || '').trim() !== '' && !duplicate
            )
        },
        buttons: [{ label: 'Register', color: 'brand', value: 'register' }],
        onSubmit: async function submitRegistration(form) {
            const name = (form.name || '').trim()
            const content = form.content || ''
            if (!name || !content.trim()) {
                throw new Error('Name and contents are required.')
            }
            await registerScriptInBundle(name, content, existingNames)
        },
    })
    if (!result.confirmed) return

    window.location.assign(
        window.maestro.navigate(
            `/script?registered_script=${encodeURIComponent(result.form.name.trim())}`
        )
    )
}

function setupRegisterAction(): void {
    const button = getEl('register-script-btn')
    if (!button) return
    if (!canWriteScript()) {
        button.classList.add('hidden')
        return
    }
    button.addEventListener('click', function openRegistrationDialog() {
        void registerNewScript()
    })
}

async function deleteScript(name: string): Promise<void> {
    let summary: ScriptDeletionSummary
    try {
        summary = await loadScriptDeletionSummary(name)
    } catch (err) {
        displayDeletionSummaryError(err)
        return
    }

    const requiresWarning = summary.workflows.length > 0
    const workflowCount = summary.workflows.length
    const workflowRegistrationLabel =
        workflowCount === 1 ? 'workflow registration' : 'workflow registrations'
    const workflowList = requiresWarning
        ? `<ul data-testid="script-deletion-summary" aria-label="Workflow registrations removed with this script" tabindex="0" nve-layout="column gap:sm" style="list-style:none; margin:0; padding:0; padding-inline:var(--nve-ref-space-md) var(--nve-ref-space-sm); max-block-size:15rem; overflow-y:auto; overscroll-behavior:contain;">${[
              ...summary.workflows,
          ]
              .sort(function sortWorkflowNames(left, right) {
                  return left.workflow_name.localeCompare(right.workflow_name)
              })
              .map(function renderWorkflowRegistration(workflow) {
                  const registration = workflow.disabled
                      ? '<nve-badge status="success">Disabled</nve-badge>'
                      : '<nve-badge status="warning">Enabled</nve-badge>'
                  return `<li nve-layout="row gap:md align:vertical-center align:space-between">
                        <span nve-text="body sm">${escapeHtml(workflow.workflow_name)}</span>
                        ${registration}
                    </li>`
              })
              .join('')}</ul>`
        : ''
    const workflowsURL = escapeHtml(
        window.maestro.navigate(
            `/workflows?filter_script=${encodeURIComponent(name)}`
        )
    )
    const modalPromise = window.maestro.displayModal({
        title: requiresWarning
            ? 'Delete script with workflows?'
            : 'Delete script',
        content: requiresWarning
            ? `<p nve-text="body">Are you sure you want to remove <strong>${escapeHtml(name)}</strong> from the current script bundle?</p>
                <p nve-text="body">The following ${workflowCount} ${workflowRegistrationLabel} will also be removed:</p>${workflowList}
                <p nve-text="body">Deleting removes these registrations and related circuit breaker data. Existing workflow runs, if any, will continue.</p>
                <p nve-text="body"><a href="${workflowsURL}" nve-text="link">Review workflow registrations</a></p>`
            : `<p nve-text="body">Remove <strong>${escapeHtml(name)}</strong> from the current script bundle?</p>`,
        formContent: requiresWarning
            ? `<nve-input><label slot="label">Type ${escapeHtml(name)} to confirm</label><input name="script_name" autocomplete="off" /></nve-input>`
            : undefined,
        showSubmitErrors: true,
        isSubmitEnabled: requiresWarning
            ? function isConfirmed(form) {
                  return form.script_name === name
              }
            : undefined,
        buttons: [{ label: 'Delete script', color: 'danger', value: 'delete' }],
        cancelLabel: 'Cancel',
        onSubmit: async function submitDelete(form) {
            if (requiresWarning && form.script_name !== name) {
                throw new Error('Type the script name to confirm deletion.')
            }
            await deleteScriptFromBundle(name)
        },
    })
    const result = await modalPromise
    if (!result.confirmed) return

    window.location.assign(
        window.maestro.navigate(
            `/script?deleted_script=${encodeURIComponent(name)}`
        )
    )
}

function renderDeleteAction(script: ScriptContent): void {
    const actionsEl = getEl('script-delete-actions')
    if (!actionsEl) return
    actionsEl.innerHTML = ''
    if (!canAdmin()) return

    const button = document.createElement('nve-button')
    button.setAttribute('aria-label', 'Delete script')
    button.setAttribute('container', 'flat')
    button.setAttribute('size', 'sm')
    button.setAttribute('interaction', 'destructive')
    button.textContent = 'Delete script'
    button.addEventListener('click', function () {
        void deleteScript(script.name)
    })
    actionsEl.appendChild(button)
}

type DecorationCollection = {
    set: (
        decorations: { range: unknown; options: Record<string, unknown> }[]
    ) => void
    clear: () => void
}

type MonacoEditor = {
    setModel: (m: unknown) => void
    updateOptions: (o: Record<string, unknown>) => void
    revealLineInCenter: (line: number) => void
    setPosition: (pos: { lineNumber: number; column: number }) => void
    focus: () => void
    trigger: (source: string, handlerId: string, payload?: unknown) => void
    createDecorationsCollection: (
        decorations?: { range: unknown; options: Record<string, unknown> }[]
    ) => DecorationCollection
    onMouseDown: (
        cb: (e: {
            target: { type: number; position?: { lineNumber: number } }
        }) => void
    ) => { dispose: () => void }
}

type MonacoApi = {
    editor: {
        createModel: (text: string, lang: string) => unknown
        MouseTargetType: { GUTTER_LINE_NUMBERS: number }
    }
    Range: new (
        startLine: number,
        startCol: number,
        endLine: number,
        endCol: number
    ) => unknown
}

type MonacoEditorEl = HTMLElement & {
    editor?: MonacoEditor
    monaco?: MonacoApi
}

let lineDecorations: DecorationCollection | null = null
let mouseListenerDispose: (() => void) | null = null
let editorStylesInjected = false
let anchorLine: number | null = null

function injectEditorStyles(el: MonacoEditorEl): void {
    if (editorStylesInjected) return
    const root = el.shadowRoot
    if (!root) return
    const sheet = new CSSStyleSheet()
    sheet.replaceSync(`
    .script-viewer-highlight-line { background: rgba(255, 214, 0, 0.25) !important; }
    .line-numbers { cursor: pointer !important; }
  `)
    root.adoptedStyleSheets = [...root.adoptedStyleSheets, sheet]
    editorStylesInjected = true
}

type LineRange = { start: number; end: number }

function parseLineFromHash(): LineRange | null {
    const range = /^#L(\d+)-L(\d+)$/.exec(window.location.hash)
    if (range)
        return { start: parseInt(range[1], 10), end: parseInt(range[2], 10) }
    const single = /^#L(\d+)$/.exec(window.location.hash)
    if (single) {
        const n = parseInt(single[1], 10)
        return { start: n, end: n }
    }
    return null
}

function lineRangeToHash(r: LineRange): string {
    return r.start === r.end ? `#L${r.start}` : `#L${r.start}-L${r.end}`
}

function highlightLines(
    editor: MonacoEditor,
    monaco: MonacoApi,
    range: LineRange,
    scroll: boolean
): void {
    if (scroll) editor.revealLineInCenter(range.start)
    editor.setPosition({ lineNumber: range.start, column: 1 })
    if (!lineDecorations) {
        lineDecorations = editor.createDecorationsCollection()
    }
    const decorations: { range: unknown; options: Record<string, unknown> }[] =
        []
    for (let ln = range.start; ln <= range.end; ln++) {
        decorations.push({
            range: new monaco.Range(ln, 1, ln, 1),
            options: {
                isWholeLine: true,
                className: 'script-viewer-highlight-line',
            },
        })
    }
    lineDecorations.set(decorations)
}

function setMonacoContent(content: string): void {
    const el = getEl<MonacoEditorEl>('script-explorer-code-editor')
    if (!el) return
    if (mouseListenerDispose) {
        mouseListenerDispose()
        mouseListenerDispose = null
    }
    const apply = (): void => {
        if (!el.editor || !el.monaco) return
        injectEditorStyles(el)
        const model = el.monaco.editor.createModel(content, 'python')
        el.editor.setModel(model)
        el.editor.updateOptions({
            readOnly: true,
            minimap: { enabled: false },
            scrollBeyondLastLine: false,
            renderLineHighlight: 'none',
            wordWrap: 'on',
            stickyScroll: { enabled: false },
        })
        if (lineDecorations) lineDecorations.clear()
        lineDecorations = null
        anchorLine = null

        const range = parseLineFromHash()
        if (range) {
            highlightLines(el.editor, el.monaco, range, true)
            anchorLine = range.start
        }

        const editorRef = el.editor
        const monacoRef = el.monaco
        const disposable = editorRef.onMouseDown((e) => {
            if (
                e.target.type !==
                    monacoRef.editor.MouseTargetType.GUTTER_LINE_NUMBERS ||
                !e.target.position
            )
                return
            const ln = e.target.position.lineNumber
            if (
                (e as unknown as { event: { shiftKey: boolean } }).event
                    .shiftKey &&
                anchorLine != null
            ) {
                const start = Math.min(anchorLine, ln)
                const end = Math.max(anchorLine, ln)
                const r: LineRange = { start, end }
                highlightLines(editorRef, monacoRef, r, false)
                window.history.replaceState(null, '', lineRangeToHash(r))
            } else {
                anchorLine = ln
                highlightLines(
                    editorRef,
                    monacoRef,
                    { start: ln, end: ln },
                    false
                )
                window.history.replaceState(null, '', `#L${ln}`)
            }
        })
        mouseListenerDispose = () => disposable.dispose()
    }
    if (el.editor && el.monaco) {
        apply()
        return
    }
    el.addEventListener('ready', function onReady() {
        el.removeEventListener('ready', onReady)
        apply()
    })
    if (
        typeof customElements !== 'undefined' &&
        customElements.get('nve-monaco-editor')
    ) {
        requestAnimationFrame(apply)
    } else if (typeof customElements !== 'undefined') {
        customElements
            .whenDefined('nve-monaco-editor')
            .then(() => requestAnimationFrame(apply))
    }
}

function updateTopBar(
    script: ScriptContent,
    version?: VersionEntry,
    allVersions?: VersionEntry[]
): void {
    const nameEl = getEl('current-file')
    const versionEl = getEl('file-version')
    const hashEl = getEl('file-hash')
    const updatedEl = getEl('file-updated')
    const tagsEl = getEl('file-tags')
    const editTagsEl = getEl('edit-tags-container')
    const tagEditorContainer = getEl('tag-editor-container')
    if (nameEl) nameEl.textContent = script.name
    if (versionEl) versionEl.textContent = script.id
    document.title = `${script.name} · ${script.id}`
    if (hashEl) {
        hashEl.textContent = script.contents_sha256 || '-'
        hashEl.setAttribute('style', 'font-family: monospace;')
    }
    if (updatedEl)
        updatedEl.innerHTML = `<time-renderer timestamp="${escapeHtml(script.created_at)}"></time-renderer>`
    if (tagsEl) {
        if (script.tags && script.tags.length > 0) {
            tagsEl.innerHTML = script.tags
                .map(
                    (t) =>
                        `<nve-tag readonly color="gray-slate">${escapeHtml(t)}</nve-tag> `
                )
                .join('')
        } else {
            tagsEl.textContent = '-'
        }
    }
    if (editTagsEl) {
        editTagsEl.innerHTML = canAdmin()
            ? '<nve-button container="flat" size="sm">Edit Tags</nve-button>'
            : ''
        editTagsEl
            .querySelector('nve-button')
            ?.addEventListener('click', function editTags() {
                toggleTagEditor(script.id)
            })
    }
    if (tagEditorContainer) {
        tagEditorContainer.innerHTML = canAdmin()
            ? `<div class="hidden" style="padding: var(--nve-ref-space-sm); border-bottom: 1px solid var(--nve-ref-border-color);">
            <tag-editor></tag-editor>
        </div>`
            : ''
        if (canAdmin()) {
            tagEditorContainer.querySelector('div')!.id =
                `tag-editor-${script.id}`
            const editor = tagEditorContainer.querySelector('tag-editor')!
            editor.setAttribute('script-id', script.id)
            editor.setAttribute(
                'action',
                `/api/v1/script/${encodeURIComponent(script.id)}/tags`
            )
            editor.setAttribute('data-tags', (script.tags ?? []).join(','))
        }
    }
    const isLatestVersion =
        version && allVersions && allVersions.length > 0
            ? allVersions[0].id === version.id
            : false
    const latestBadgeEl = getEl('latest-badge')
    if (latestBadgeEl) {
        latestBadgeEl.style.display = isLatestVersion ? 'inline-flex' : 'none'
    }

    const actionsEl = getEl('blue-green-actions')
    if (actionsEl && version && canAdmin()) {
        const isStable = version.designation === 'stable'
        const isLatest = version.designation === 'latest'
        const hasStable = (allVersions ?? []).some(
            (v) => v.designation === 'stable'
        )

        if (isStable) {
            const editAttrs = isLatestVersion
                ? `disabled popovertarget="blue-green-edit-tooltip" data-tooltip-content-id="blue-green-edit-tooltip-content"`
                : ''
            actionsEl.innerHTML = `<span id="blue-green-edit-tooltip-content" hidden><span style="overflow-wrap:break-word">The <maestro-latest-script-tag size="xs" readonly></maestro-latest-script-tag> version cannot be set to less than 100% as <strong style="color:var(--blue-deployment)">Blue Deployment</strong></span></span>
                <nve-button id="blue-green-trigger" popovertarget="blue-green-dropdown" container="flat" size="sm"><span><strong style="color:var(--blue-deployment)">Blue Deployment</strong>: ${version.traffic_percentage}%</span><nve-icon name="caret" direction="down" size="sm"></nve-icon></nve-button>
                <nve-dropdown id="blue-green-dropdown" anchor="blue-green-trigger"><nve-menu>
                    <nve-menu-item data-action="edit" ${editAttrs}><nve-icon name="edit" size="sm"></nve-icon> Edit</nve-menu-item>
                    <nve-menu-item data-action="clear-blue"><nve-icon name="cancel" size="sm"></nve-icon> Clear</nve-menu-item>
                </nve-menu></nve-dropdown>`
        } else if (isLatest && hasStable) {
            actionsEl.innerHTML = `<nve-button id="blue-green-trigger" popovertarget="blue-green-dropdown" container="flat" size="sm"><span><strong style="color:var(--green-deployment)">Green Deployment</strong>: ${version.traffic_percentage}%</span><nve-icon name="caret" direction="down" size="sm"></nve-icon></nve-button>
                <nve-dropdown id="blue-green-dropdown" anchor="blue-green-trigger"><nve-menu>
                    <nve-menu-item data-action="edit"><nve-icon name="edit" size="sm"></nve-icon> Edit</nve-menu-item>
                    <nve-menu-item data-action="clear-green"><nve-icon name="cancel" size="sm"></nve-icon> Clear</nve-menu-item>
                    <nve-menu-item data-action="set-blue" data-testid="set-blue-deployment"><nve-icon name="branch" size="sm" style="transform: rotate(90deg)"></nve-icon> <span>Set as <strong style="color:var(--blue-deployment)">Blue Deployment</strong></span></nve-menu-item>
                </nve-menu></nve-dropdown>`
        } else {
            actionsEl.innerHTML = `<nve-button container="flat" size="sm" data-action="set-blue" data-testid="set-blue-deployment"><span>Set as <strong style="color:var(--blue-deployment)">Blue Deployment</strong></span></nve-button>`
        }
        actionsEl
            .querySelector('[data-action="edit"]:not([disabled])')
            ?.addEventListener('click', function editSplit() {
                void openUpdateSplitModal(
                    version.id,
                    version.designation,
                    version.traffic_percentage,
                    version.name
                )
            })
        actionsEl
            .querySelector('[data-action="clear-blue"]')
            ?.addEventListener('click', function clearBlue() {
                void clearStableDesignation(version.name)
            })
        actionsEl
            .querySelector('[data-action="clear-green"]')
            ?.addEventListener('click', function clearGreen() {
                void clearGreenDesignation(version.name)
            })
        actionsEl
            .querySelector('[data-action="set-blue"]')
            ?.addEventListener('click', function setBlue() {
                void setStableDesignation(
                    version.id,
                    null,
                    version.name,
                    (isLatest && hasStable) || isLatestVersion
                )
            })
    }
    renderDeleteAction(script)
    window.maestro.refreshSharedTooltips()
}

async function fetchVersions(name: string): Promise<VersionEntry[]> {
    const r = await window.maestro.fetch(API_SCRIPT_VERSIONS(name))
    if (!r.ok) throw new Error(`Failed to load versions: ${r.status}`)
    return r.json() as Promise<VersionEntry[]>
}

async function fetchScriptContent(id: string): Promise<ScriptContent> {
    const r = await window.maestro.fetch(API_SCRIPT_VERSION(id))
    if (!r.ok) throw new Error(`Failed to load script: ${r.status}`)
    return r.json() as Promise<ScriptContent>
}

function renderVersionsList(
    versions: VersionEntry[],
    selectedScript: string,
    selectedId: string | null
): void {
    const container = getEl('versions-items')
    const loading = getEl('versions-loading')
    const empty = getEl('versions-empty')
    if (!container || !loading) return
    loading.style.display = 'none'
    if (empty) empty.style.display = 'none'
    container.style.display = 'block'
    const nodes = versions.map((v, i) => {
        const tagsHtml = v.tags?.length
            ? `<div nve-layout="row gap:xxs align:wrap">${v.tags.map((t) => `<nve-tag readonly color="gray-slate">${escapeHtml(t)}</nve-tag>`).join('')}</div>`
            : ''
        const workflowLine =
            (v.active_workflow_count ?? 0) > 0
                ? `<div nve-text="body sm">${v.active_workflow_count} active workflow${v.active_workflow_count !== 1 ? 's' : ''}</div>`
                : ''
        let designationLine = ''
        if (v.designation === 'stable' || v.designation === 'latest') {
            const role =
                v.designation === 'stable'
                    ? '<strong style="color:var(--blue-deployment)">Blue Deployment</strong>'
                    : '<strong style="color:var(--green-deployment)">Green Deployment</strong>'
            designationLine = `<div nve-text="body sm">${role}: ${v.traffic_percentage}%</div>`
        }
        const latestBadge =
            i === 0
                ? '<maestro-latest-script-tag size="sm"></maestro-latest-script-tag>'
                : ''
        const createdBy = v.created_by
            ? `<div nve-text="body sm muted">by ${escapeHtml(v.created_by)}</div>`
            : ''
        const node = document.createElement('nve-tree-node')
        node.dataset.testid = 'version-item'
        if (selectedId === v.id) node.setAttribute('selected', '')
        const link = document.createElement('a')
        link.href = withQuery(
            `/script/${encodeURIComponent(selectedScript)}/${encodeURIComponent(v.id)}`
        )
        link.className = 'script-viewer-version-link'
        link.dataset.versionId = v.id
        link.style.cssText =
            'display:flex; align-items:center; gap:var(--nve-ref-space-xs);'
        link.innerHTML = `
          <div nve-layout="column gap:xxs" style="flex:1; min-width:0;">
            <div nve-text="body sm"><time-renderer timestamp="${escapeHtml(v.created_at)}"></time-renderer></div>${createdBy}
            <div nve-text="body sm muted" style="font-family: monospace;">${escapeHtml(v.id)}</div>
            ${tagsHtml}${workflowLine}${designationLine}
          </div>${latestBadge}
        `
        node.append(link)
        return node
    })
    container.replaceChildren(...nodes)
}

function showVersionsLoading(): void {
    const empty = getEl('versions-empty')
    const loading = getEl('versions-loading')
    const container = getEl('versions-items')
    if (empty) empty.style.display = 'none'
    if (loading) loading.style.display = 'flex'
    if (container) container.style.display = 'none'
}

// resetTopBar clears the top bar to a placeholder state. Pass the script name
// when a script is selected or null for the no-script state (no Edit Tags button).
function resetTopBar(scriptName: string | null): void {
    const nameEl = getEl('current-file')
    const versionEl = getEl('file-version')
    const hashEl = getEl('file-hash')
    const updatedEl = getEl('file-updated')
    const tagsEl = getEl('file-tags')
    const editTagsEl = getEl('edit-tags-container')
    const tagEditorContainer = getEl('tag-editor-container')
    const latestBadgeEl = getEl('latest-badge')
    const actionsEl = getEl('blue-green-actions')
    const deleteActionsEl = getEl('script-delete-actions')
    if (nameEl) nameEl.textContent = scriptName ?? '-'
    if (versionEl) versionEl.textContent = '-'
    if (hashEl) hashEl.textContent = '-'
    if (updatedEl) updatedEl.textContent = '-'
    if (tagsEl) tagsEl.textContent = '-'
    if (editTagsEl)
        editTagsEl.innerHTML =
            scriptName && canAdmin()
                ? '<nve-button container="flat" size="sm" disabled>Edit Tags</nve-button>'
                : ''
    if (tagEditorContainer) tagEditorContainer.innerHTML = ''
    if (latestBadgeEl) latestBadgeEl.style.display = 'none'
    if (actionsEl) actionsEl.innerHTML = ''
    if (deleteActionsEl) deleteActionsEl.innerHTML = ''
    document.title = scriptName ?? 'Script Explorer'
}

function showContentLoading(scriptName: string): void {
    resetTopBar(scriptName)
    const placeholder = getEl('script-main-placeholder')
    const loading = getEl('script-main-content-loading')
    const editor = getEl('script-explorer-code-editor')
    if (placeholder) placeholder.style.display = 'none'
    if (loading) loading.style.display = 'flex'
    if (editor) editor.style.display = 'none'
}

function showContentLoaded(): void {
    const loading = getEl('script-main-content-loading')
    const editor = getEl('script-explorer-code-editor')
    if (loading) loading.style.display = 'none'
    if (editor) editor.style.display = 'block'
}

function parsePath(): { name: string | null; id: string | null } {
    const path = window.location.pathname
    const prefix = '/script'
    if (!path.startsWith(prefix)) return { name: null, id: null }
    const rest = path.slice(prefix.length).replace(/^\//, '')
    if (!rest) return { name: null, id: null }
    const parts = rest.split('/')
    return {
        name: parts[0] ? decodeURIComponent(parts[0]) : null,
        id: parts[1] ? decodeURIComponent(parts[1]) : null,
    }
}

async function loadVersionContent(
    id: string,
    versions: VersionEntry[],
    scriptName: string
): Promise<void> {
    showContentLoading(scriptName)
    try {
        const script = await fetchScriptContent(id)
        const ver = versions.find((v) => v.id === id)
        updateTopBar(script, ver, versions)
        setMonacoContent(script.contents ?? '')
        showContentLoaded()
    } catch {
        const placeholder = getEl('script-main-placeholder')
        if (placeholder) {
            placeholder.style.display = ''
            placeholder.setAttribute('icon-name', 'exclamation-triangle-solid')
            placeholder.setAttribute('heading', 'Failed to load script')
            placeholder.setAttribute('description', '')
        }
        const loading = getEl('script-main-content-loading')
        if (loading) loading.style.display = 'none'
    }
}

async function selectScript(
    name: string,
    versionId: string | null
): Promise<{ versions: VersionEntry[]; selectedId: string | null }> {
    showVersionsLoading()
    if (versionId) {
        showContentLoading(name)
    }

    let versions: VersionEntry[]
    let scriptContent: ScriptContent | null = null

    if (versionId) {
        const [versionsResult, contentResult] = await Promise.allSettled([
            fetchVersions(name),
            fetchScriptContent(versionId),
        ])
        if (versionsResult.status === 'rejected') {
            const loading = getEl('versions-loading')
            if (loading) loading.style.display = 'none'
            const contentLoading = getEl('script-main-content-loading')
            if (contentLoading) contentLoading.style.display = 'none'
            const empty = getEl('versions-empty')
            if (empty) {
                empty.style.display = 'block'
                empty.textContent = 'Failed to load versions'
            }
            return { versions: [], selectedId: null }
        }
        versions = versionsResult.value
        if (contentResult.status === 'fulfilled') {
            scriptContent = contentResult.value
        }
    } else {
        try {
            versions = await fetchVersions(name)
        } catch {
            const loading = getEl('versions-loading')
            if (loading) loading.style.display = 'none'
            const empty = getEl('versions-empty')
            if (empty) {
                empty.style.display = 'block'
                empty.textContent = 'Failed to load versions'
            }
            return { versions: [], selectedId: null }
        }
    }

    const targetId = versionId ?? (versions.length > 0 ? versions[0].id : null)
    renderVersionsList(versions, name, targetId)

    if (targetId) {
        if (!versionId) {
            window.history.replaceState(
                {},
                '',
                withQuery(
                    `/script/${encodeURIComponent(name)}/${encodeURIComponent(targetId)}`
                )
            )
            await loadVersionContent(targetId, versions, name)
        } else if (scriptContent) {
            const ver = versions.find((v) => v.id === targetId)
            updateTopBar(scriptContent, ver, versions)
            setMonacoContent(scriptContent.contents ?? '')
            showContentLoaded()
        } else {
            await loadVersionContent(targetId, versions, name)
        }
    }

    return { versions, selectedId: targetId }
}

function highlightScript(name: string | null): void {
    document.querySelectorAll('#scripts-list nve-tree-node').forEach((node) => {
        const link = node.querySelector('a[data-script-name]')
        if (link?.getAttribute('data-script-name') === name) {
            node.setAttribute('selected', '')
        } else {
            node.removeAttribute('selected')
        }
    })
}

function highlightVersion(id: string | null): void {
    document
        .querySelectorAll('#versions-items nve-tree-node')
        .forEach((node) => {
            const link = node.querySelector('a[data-version-id]')
            if (link?.getAttribute('data-version-id') === id) {
                node.setAttribute('selected', '')
            } else {
                node.removeAttribute('selected')
            }
        })
}

function resetMainPane(): void {
    const placeholder = getEl('script-main-placeholder')
    const loading = getEl('script-main-content-loading')
    const editor = getEl('script-explorer-code-editor')
    if (placeholder) {
        placeholder.style.display = ''
        placeholder.setAttribute('icon-name', 'code')
        placeholder.setAttribute('heading', 'No Script Selected')
        placeholder.setAttribute(
            'description',
            'Select a script from the left panel to view its contents and manage versions.'
        )
    }
    if (loading) loading.style.display = 'none'
    if (editor) editor.style.display = 'none'
}

function resetVersionsPane(): void {
    const empty = getEl('versions-empty')
    const loading = getEl('versions-loading')
    const container = getEl('versions-items')
    if (empty) {
        empty.style.display = 'block'
        empty.textContent = 'Select a script'
    }
    if (loading) loading.style.display = 'none'
    if (container) {
        container.style.display = 'none'
        container.innerHTML = ''
    }
}

function run(): void {
    const scriptsList = getEl('scripts-list')
    const versionsItems = getEl('versions-items')
    if (!scriptsList) return
    setupRegisterAction()
    window.maestro.useSharedTooltip({
        id: 'blue-green-edit-tooltip',
        style: '--width: 200px;',
    })
    const query = new URLSearchParams(window.location.search)
    const registeredScript = query.get('registered_script')
    const deletedScript = query.get('deleted_script')
    const scriptNotFound = query.get('script_not_found') === '1'
    if (registeredScript || deletedScript || scriptNotFound) {
        query.delete('registered_script')
        query.delete('deleted_script')
        query.delete('script_not_found')
        const remainingQuery = query.toString()
        window.history.replaceState(
            {},
            '',
            `${window.location.pathname}${remainingQuery ? `?${remainingQuery}` : ''}${window.location.hash}`
        )
    }
    if (registeredScript) {
        window.maestro.displayNotification({
            title: 'Script registered',
            type: 'success',
        })
    }
    if (deletedScript) {
        window.maestro.displayNotification({
            title: 'Script deleted',
            description: `${deletedScript} was deleted.`,
            type: 'success',
        })
    }

    if (scriptNotFound) {
        window.maestro.displayNotification({
            title: 'Script not found in this tenant',
            description: 'Select a different script',
            type: 'info',
        })
    }

    let selectedScript: string | null = null
    let currentVersions: VersionEntry[] = []

    async function navigateTo(
        name: string | null,
        versionId: string | null
    ): Promise<void> {
        highlightScript(name)

        if (!name) {
            selectedScript = null
            currentVersions = []
            resetVersionsPane()
            resetMainPane()
            resetTopBar(null)
            return
        }

        if (name !== selectedScript) {
            selectedScript = name
            const result = await selectScript(name, versionId)
            currentVersions = result.versions
        } else if (versionId) {
            highlightVersion(versionId)
            await loadVersionContent(versionId, currentVersions, name)
        }
    }

    ;(window as any).refreshVersions = async () => {
        if (!selectedScript) return
        const { id: currentId } = parsePath()
        let versions: VersionEntry[]
        try {
            versions = await fetchVersions(selectedScript)
        } catch {
            const loading = getEl('versions-loading')
            if (loading) loading.style.display = 'none'
            const empty = getEl('versions-empty')
            if (empty) {
                empty.style.display = 'block'
                empty.textContent = 'Failed to load versions'
            }
            return
        }
        currentVersions = versions
        const targetId =
            currentId ?? (versions.length > 0 ? versions[0].id : null)
        renderVersionsList(versions, selectedScript, targetId)
        if (targetId)
            await loadVersionContent(targetId, versions, selectedScript)
    }

    // Initial load from URL
    const { name, id } = parsePath()
    if (name) {
        selectedScript = name
        selectScript(name, id).then((result) => {
            currentVersions = result.versions
        })
    }

    // Hash change (e.g. clicking a shared #L50 or #L10-L20 link)
    window.addEventListener('hashchange', () => {
        const range = parseLineFromHash()
        if (!range) return
        const el = getEl<MonacoEditorEl>('script-explorer-code-editor')
        if (el?.editor && el?.monaco)
            highlightLines(el.editor, el.monaco, range, true)
    })

    // Back/forward navigation
    window.addEventListener('popstate', () => {
        const { name, id } = parsePath()
        navigateTo(name, id)
    })

    // Cmd+F (Mac) / Ctrl+F (Linux/Windows) hooks into Monaco's find widget
    const isMac = window.maestro.platform.isMac
    document.addEventListener('keydown', (e) => {
        const modifierPressed = isMac ? e.metaKey : e.ctrlKey
        if (modifierPressed && e.key === 'f') {
            const el = getEl<MonacoEditorEl>('script-explorer-code-editor')
            if (el?.editor && el.style.display !== 'none') {
                e.preventDefault()
                el.editor.focus()
                el.editor.trigger('keyboard', 'actions.find', undefined)
            }
        }
    })

    scriptsList.addEventListener('click', async (ev) => {
        const a = (ev.target as HTMLElement).closest('a[data-script-name]')
        if (!a) return
        ev.preventDefault()
        const name = a.getAttribute('data-script-name')
        if (!name) return
        window.history.pushState(
            {},
            '',
            withQuery(`/script/${encodeURIComponent(name)}`)
        )
        await navigateTo(name, null)
    })

    versionsItems?.addEventListener('click', async (ev) => {
        const a = (ev.target as HTMLElement).closest('a[data-version-id]')
        if (!a) return
        ev.preventDefault()
        const id = a.getAttribute('data-version-id')
        if (!id) return
        if (selectedScript)
            window.history.pushState(
                {},
                '',
                withQuery(
                    `/script/${encodeURIComponent(selectedScript)}/${encodeURIComponent(id)}`
                )
            )
        highlightVersion(id)
        await loadVersionContent(id, currentVersions, selectedScript!)
    })
}

if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', run)
} else {
    run()
}
