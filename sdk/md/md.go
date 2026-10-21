// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package md

import (
	"bytes"
	"fmt"
	"html"
	"io"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	goldmarkhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/util"
	"go.abhg.dev/goldmark/toc"
)

// nveCodeBlockLanguages maps common language identifiers to nve-codeblock supported languages
var nveCodeBlockLanguages = map[string]string{
	"bash":       "bash",
	"sh":         "bash",
	"shell":      "bash",
	"zsh":        "bash",
	"css":        "css",
	"go":         "go",
	"golang":     "go",
	"html":       "html",
	"htm":        "html",
	"javascript": "javascript",
	"js":         "javascript",
	"json":       "json",
	"markdown":   "markdown",
	"md":         "markdown",
	"python":     "python",
	"py":         "python",
	"starlark":   "python", // starlark uses python syntax highlighting
	"star":       "python",
	"toml":       "toml",
	"typescript": "typescript",
	"ts":         "typescript",
	"xml":        "xml",
	"yaml":       "yaml",
	"yml":        "yaml",
}

// mapToNveLanguage converts a code fence language to an nve-codeblock language
// Returns the mapped language, or empty string if not supported (will render without language attr)
func mapToNveLanguage(lang string) string {
	lang = strings.ToLower(strings.TrimSpace(lang))
	if mapped, ok := nveCodeBlockLanguages[lang]; ok {
		return mapped
	}
	return ""
}

// ToAnchorID converts text to an anchor ID matching goldmark's auto heading ID format.
// This function is exported so it can be used by other packages (e.g., nav generators)
// to ensure consistent ID generation.
func ToAnchorID(text string) string {
	// Lowercase and replace spaces with hyphens
	id := strings.ToLower(text)
	id = strings.ReplaceAll(id, " ", "-")
	// Remove special characters except hyphens and underscores
	var result strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			result.WriteRune(r)
		}
	}
	return result.String()
}

// RenderOptions configures the markdown renderer behavior
type RenderOptions struct {
	// DisableHeadingAnchors disables the hover-visible # permalink on headings
	DisableHeadingAnchors bool

	// Untrusted disables raw HTML and dangerous URLs in user or model content.
	Untrusted bool
}

// NveRenderer renders markdown elements with NVE Elements styling
type NveRenderer struct {
	goldmarkhtml.Config
	options RenderOptions
}

// NewNveRenderer creates a new renderer for NVE Elements styled markdown
func NewNveRenderer(opts RenderOptions) renderer.NodeRenderer {
	return &NveRenderer{options: opts}
}

// RegisterFuncs implements renderer.NodeRenderer
func (r *NveRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindFencedCodeBlock, r.renderFencedCodeBlock)
	reg.Register(ast.KindCodeBlock, r.renderCodeBlock)
	reg.Register(ast.KindHeading, r.renderHeading)
	reg.Register(ast.KindParagraph, r.renderParagraph)
	reg.Register(ast.KindList, r.renderList)
	reg.Register(ast.KindListItem, r.renderListItem)
	reg.Register(ast.KindBlockquote, r.renderBlockquote)
	reg.Register(ast.KindCodeSpan, r.renderCodeSpan)
	reg.Register(ast.KindLink, r.renderLink)
}

func (r *NveRenderer) renderFencedCodeBlock(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}

	n := node.(*ast.FencedCodeBlock)
	language := string(n.Language(source))
	nveLanguage := mapToNveLanguage(language)

	// Extract code content
	var code bytes.Buffer
	lines := n.Lines()
	for i := 0; i < lines.Len(); i++ {
		line := lines.At(i)
		code.Write(line.Value(source))
	}

	// Render as nve-codeblock
	if nveLanguage != "" {
		_, _ = io.WriteString(w, `<nve-codeblock language="`)
		_, _ = io.WriteString(w, nveLanguage)
		_, _ = io.WriteString(w, `">`)
	} else {
		// Fallback for unsupported languages - still use nve-codeblock but without language
		_, _ = io.WriteString(w, `<nve-codeblock>`)
	}

	// HTML escape the code content
	_, _ = io.WriteString(w, html.EscapeString(code.String()))
	_, _ = io.WriteString(w, `</nve-codeblock>`)

	return ast.WalkContinue, nil
}

func (r *NveRenderer) renderCodeBlock(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}

	n := node.(*ast.CodeBlock)

	// Extract code content
	var code bytes.Buffer
	lines := n.Lines()
	for i := 0; i < lines.Len(); i++ {
		line := lines.At(i)
		code.Write(line.Value(source))
	}

	// Render as nve-codeblock without language (indented code blocks don't have language info)
	_, _ = io.WriteString(w, `<nve-codeblock>`)
	_, _ = io.WriteString(w, html.EscapeString(code.String()))
	_, _ = io.WriteString(w, `</nve-codeblock>`)

	return ast.WalkContinue, nil
}

// HeadingWithAnchor generates an HTML heading with a hover-visible anchor link for permalinks.
// Styles are applied via .maestro-markdown CSS class on the parent container.
func HeadingWithAnchor(level int, id, text string) string {
	return fmt.Sprintf(
		`<h%d id="%s" class="heading-with-anchor">%s <a href="#%s" class="heading-anchor">#</a></h%d>`,
		level, id, text, id, level,
	)
}

func (r *NveRenderer) renderHeading(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*ast.Heading)
	if entering {
		_, _ = io.WriteString(w, `<h`)
		_, _ = io.WriteString(w, string(rune('0'+n.Level)))

		// Include the ID attribute from AutoHeadingID
		var headingID string
		if id, ok := n.AttributeString("id"); ok {
			headingID = string(id.([]byte))
			_, _ = io.WriteString(w, ` id="`)
			_, _ = io.WriteString(w, headingID)
			_, _ = io.WriteString(w, `"`)
		}

		// Add class for hover effect on permalink (only if anchors enabled)
		if !r.options.DisableHeadingAnchors && headingID != "" {
			_, _ = io.WriteString(w, ` class="heading-with-anchor"`)
			// Store ID for use in closing tag - we'll add the anchor there
			n.SetAttributeString("__stored_id", []byte(headingID))
		}

		_, _ = io.WriteString(w, `>`)
	} else {
		// Add permalink anchor before closing tag (only if enabled)
		if !r.options.DisableHeadingAnchors {
			if id, ok := n.AttributeString("__stored_id"); ok {
				headingID := string(id.([]byte))
				_, _ = io.WriteString(w, ` <a href="#`)
				_, _ = io.WriteString(w, headingID)
				_, _ = io.WriteString(w, `" class="heading-anchor">#</a>`)
			}
		}
		_, _ = io.WriteString(w, `</h`)
		_, _ = io.WriteString(w, string(rune('0'+n.Level)))
		_, _ = io.WriteString(w, `>`)
	}
	return ast.WalkContinue, nil
}

func (r *NveRenderer) renderParagraph(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		_, _ = io.WriteString(w, `<p>`)
	} else {
		_, _ = io.WriteString(w, `</p>`)
	}
	return ast.WalkContinue, nil
}

func (r *NveRenderer) renderList(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*ast.List)
	tag := "ul"
	if n.IsOrdered() {
		tag = "ol"
	}
	if entering {
		_, _ = io.WriteString(w, `<`)
		_, _ = io.WriteString(w, tag)
		_, _ = io.WriteString(w, `>`)
	} else {
		_, _ = io.WriteString(w, `</`)
		_, _ = io.WriteString(w, tag)
		_, _ = io.WriteString(w, `>`)
	}
	return ast.WalkContinue, nil
}

func (r *NveRenderer) renderListItem(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		_, _ = io.WriteString(w, `<li>`)
	} else {
		_, _ = io.WriteString(w, `</li>`)
	}
	return ast.WalkContinue, nil
}

func (r *NveRenderer) renderBlockquote(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		_, _ = io.WriteString(w, `<blockquote>`)
	} else {
		_, _ = io.WriteString(w, `</blockquote>`)
	}
	return ast.WalkContinue, nil
}

func (r *NveRenderer) renderCodeSpan(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		_, _ = io.WriteString(w, `<code>`)
	} else {
		_, _ = io.WriteString(w, `</code>`)
	}
	return ast.WalkContinue, nil
}

func (r *NveRenderer) renderLink(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*ast.Link)
	if entering {
		_, _ = io.WriteString(w, `<a href="`)
		destination := n.Destination
		if r.options.Untrusted {
			destination = util.URLEscape(destination, true)
			if goldmarkhtml.IsDangerousURL(destination) {
				destination = nil
			}
		}
		_, _ = io.WriteString(w, html.EscapeString(string(destination)))
		_, _ = io.WriteString(w, `"`)
		if len(n.Title) > 0 {
			_, _ = io.WriteString(w, ` title="`)
			_, _ = io.WriteString(w, html.EscapeString(string(n.Title)))
			_, _ = io.WriteString(w, `"`)
		}
		_, _ = io.WriteString(w, `>`)
	} else {
		_, _ = io.WriteString(w, `</a>`)
	}
	return ast.WalkContinue, nil
}

// nveExtension is a goldmark extension for rendering markdown with NVE Elements styling
type nveExtension struct {
	options RenderOptions
}

// Extend implements goldmark.Extender
func (e *nveExtension) Extend(m goldmark.Markdown) {
	m.Renderer().AddOptions(renderer.WithNodeRenderers(
		util.Prioritized(NewNveRenderer(e.options), 100),
	))
}

func newGoldmark(opts RenderOptions) goldmark.Markdown {
	rendererOptions := []renderer.Option{
		goldmarkhtml.WithHardWraps(),
		goldmarkhtml.WithXHTML(),
	}
	if !opts.Untrusted {
		// Trusted documentation uses explicit HTML anchors.
		rendererOptions = append(rendererOptions, goldmarkhtml.WithUnsafe())
	}
	return goldmark.New(
		goldmark.WithExtensions(extension.GFM),
		goldmark.WithExtensions(&nveExtension{options: opts}),
		goldmark.WithParserOptions(
			parser.WithAutoHeadingID(),
		),
		goldmark.WithRendererOptions(rendererOptions...),
	)
}

// ConvertToHTML converts a markdown string to an HTML string
func ConvertToHTML(source string) (string, error) {
	return ConvertToHTMLWithOptions(source, RenderOptions{})
}

// ConvertToHTMLWithOptions converts a markdown string to an HTML string with custom options
func ConvertToHTMLWithOptions(source string, opts RenderOptions) (string, error) {
	md := newGoldmark(opts)

	var buf bytes.Buffer
	if err := md.Convert([]byte(source), &buf); err != nil {
		return "", err
	}
	return strings.TrimSpace(buf.String()), nil
}

// ConvertToHTMLWithToc converts a markdown string to an HTML string with a toc
func ConvertToHTMLWithToc(source string) (string, error) {
	md := newGoldmark(RenderOptions{})

	// if you're looking at this, you probably want to improve the module docs
	// congrats, you've volunteered
	md.Parser().AddOptions(
		parser.WithAutoHeadingID(),
		parser.WithASTTransformers(
			util.Prioritized(&toc.Transformer{
				Title:    "Contents",
				MaxDepth: 3,
			}, 100),
		),
	)

	var buf bytes.Buffer
	if err := md.Convert([]byte(source), &buf); err != nil {
		return "", err
	}
	return strings.TrimSpace(buf.String()), nil
}
