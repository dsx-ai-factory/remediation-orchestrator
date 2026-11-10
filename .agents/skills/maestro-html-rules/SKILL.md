---
name: maestro-html-rules
description: "Use when working on files matching **/*.html, **/*.go, **/*.js, **/*.jsx, **/*.ts, **/*.tsx. Applies Remediation Orchestrator html template guidelines."
---

<!-- Generated file: .agents/skills/maestro-html-rules/SKILL.md. Edit `.rules-source/` and run `bazel run //.rules-source:generate-rules`. -->

<!-- Source: .rules-source/maestro-html-rules.md -->
<a id="maestro-html-template-guidelines"></a>

# Remediation Orchestrator HTML Template Guidelines

> Guidelines for writing HTML templates in Remediation Orchestrator using the custom NVIDIA Elements component library, Tailwind CSS skin and Go template syntax.
> Applies to HTML templates and Go UI handlers in this repository.

## UI Error Responses

- Use the shared `htmlutil` error renderers for UI page failures instead of returning raw text through `http.Error`, `http.NotFound`, or a JSON error payload:

  | HTTP status | Renderer |
  | --- | --- |
  | 404 | `htmlutil.WriteNotFound(w, r, message)` |
  | 500 | `htmlutil.WriteInternalServerError(w, r, message)` |
  | 503 | `htmlutil.WriteServiceUnavailable(w, r, message)` |

- Call the renderer before writing headers or a response body, and return immediately afterward. Preserve the error status; do not redirect to an error page.
- Pass a fixed, user-safe message, never `err.Error()` or `%v` of an error. The helpers show the message as is.
- Return bad client input as 400 with `http.Error`; `htmlutil` has no 400 page. Say what the user should fix.
- Log the underlying error once, at the call site, with `ErrorContext(r.Context(), ...)` on the handler's logger or `slog`. Put IDs in log attributes, not the message.
- Preserve API, HTMX, background-request, and streaming-export response contracts. JSON-only requests must not receive a full HTML error page. These helpers preserve plain-text messages; they do not create JSON error objects.
- For shared wrappers, identify page routes explicitly at registration. Neither an `/api` prefix nor `Accept: text/html` alone reliably distinguishes API routes from UI routes. Middleware that runs before route selection must have explicit route classification before changing shared errors to HTML.
- When changing shared error handling, verify browser page rendering and unchanged non-browser payloads. Include JSON endpoints outside `/api` when the affected routes contain them.

```go
// Use in a UI page handler before writing the response.
if err != nil {
    logger.ErrorContext(r.Context(), "failed to load tenant", "error", err)
    htmlutil.WriteInternalServerError(w, r, "Failed to load tenant")
    return
}

// Avoid returning a raw 500 message from a UI page handler.
http.Error(w, "Failed to load tenant", http.StatusInternalServerError)
```

## Template Structure

Every HTML template in Remediation Orchestrator must:

- Use Go template content blocks: `{{define "content"}} ... {{end}}`
- Follow semantic HTML structure with proper heading hierarchy
- ALWAYS check NVIDIA Elements docs via MCP before writing any frontend code to make sure we're using it effectively
  - The following components are supported by NV Elements; always use them instead of duplicating logic into bespoke components: Accordion, Alert, Avatar, Badge, Breadcrumb, Button, Button Group, Card, Chat Message, Checkbox, Color, Combobox, Copy Button, Datagrid, Integrations, Column Action, Column Alignment, Column Fixed, Column width, Container, Card, Display Settings, Footer, Heatmap, Keynav, Multi Select, Pagination, Panel Detail, Panel Grid, Performance, Placeholder, Row Action, Row Groups, Row Sort, Scroll Height, Single Select, Stripe, Date, Datetime, Dialog, Divider, Dot, Drawer, Dropdown, Dropdown Group, Dropzone, File, Forms, Validation, Actions, Control, Icon, Icon Button, Input, Input Group, Logo, Menu, Month, Notification, Page, Page Header, Page Loader, Pagination, Panel, Progressive Filter Chip, Progress Bar, Progress Ring, Password, Preferences Input, Pulse, Radio, Range, Resize Handle, Search, Select, Skeleton, Sort Button, Star Rating, Steps, Switch, Tabs, Tag, Textarea, Time, Toast, Toggletip, Toolbar, Tooltip, Tree, Week,
- Any HTML elements that begin with `nve-` are Elements components. Refer to the Elements documentation on those when necessary. All of these components should be imported globally and should be available for use at any time on the frontend without additional import logic. If I ask you to implement something with a `nve-` prefix and no other context, assume it's NVIDIA Elements and do the same.
- When dealing with responsive styles applied via `@media` queries, instead utilize Element's "Responsive Layout Viewport Query Syntax" helper syntax. See MCP for more details.
- Only use tailwind for layout-related properties; most other styles come for free when using NVIDIA Elements. Strongly consider using the `nve-layout` attribute when styling NVIDIA Elements components.
- For pages that contain table or grid data, ALWAYS use sdk/htmlutil/table.go / sdk/htmlutil/templates/table.html. For new table functionality, extend this template instead of creating entirely new table / grid components. Do not manually use `nve-grid` anywhere unless it's within these files.
    - This is applicable even for small tables that are small portions of any given page.
    - When creating columns whose content contains links, use the `Href` property on `Column` instead of inlining anchor tags.
        - You should never need to create an "Open" button/action within cells of this table. Creating an `Href` for one of the columns to open the underlying row is always preferred.
    - For pages with tables that have filters and sorts, utilize the underlying table.go/table.html declarative logic for constructing filter inputs to ensure the most consistent UX. Unless these deal with time periods, avoid manually adding filter/sort controls outside of table.go/table.html
- Do NOT use Kaizen UI styles in any way unless they already exist and are grandfathered in.
- Use `maestro.displayNotification(...)` JavaScript when you need to display temporary alerts/notifications/toasts to the user. Don't implement anything custom for behavior that duplicates this.
- Use `maestro.displayModal(...)` JavaScript when you need to work with dialogs/modals.
- Make sure Go template helpers use `` when declaring an inline string, not "". The latter will conflict with HTML attrs in our linters/formatters.
- Use `` {{staticEntry `foo.tsx`}} `` (bare, not inside `src=`) when the Vite entry, or anything it imports, has `import './Something.css'`. `staticEntry` emits the extracted stylesheets plus the module script. Keep `src="{{staticBundle ...}}"` (or `from '{{staticBundle ...}}'`) when the graph has no extracted CSS, or when the template needs a URL string.
- Link behavior and styling:
    - Links to external websites on a different domain MUST open in a new tab with `target="_blank"` and `rel="noopener noreferrer"`.
    - Same-origin and internal links SHOULD open in the current tab.
    - An internal link MAY open in a new tab when its primary purpose is analytics, diagnostics, observability, or troubleshooting and preserving the current investigation context is useful. Examples include run reports, workflow history, node diagnostics, metrics, traces, logs, agent execution details, and the script version a run executed.
    - Configuration, editing, creation, ordinary detail, and primary navigation links are not analytics links and MUST open in the current tab. A link from a run to the script version it executed is a debugging link, not an ordinary detail link; links to scripts from script lists or navigation MUST still open in the current tab.
    - Ordinary textual links MUST use the NVIDIA Elements `link` text treatment, such as `nve-text="body link"`, `nve-text="body sm link"`, or `nve-text="code sm link"`. Select the font family and size for the link's surrounding content and location.
    - Do not hard-code link colors, underlines, or cursor styles. The Elements `link` text treatment owns those states.
    - An anchor MAY omit the `link` text treatment when its appearance is intentionally owned by a surrounding or nested visual component, such as `nve-button`, `nve-badge`, `nve-icon-button`, or `nve-menu-item`, or when it implements a whole-row link or compact permalink. Keep these exceptions visually consistent with the component or interaction they represent.
- Format timestamps using `{{renderTime .<timestamp_field>}}` for consistent time display across templates. The field should be a `time.Time` type in the struct being rendered. Example: `{{renderTime .StartTime}}`.
- When dealing with eslint, do NOT `eslint-disable` full files. Avoid using `eslint-disable` at all, but if necessary, use `eslint-disable-next-line` with a comment explaining why.

Example template:

```html
{{define "content"}}
<main nve-layout="column gap:lg pad:lg align:horizontal-stretch">
    <h1 nve-text="heading">main</h1>
    <p nve-text="body">page content</p>
</main>
{{end}}
```

## Shared Page Headers

Pages using `sdk/htmlutil/layout/layout.html` must use the shared page-header blocks instead of building another title row:

- Each rendered page must have exactly one `<h1>`. The shared layout already renders it, so default-layout page content must not add another `<h1>`. A page using `ContentLayoutType: "None"` must render its own single `<h1>`.
- Put badges and non-interactive status indicators next to the title in `{{define "titleBadges"}}`.
- Put interactive buttons and menu triggers in `{{define "pageActions"}}`.
- Put controls that filter a single table, such as clickable count badges, in the content block in a right-aligned row directly above that table, not in the page header.
- Put passive information such as a “Last updated” timestamp in `{{define "pageMetadata"}}`. Metadata always shares the title row after the actions and aligns to the far right, whether or not the page has a description.
- Put controls that scope the page content, such as a time-range picker, in `{{define "pageDescriptionActions"}}`. They share the description row and align to the far right. The block renders only when the page has a description.
- When adding or reviewing a page or title-line action, suggest these shared blocks and the conventions below rather than introducing page-specific header layout or spacing.

Keep title-line controls visually consistent:

- Use `size="sm"` for title-line `nve-button` controls.
- Use `interaction="emphasis"` for the primary Create, New, or Onboard action.
- Use `container="flat"` for low-emphasis utility actions and compact title-line selects.
- Use semantic `interaction` values such as `destructive` instead of hard-coded button colors.
- Use `<nve-icon name="add" size="sm">` for Create, New, and Onboard actions unless a different icon communicates a materially different action.
- For button-styled navigation, put the anchor inside `nve-button`; never wrap `nve-button` in an anchor.
- Keep specialized components such as `temporal-button` when they provide behavior beyond a normal button, but place them in the appropriate shared block.

## Typography Hierarchy

- Heading sizes may decrease or remain consistent as content moves from top to bottom within a page or section; they must never increase. Sibling headings at the same semantic level must use a consistent size.
- Use semantic `<h1>` through `<h6>` elements and NVIDIA Elements `nve-text` typography. The supported `heading` size modifiers are `xl`, `lg`, `sm`, and `xs`; omit the size modifier for the default heading size. Do not use unsupported modifiers such as `md` or `large`.
- Use numeric NVIDIA Elements font-size variables such as `--nve-ref-font-size-200`; variables with `sm`, `md`, or `lg` suffixes do not exist.
- Display values such as KPIs are not structural headings and may use larger display typography when appropriate.

## Adding new NVIDIA Elements components to the bundle

See `sdk/staticfiles/global_web_components.ts` for where to place the `define.ts` files. Check this file any time you write or modify code with NVIDIA elements to make sure we are already importing the relevant components.

## Layout Patterns

### Flex Containers

See examples below for layout variants. Note that Elements has support for other properties as well.
```html
<!-- Simple horizontal layout with spacing -->
<div nve-layout="row gap:sm">
  <nve-button>Save</nve-button>
  <nve-button>Cancel</nve-button>
  <nve-button>Delete</nve-button>
</div>

<!-- Centered vertical layout with padding -->
<section nve-layout="column gap:md pad:lg align:center">
  <h2>Welcome</h2>
  <p>Create beautiful layouts with ease</p>
  <nve-button>Get Started</nve-button>
</section>

<!-- Responsive grid layout using semantic HTML -->
<section nve-layout="grid gap:md span-items:3 pad:xl">
  <nve-card>Feature 1</nve-card>
  <nve-card>Feature 2</nve-card>
  <nve-card>Feature 3</nve-card>
</section>

<!-- Viewport Query Syntax -->
<!-- Breakpoints: sm = 576px, md = 768px, lg = 1024px, xl = 1280px, xxl = 1440px -->
<section nve-layout="column @md|row @lg|gap:xl">
  <nve-card></nve-card>
  <nve-card nve-display="@lg|hide"></nve-card>
</section>
```

## Build Integration

When adding new HTML templates:

1. Place template in the module's templates directory:

    ```
    modules/yourmodule/templates/your_template.html
    ```

2. Run Gazelle:

    ```bash
    bazel run //tools/gazelle
    ```

3. Verify the template appears in your module's BUILD.bazel:

    ```python
    filegroup(
        name = "templates",
        srcs = [
            "templates/your_template.html",
        ],
        visibility = ["//visibility:public"],
    )
    ```

4. Add the copy_to_bin target if it doesn't exist:

    ```python
    load("@aspect_bazel_lib//lib:copy_to_bin.bzl", "copy_to_bin")

    copy_to_bin(
        name = "templates_copy_to_bin",
        srcs = [":templates"],
        visibility = ["//visibility:public"],
    )
    ```

## Checklist

### Required

- [ ] Template uses `{{define "content"}}` block
- [ ] Semantic HTML structure
- [ ] Proper BUILD file integration
- [ ] UI page errors use the shared renderers before committing a response
- [ ] API and background-request error payloads retain their existing formats

### Recommended

- [ ] Mobile-first responsive design
- [ ] Using consistent component patterns via Elements
- [ ] Proper heading hierarchy
- [ ] Descriptive class names
- [ ] Minimal custom CSS
