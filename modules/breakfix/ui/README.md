# Break-Fix UI

This package renders History Events at `/breakfix/history` and History Analytics
at `/breakfix/analytics`. It uses `sdk/history` for event reads and the shared
HTML table for filtering, grouping, pagination, CSV export, and saved columns.
Analytics charts use the existing `/api/v1/history/` APIs.

The history module registers the pages and navigation, including redirects from
`/history` and `/history/analytics`. Existing tenant configurations continue to
provide these pages without enabling the Break-Fix workflow module. Both the
pages and redirects require the node-view scope. Redirects preserve filters and
tenant selection; data queries use the tenant in the request context.

`New` accepts the database pool, Temporal UI URL, ticket-link settings, and logger.
`RegisterAuthorizedRoutes` installs the canonical page handlers, and
`Navigation` supplies their navigation items. The package does not register a
Starlark module, start workflows, or mutate repair episodes.
