# CodeMirror Themes

This directory contains custom CodeMirror themes for the Remediation Orchestrator REPL interface. Each theme consists of two files: a JavaScript file defining the syntax highlighting rules and a CSS file defining the colors for both light and dark modes.

## Theme Structure

Each theme follows this naming convention:
- `{theme-name}.js` - Defines the tag highlighter and syntax highlighting rules
- `{theme-name}.css` - Defines the colors for light and dark modes

### Available Themes

- **Basic** (`basic.js`, `basic.css`) - Simple, clean theme with good contrast
- **GitHub** (`github.js`, `github.css`) - GitHub-style syntax highlighting
- **Material** (`material.js`, `material.css`) - Material Design color palette
- **Solarized** (`solarized.js`, `solarized.css`) - Solarized color scheme
- **Tokyo** (`tokyo.js`, `tokyo.css`) - Tokyo Night/Day theme
- **VSCode** (`vscode.js`, `vscode.css`) - Visual Studio Code theme
- **Xcode** (`xcode.js`, `xcode.css`) - Xcode-style theme

## How Themes Work

### 1. JavaScript Highlighter (`{theme-name}.js`)

The JavaScript file defines how CodeMirror maps syntax tokens to CSS classes:

```javascript
import { tagHighlighter, tags as t } from "@lezer/highlight"

export const themeNameHighlighter = tagHighlighter([
    {
        tag: t.keyword,
        class: "theme-style-keyword",
    },
    {
        tag: [t.string, t.special(t.string)],
        class: "theme-style-string",
    },
    // ... more token mappings
]);
```

**Key Concepts:**
- `tagHighlighter` creates a syntax highlighter that maps Lezer tags to CSS classes
- `tags as t` provides access to all available syntax tokens
- Each mapping associates one or more tags with a CSS class name
- The CSS class name should follow the pattern: `{theme-name}-style-{token-type}`

### 2. CSS Styling (`{theme-name}.css`)

The CSS file defines colors for both light and dark modes using TailwindCSS:

```css
@import "tailwindcss";

div[data-theme="theme-name"] .cm-editor {
    @apply bg-[#background-color] dark:bg-[#dark-background] text-[#foreground-color] dark:text-[#dark-foreground];

    .theme-style-keyword {
        @apply text-[#light-color] dark:text-[#dark-color];
    }

    .theme-style-string {
        @apply text-[#light-color] dark:text-[#dark-color];
    }
    /* ... more style definitions */
}
```

**Key Concepts:**
- Uses `data-theme="theme-name"` attribute to scope styles
- `.cm-editor` targets the CodeMirror editor container
- `@apply` uses TailwindCSS utility classes
- `dark:` prefix applies styles in dark mode
- `bg-[#hex]` and `text-[#hex]` allow custom hex colors

## Integration Points

### 1. Editor Integration (`editor.js`)

Themes are imported and applied in the main editor file:

```javascript
import { themeNameHighlighter } from "./themes/theme-name"

const commonExtensions = [
    // ... other extensions
    syntaxHighlighting(themeNameHighlighter),
    // ... more themes
];
```

### 2. CSS Import (`tailwind.css`)

Theme CSS files are imported in the main stylesheet:

```css
@import "./themes/theme-name.css";
```

### 3. Build Configuration (`BUILD.bazel`)

Theme files are included in the build:

```python
srcs = [
    # ... other files
    "themes/theme-name.css",
    # ... more themes
],
```

### 4. UI Integration (`maestro_repl.js`)

Themes are made available in the theme selector:

```javascript
<select value={theme} onChange={handleThemeChange}>
    <option value="theme-name">Theme Name</option>
    // ... other themes
</select>
```

## Creating New Themes with Cursor

To create a new theme, ask Cursor to help you with the following steps:

### Step 1: Find a Reference Theme

Ask Cursor to find a theme from the [react-codemirror themes repository](https://github.com/uiwjs/react-codemirror/tree/master/themes) or another CodeMirror theme source. For example:

```
"Can you help me create a new theme called 'Dracula'? Here's the reference theme from react-codemirror: https://github.com/uiwjs/react-codemirror/tree/master/themes/dracula"
```

### Step 2: Create the JavaScript Highlighter

Ask Cursor to create the JavaScript file:

```
"Create a new dracula.js file that defines the tag highlighter for the Dracula theme, following the same pattern as the existing themes in this directory."
```

### Step 3: Create the CSS File

Ask Cursor to create the CSS file:

```
"Create a new dracula.css file with the Dracula theme colors for both light and dark modes, following the same pattern as the existing theme CSS files."
```

### Step 4: Integration

Ask Cursor to integrate the new theme:

```
"Update the necessary files to integrate the new Dracula theme: editor.js, tailwind.css, BUILD.bazel, and maestro_repl.js"
```

## Example Cursor Request

Here's a complete example of how to ask Cursor to create a new theme:

```
I want to add a new "Dracula" theme to my CodeMirror themes. Can you:

1. Fetch the Dracula theme implementation from https://github.com/uiwjs/react-codemirror/tree/master/themes/dracula
2. Create dracula.js with the tag highlighter following the same pattern as the existing themes
3. Create dracula.css with the Dracula colors for both light and dark modes
4. Update editor.js to import and use the dracula highlighter
5. Update tailwind.css to import the dracula CSS
6. Update BUILD.bazel to include both dracula files
7. Add "Dracula" option to the theme selector in maestro_repl.js

The theme should follow the same structure and naming conventions as the existing themes in this directory.
```

## Theme Development Tips

### Color Selection
- Use high contrast colors for better readability
- Ensure colors work well in both light and dark modes
- Consider colorblind accessibility
- Test with actual Python code to ensure good syntax highlighting

### Token Mapping
- Map similar tokens to the same CSS class for consistency
- Use descriptive class names that indicate the token type
- Follow the existing naming pattern: `{theme-name}-style-{token-type}`

### Testing
- Test the theme with various Python code constructs
- Verify both light and dark modes work correctly
- Check that the theme integrates properly with the REPL interface

## Reference Resources

- [CodeMirror Documentation](https://codemirror.net/docs/)
- [Lezer Highlight Tags](https://lezer.codemirror.net/docs/ref/#highlight.tags)
- [react-codemirror Themes](https://github.com/uiwjs/react-codemirror/tree/master/themes)
- [TailwindCSS Documentation](https://tailwindcss.com/docs) 