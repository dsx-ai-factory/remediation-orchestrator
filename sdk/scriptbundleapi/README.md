# Bundle editing

The editor and repository uploader can both update the same tenant's scripts.
They use separate routes because an editor intentionally removes scripts, while
repository uploads preserve scripts omitted from their payload unless the tenant
config sets `uploads_remove_omitted_scripts = true`. Both validate complete
bundles and activate them atomically. The editor's frontend wiring is separate.

## Editor contract

1. `GET /api/v1/tenant/{tenantID}/edit/bundle` requires `script:read`. It returns
   the complete visible bundle, including shared scripts and manifest requirements,
   with an ETag such as `"script-bundle-generation-7"`:

   ```json
   {
     "schema_version": 1,
     "manifest": {"schema_version": 1, "scripts": {"root": "scripts"}},
     "files": [{"path": "scripts/example.star", "content": "value = 1\n"}]
   }
   ```

2. Edit that payload in memory. Add or replace a file for Save, or omit it for
   Delete. Preserve the manifest and every other file.

3. `PUT /api/v1/tenant/{tenantID}/edit/bundle` accepts the complete edited payload
   with `Content-Type: application/json` and the GET ETag in `If-Match`. It requires
   `script:write`, plus `script:admin` if the server's plan removes any scripts.

The path tenant is authoritative. The route selects editing behavior, not a
caller-provided origin or header. Any caller with the required permissions can
use it. A successful PUT returns HTTP 200, the resulting ETag, and
`{outcome, tenant_id, generation}`. A current-generation identical submission
can return `already_active`.

The server plans the exact submitted bundle and passes it to the release engine.
The first successful PUT adopts existing legacy scripts automatically. Scripts,
dependency pins, workflow metadata, and traffic policies are committed together.
Archived scripts are excluded from GET, and stored source is returned without
executing it so invalid scripts can still be repaired.

## Validation and concurrency

- Missing `If-Match` returns 428; malformed JSON or generation headers return 400.
- Invalid bundles return 422 with validation diagnostics. Removing a required
  dependency or deleting the last script is invalid. GET can return an empty
  bundle so the editor can add its first script.
- Removing a script with a traffic policy is rejected; editing does not clear
  policies or remove stable history automatically.
- A stale generation returns 412. Reload and reconcile the edit; do not silently
  resubmit old contents with a newer ETag. Generation and active configuration are
  checked again under the tenant lock, including identical editor submissions.
- Failed writes leave active script state unchanged.

The existing `POST /api/v1/tenant/{tenantID}/bundle/plan` and
`PUT /api/v1/tenant/{tenantID}/bundle` preserve omitted live scripts before final
validation, unless the tenant config sets `uploads_remove_omitted_scripts = true`.
Thus an unrelated repository upload retains an editor-created script,
but uploading the same name can replace its contents. A later upload containing
a deliberately deleted name can recreate it. Validation covers the complete
resulting set, regardless of where its scripts came from.
