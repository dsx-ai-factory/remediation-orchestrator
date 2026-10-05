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

const API_SCRIPT_VERSIONS = (name: string) =>
    `/api/v1/scripts/${encodeURIComponent(name)}/versions`
const API_SCRIPT_VERSION = (id: string) => `/api/v1/script/version/by-id/${id}`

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

function escapeHtml(s: string): string {
    const div = document.createElement('div')
    div.textContent = s
    return div.innerHTML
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
            ? `<nve-button container="flat" size="sm" onclick="toggleTagEditor('${escapeHtml(script.id)}')">Edit Tags</nve-button>`
            : ''
    }
    if (tagEditorContainer) {
        tagEditorContainer.innerHTML = canAdmin()
            ? `<div id="tag-editor-${escapeHtml(script.id)}" class="hidden" style="padding: var(--nve-ref-space-sm); border-bottom: 1px solid var(--nve-ref-border-color);">
            <tag-editor script-id="${escapeHtml(script.id)}" data-tags="${escapeHtml((script.tags ?? []).join(','))}" action="/api/v1/script/${escapeHtml(script.id)}/tags"></tag-editor>
        </div>`
            : ''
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
                : `onclick="openUpdateSplitModal('${escapeHtml(version.id)}', '${escapeHtml(version.designation)}', ${version.traffic_percentage}, '${escapeHtml(version.name)}')"`
            actionsEl.innerHTML = `<span id="blue-green-edit-tooltip-content" hidden><span style="overflow-wrap:break-word">The <maestro-latest-script-tag size="xs" readonly></maestro-latest-script-tag> version cannot be set to less than 100% as <strong style="color:var(--blue-deployment)">Blue Deployment</strong></span></span>
                <nve-button id="blue-green-trigger" popovertarget="blue-green-dropdown" container="flat" size="sm"><span><strong style="color:var(--blue-deployment)">Blue Deployment</strong>: ${version.traffic_percentage}%</span><nve-icon name="caret" direction="down" size="sm"></nve-icon></nve-button>
                <nve-dropdown id="blue-green-dropdown" anchor="blue-green-trigger"><nve-menu>
                    <nve-menu-item ${editAttrs}><nve-icon name="edit" size="sm"></nve-icon> Edit</nve-menu-item>
                    <nve-menu-item onclick="clearStableDesignation('${escapeHtml(version.name)}')"><nve-icon name="cancel" size="sm"></nve-icon> Clear</nve-menu-item>
                </nve-menu></nve-dropdown>`
        } else if (isLatest && hasStable) {
            actionsEl.innerHTML = `<nve-button id="blue-green-trigger" popovertarget="blue-green-dropdown" container="flat" size="sm"><span><strong style="color:var(--green-deployment)">Green Deployment</strong>: ${version.traffic_percentage}%</span><nve-icon name="caret" direction="down" size="sm"></nve-icon></nve-button>
                <nve-dropdown id="blue-green-dropdown" anchor="blue-green-trigger"><nve-menu>
                    <nve-menu-item onclick="openUpdateSplitModal('${escapeHtml(version.id)}', '${escapeHtml(version.designation)}', ${version.traffic_percentage}, '${escapeHtml(version.name)}')"><nve-icon name="edit" size="sm"></nve-icon> Edit</nve-menu-item>
                    <nve-menu-item onclick="clearGreenDesignation('${escapeHtml(version.name)}')"><nve-icon name="cancel" size="sm"></nve-icon> Clear</nve-menu-item>
                    <nve-menu-item onclick="setStableDesignation('${escapeHtml(version.id)}', null, '${escapeHtml(version.name)}', true)"><nve-icon name="branch" size="sm" style="transform: rotate(90deg)"></nve-icon> <span>Set as <strong style="color:var(--blue-deployment)">Blue Deployment</strong></span></nve-menu-item>
                </nve-menu></nve-dropdown>`
        } else {
            actionsEl.innerHTML = `<nve-button container="flat" size="sm" onclick="setStableDesignation('${escapeHtml(version.id)}', null, '${escapeHtml(version.name)}', ${isLatestVersion})"><span>Set as <strong style="color:var(--blue-deployment)">Blue Deployment</strong></span></nve-button>`
        }
    }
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
    container.innerHTML = versions
        .map((v, i) => {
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
            const sel = selectedId === v.id ? ' selected' : ''
            return `<nve-tree-node data-testid="version-item"${sel}>
        <a href="${withQuery(`/script/${escapeHtml(selectedScript)}/${v.id}`)}" class="script-viewer-version-link" data-version-id="${v.id}" style="display:flex; align-items:center; gap:var(--nve-ref-space-xs);">
          <div nve-layout="column gap:xxs" style="flex:1; min-width:0;">
            <div nve-text="body sm"><time-renderer timestamp="${escapeHtml(v.created_at)}"></time-renderer></div>${createdBy}
            <div nve-text="body sm muted" style="font-family: monospace;">${escapeHtml(v.id)}</div>
            ${tagsHtml}${workflowLine}${designationLine}
          </div>${latestBadge}
        </a>
      </nve-tree-node>`
        })
        .join('')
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
    return { name: parts[0] || null, id: parts[1] || null }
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
            placeholder.setAttribute('icon-name', 'exclamation-triangle')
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
                withQuery(`/script/${name}/${targetId}`)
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
    window.maestro.useSharedTooltip({
        id: 'blue-green-edit-tooltip',
        style: '--width: 200px;',
    })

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
        window.history.pushState({}, '', withQuery(`/script/${name}`))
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
                withQuery(`/script/${selectedScript}/${id}`)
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
