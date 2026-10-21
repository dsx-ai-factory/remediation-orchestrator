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

Do not edit generated content under `docs/reference/api/` or `docs/reference/starlark/`.

Run the docs locally from the `remediation-orchestrator` module root:

```sh
bazel run //docs:serve
```

Open <http://localhost:3000>. Before submitting, run `bazel build //docs:build`.

To verify a Pages build with its canonical URL and a non-root path:

```sh
bazel build \
  --define=DOCS_SITE_URL=https://docs.example.com \
  --define=DOCS_BASE_URL=/preview/ \
  //docs:pages_build
```

Both builds generate the API and Starlark references and fail on broken links.
The Pages workflow reads the deployed site's URL and base path from the
repository's existing GitHub Pages settings. See
[Pages setup](https://github.com/dsx-ai-factory/remediation-orchestrator/blob/main/.github/PAGES.md)
for activation, access control, domain configuration, and release integration.
