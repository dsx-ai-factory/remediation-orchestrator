# Documentation publishing

The Documentation workflow builds the Docusaurus site, REST API reference, and
Starlark reference from the checked-out revision. It follows the repository's
existing CI event model: branch pushes, approved PR copies, merge groups, and
manual runs. It uploads a `github-pages` artifact for inspection. Only push or
manual runs on the default branch can deploy, after activation.

The projection includes only reviewed documentation pages and static assets.
Generated module references also have to match `docs/public-scope.json` and the
source compliance classifications. The artifact audit checks references and URL
hosts in rendered prose, examples, and reference data before uploading the site.
New scope entries require a content review; automated checks cannot establish
whether an unfamiliar name or explanation is confidential.

## Maintainer setup

1. Enable GitHub Pages with **GitHub Actions** as its publishing source.
2. Choose the Pages visibility appropriate for the current preview. A private
   repository does not automatically make its Pages site private. For an
   access-restricted preview, configure private Pages access before activation;
   do not activate public hosting for evaluation-only content.
3. Configure the `github-pages` environment to allow deployments only from the
   default branch. Apply any required reviewer protection there.
4. Ensure the existing `BUILDBUDDY_ORG_API_KEY` repository secret is available to
   the build job, just as it is for the other Bazel workflows.
5. Set the repository Actions variable `DOCS_PAGES_ENABLED=true`, then run the
   Documentation workflow on the default branch.

With activation off, builds still validate the site under the standard project
path `/remediation-orchestrator/`, and no Pages configuration is required. With
activation on, default-branch builds read the existing Pages configuration and
use its origin and base path. The workflow does not enable Pages or change its
visibility, domain, or DNS.

## Custom domain

After the docs domain is cleared and registered, configure the custom domain in
the repository's Pages settings and point its DNS at GitHub Pages. Verify domain
ownership and enable HTTPS there. Rerun the default-branch workflow after changing
the domain so the site is rebuilt with the new canonical URL and base path.

Actions-based Pages deployments take their domain from the repository settings;
no hardcoded hostname or `gh-pages` branch is needed in the generated source.

## Release integration

The scaffold publishes the default branch on push or manual dispatch after
activation. Publishing documentation from an approved release revision will be
wired to the release workflow once that workflow's approval and revision
selection contract is settled. A tag alone does not publish documentation.

## Local verification

From the projected repository:

```sh
bazelisk build //docs:build
bazelisk build \
  --define=DOCS_SITE_URL=https://docs.example.com \
  --define=DOCS_BASE_URL=/preview/ \
  //docs:pages_build
```

The first command writes `out/bin/docs/build`; the second writes
`out/bin/docs/pages`. Both run the reference generators and fail on broken links.
The workflow also checks rendered local links, downloads, and assets:

```sh
python3 .github/scripts/check_docs_links.py out/bin/docs/pages \
  --site-url=https://docs.example.com/preview/ --scope=docs/public-scope.json
```

Serve the second output with a static server mounted at `/preview/` to check its
navigation, search, downloads, and assets under a non-root path.

See [GitHub's Pages workflow documentation](https://docs.github.com/en/pages/getting-started-with-github-pages/using-custom-workflows-with-github-pages)
and [Pages access control](https://docs.github.com/en/enterprise-cloud@latest/pages/getting-started-with-github-pages/changing-the-visibility-of-your-github-pages-site)
for repository setup details.
