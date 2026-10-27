# Changelog for Schema 2.1.0

## Changes from 2.0.0 to 2.1.0

### Non-Breaking Changes

#### `cluster_id` is now optional

**2.0.0**: `cluster_id` was listed in the root `required` array, so every
payload had to carry it even though consumers no longer read it.

**2.1.0**: `cluster_id` is removed from `required`. The property definition
remains so producers that still emit it validate cleanly, but it is
deprecated: tenant scoping supersedes it and new producers should omit it.

#### New optional `producer` field

A top-level `producer` object identifies the tool that generated the
document, for provenance and debugging payload differences:

```json
"producer": { "name": "veracity", "version": "0.2.0" }
```

Both `name` and `version` are required when the object is present.

No other fields, definitions, or vocabularies changed. Any valid 2.0.0
payload is a valid 2.1.0 payload after updating `schema_version`.
