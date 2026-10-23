# Remediation Orchestrator docs

<a id="maestro-docs"></a>

This site uses [Docusaurus 3.10](https://docusaurus.io/docs); see its documentation for Markdown/MDX, configuration, and theming.

The public module contains reviewed product documentation. New pages, static
downloads, screenshots, and generated module references require explicit inclusion
in the projection's documentation scope. Unreviewed files block export until they
are reviewed or moved outside the public module. Examples must use capabilities shipped
in the projection, generic identifiers, and placeholder credentials. Keep
deployment-specific procedures and private script references out of that scope.

Separate documentation by audience:

- Product documentation covers module contracts, generic examples,
  authentication behavior, safety warnings, and supported deployment requirements.
- Internal operational documentation covers environment configuration, private
  integration contracts, deployment policy, approvals, and incident response.
- Internal engineering documentation covers classification evidence,
  compatibility blockers, and internal publication administration.

Keep internal procedures in the internal operations wiki. Internal pages should
link to shared product guides instead of duplicating them. Reviewed product pages
are projected as whole files; do not embed sections that require removal during
projection. Exclusion from the current documentation release does not establish
that a guide is confidential. Review excluded guides separately before publishing
them. Use generic identifiers and placeholder credentials in all examples.

Add or edit documentation in `docs/`; the sidebar is built from that directory. For site styling or components, edit `src/`. Change `docusaurus.config.ts` only for site-wide configuration.
Append `?raw` when importing `.yml` as code-block text; normal Markdown file links remain downloadable.

Do not edit generated content under `docs/reference/api/`, `docs/reference/starlark/` or `docs/deployment/helm/`. The Helm pages, served from `/docs/deployment/helm/index`, come from the [canonical Helm guides](../helm/) listed in the [publication inventory](helm_docs.json); edit those guides instead.

An inventory `page` is a route below `/docs/deployment/helm/`: one or more slash-separated kebab-case segments, such as `index` or `quick-start/local-k8s`. Inventory order sets each page's sidebar position; keep each group's pages together. Pages directly under `quick-start/`, `configuration/`, `operations/` and `reference/` appear in the Helm sidebar's Quick Start, Configuration, Operations and Reference categories, in that fixed set, each placed at the position of its first page; the generator omits a category with no pages. Helm pages turn off Docusaurus's previous and next links, because they are independent tasks rather than a reading sequence: connect them with explicit links where a reader needs the next task.

The Docusynx export converts every Helm page from its generated Markdown source, which keeps shell line breaks, code-block languages and the Mermaid diagram intact. The Helm generator rewrites only real Markdown link destinations: code, raw HTML, escaped text and link titles stay literal, even when they look like links. Inline links, images and reference definitions are recognized wherever CommonMark accepts them, including destinations on the next line and definitions inside block quotes or lists. Source and edit links point back to the canonical Helm files.

Use paths relative to the current guide for links within this repository.
This keeps the links usable when browsing the source.

The Helm generator maps published guides to site URLs. Other files, including
the application README, link to their GitHub source. Queries and fragments are
preserved. Links outside the application repository are rejected.

Application guides under `docs/docs/` must use default Docusaurus routes.
The generator does not read `slug` or `id` front matter.

Run the docs locally from the application root, the directory that contains `docs/`:

```sh
bazel run //docs:serve
```

Open <http://localhost:3000>. Before submitting, run `bazel build //docs:build` from the same directory.

To verify a Pages build with its canonical URL and a non-root path:

```sh
bazel build \
  --define=DOCS_SITE_URL=https://docs.example.com \
  --define=DOCS_BASE_URL=/preview/ \
  //docs:pages_build
```

Both builds generate the API, Starlark, and Helm pages and fail on broken links.
The Pages workflow reads the deployed site's URL and base path from the
repository's existing GitHub Pages settings. See
[Pages setup](../.github/PAGES.md)
for activation, access control, domain configuration, and release integration.
