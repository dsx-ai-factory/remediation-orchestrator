# Amplitude Analytics (Ampli)

## Overview

This directory contains the **Ampli-generated TypeScript wrapper** for Amplitude analytics in Remediation Orchestrator. It provides type-safe event tracking with auto-generated interfaces and classes that match the tracking plan defined in Amplitude Data.

## Code Structure

```
ui/
├── ampli/                      # Ampli source (this directory)
│   ├── wrapper/
│   │   └── index.ts            # Generated typed SDK wrapper (ampli pull output, git ignored)
│   └── README.md
├── webcomponents/
│   ├── ampli.ts                # Copied from ampli/wrapper/index.ts with API key masked
│   ├── index.ts                # Initializes Amplitude on page load
│   ├── maestro_global.ts       # Exposes ampli on window.maestro for inline scripts
│   └── bulk_progress.ts        # Tracks Bulk Action events
ampli.json                      # Ampli CLI configuration (repo root)
```

## How It Works

1. **Server-side**: The Go backend reads the API key from the `MAESTRO_AMPLITUDE_API_KEY` environment variable (or `--amplitude-api-key` flag) and injects it into the HTML layout via a `<meta name="amplitude-api-key">` tag.

2. **Client-side initialization** (`webcomponents/index.ts`):
   - Reads the API key from the meta tag
   - If present, calls `ampli.load()` with the key and autocapture configuration
   - Identifies the user via a hashed email from `<meta name="maestro-user-id">`
   - If no API key is present, loads Ampli in disabled mode (no events are sent)

3. **Event tracking**:
   - **Typed events**: Use `ampli.nodeAction(...)`, `ampli.bulkAction(...)`, `ampli.modalOpened(...)`, etc.
   - **Inline scripts** (Go templates): Access via `maestro.ampli.nodeAction(...)` on the global `window.maestro` object
   - **Autocapture**: Sessions, element interactions, form interactions, and file downloads are tracked automatically

## Regenerating the Ampli Wrapper

When the Tracking Plan is updated in Amplitude Data, regenerate the wrapper from the **repo root**:

```bash
# Install the Ampli CLI (if not already installed)
npm install -g @amplitude/ampli

# Authenticate (opens browser)
ampli login

# Pull the latest tracking plan and regenerate the wrapper
ampli pull web -p ui/ampli/wrapper
```

This updates `ui/ampli/wrapper/index.ts` based on the `ampli.json` configuration at the repo root. Run the following command to copy the file to ui/webcomponents/ampli.ts

```
cp ui/ampli/wrapper/index.ts ui/webcomponents/ampli.ts && \
sed -i "s/dcamaestro: '.*'/dcamaestro: '' \/\/ API key is stored in environment variable MAESTRO_AMPLITUDE_API_KEY/" ui/webcomponents/ampli.ts && \
perl -0pi -e "s/  plan: \{\n(?:    [a-zA-Z]+: '[^'\n]*',?\n)+  \},\n//; s/^ *\* \[(?:View Tracking Plan|Full Setup Instructions|View in Tracking Plan)\]\(https:[^\n]+\)\n//mg" ui/webcomponents/ampli.ts
```

The last step removes the tracking-plan metadata and links, which belong to our Amplitude workspace.


## Important Rules

### Do NOT check in the API key

The generated `ampli/index.ts` contains an `ApiKey` map. After running `ampli pull`, the CLI may populate this with the actual API key:

```typescript
export const ApiKey: Record<Environment, string> = {
  dcamaestro: 'abc123...'  // DO NOT COMMIT THIS
};
```

**Before committing, always reset the key to an empty string:**

```typescript
export const ApiKey: Record<Environment, string> = {
  dcamaestro: '', // API key is stored in environment variable MAESTRO_AMPLITUDE_API_KEY
};
```

The real API key is injected at runtime via the `MAESTRO_AMPLITUDE_API_KEY` environment variable. While the Amplitude API key is not a secret (it only allows sending events, not reading data), keeping it out of source control avoids:
- False positives from secret scanners blocking commits
- Hardcoding environment-specific values
- Needing code changes to rotate keys

### ESLint exclusion

The file `ui/webcomponents/ampli.ts` is excluded from ESLint in `eslint.config.mjs` because it is a generated file with its own conventions that may conflict with project lint rules.

## Tracked Events

| Event | Method | Where |
|-------|--------|-------|
| Bulk Action | `ampli.bulkAction(...)` | `bulk_progress.ts` |
| Node Action | `ampli.nodeAction(...)` | `node.html` (via `maestro.ampli`) |
| Modal Opened | `ampli.modalOpened(...)` | `maestro_global.ts` |
| Modal Submitted | `ampli.modalSumitted(...)` | `maestro_global.ts` |
| Modal Error | `ampli.modalError(...)` | `maestro_global.ts` |
| Page Views | autocapture | Automatic |
| Sessions | autocapture | Automatic |
| Element Interactions | autocapture | Automatic |
| Form Interactions | autocapture | Automatic |
| File Downloads | autocapture | Automatic |

### Validation

Run ampli status to verify event tracking implement in source code.

```bash
$ampli status
✔ Verifying event tracking implementation in source code
 ✔ Bulk Action (4 locations)
 ✔ Modal Error (3 locations)
 ✔ Modal Opened (3 locations)
 ✔ Modal Sumitted (6 locations)
 ✔ Node Action (2 locations)
✔ All events tracked 5 found, 5 total
✔ Your branch is up to date.
```
