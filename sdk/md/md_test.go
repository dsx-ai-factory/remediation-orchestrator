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
	"strings"
	"testing"

	xhtml "golang.org/x/net/html"
)

func TestConvertToHTML(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		contains []string // Check for substrings instead of exact match for complex output
	}{
		// Basic fenced code blocks with language mapping
		{
			name:  "python code block",
			input: "```python\nprint('hello')\n```",
			contains: []string{
				`<nve-codeblock language="python">`,
				`print(&#39;hello&#39;)`,
				`</nve-codeblock>`,
			},
		},
		{
			name:  "go code block",
			input: "```go\nfmt.Println(\"test\")\n```",
			contains: []string{
				`<nve-codeblock language="go">`,
				`fmt.Println(&#34;test&#34;)`,
			},
		},
		{
			name:  "starlark maps to python",
			input: "```starlark\ndef foo():\n    pass\n```",
			contains: []string{
				`<nve-codeblock language="python">`,
				`def foo():`,
			},
		},
		{
			name:  "sh maps to bash",
			input: "```sh\necho hello\n```",
			contains: []string{
				`<nve-codeblock language="bash">`,
			},
		},
		{
			name:  "unknown language renders without language attr",
			input: "```unknownlang\nsome code\n```",
			contains: []string{
				`<nve-codeblock>some code`,
			},
		},

		// HTML entity escaping
		{
			name:  "html entities are escaped",
			input: "```python\nif x < 5 and y > 3:\n    pass\n```",
			contains: []string{
				`x &lt; 5`,
				`y &gt; 3`,
			},
		},

		// Headings (plain HTML, styles in CSS)
		{
			name:  "h1 heading",
			input: "# Main Title",
			contains: []string{
				`<h1`,
				`Main Title`,
				`</h1>`,
			},
		},
		{
			name:  "h2 heading",
			input: "## Section",
			contains: []string{
				`<h2`,
				`Section`,
				`</h2>`,
			},
		},
		{
			name:  "h3 heading",
			input: "### Subsection",
			contains: []string{
				`<h3`,
				`Subsection`,
				`</h3>`,
			},
		},
		{
			name:  "h4 heading",
			input: "#### Minor",
			contains: []string{
				`<h4`,
				`Minor`,
				`</h4>`,
			},
		},
		{
			name:  "h5 heading",
			input: "##### Small",
			contains: []string{
				`<h5`,
				`Small`,
				`</h5>`,
			},
		},

		// Paragraphs (plain HTML, styles in CSS)
		{
			name:  "paragraph",
			input: "This is a paragraph.",
			contains: []string{
				`<p>`,
				`This is a paragraph.`,
				`</p>`,
			},
		},

		// Lists (plain HTML, styles in CSS)
		{
			name:  "unordered list",
			input: "- Item 1\n- Item 2",
			contains: []string{
				`<ul>`,
				`<li>`,
				`Item 1`,
				`Item 2`,
				`</ul>`,
			},
		},
		{
			name:  "ordered list",
			input: "1. First\n2. Second",
			contains: []string{
				`<ol>`,
				`<li>`,
				`First`,
				`Second`,
				`</ol>`,
			},
		},

		// Inline code (plain HTML, styles in CSS)
		{
			name:  "inline code",
			input: "Use the `ssh_connect_test()` function.",
			contains: []string{
				`<code>`,
				`ssh_connect_test()`,
				`</code>`,
			},
		},

		// Links (plain HTML, styles in CSS)
		{
			name:  "link",
			input: "[Click here](https://example.com)",
			contains: []string{
				`<a href="https://example.com">`,
				`Click here`,
				`</a>`,
			},
		},
		{
			name:  "link with title",
			input: `[Example](https://example.com "Example Site")`,
			contains: []string{
				`<a href="https://example.com"`,
				`title="Example Site"`,
			},
		},

		// Blockquotes (plain HTML, styles in CSS)
		{
			name:  "blockquote",
			input: "> This is a quote",
			contains: []string{
				`<blockquote>`,
				`This is a quote`,
				`</blockquote>`,
			},
		},

		// GFM table (unchanged)
		{
			name: "GFM table",
			input: `| Status | Action |
|--------|--------|
| OK | None |`,
			contains: []string{
				`<table>`,
				`<thead>`,
				`<th>Status</th>`,
				`<td>OK</td>`,
				`</table>`,
			},
		},

		// Mixed content
		{
			name: "agent response with code",
			input: `Based on my analysis:

` + "```starlark\nssh_connect_test()\n```" + `

This helps.`,
			contains: []string{
				`<p>`,
				`Based on my analysis:`,
				`<nve-codeblock language="python">`,
				`ssh_connect_test()`,
				`This helps.`,
			},
		},

		// Complex document
		{
			name: "complex document with all elements",
			input: `# Title

Some intro text with ` + "`inline code`" + ` here.

## Section

- Item one
- Item two

> A blockquote

[Link](https://test.com)

` + "```python\nprint('hi')\n```",
			contains: []string{
				`<h1`,
				`<h2`,
				`<code>`,
				`<ul>`,
				`<blockquote>`,
				`<a href=`,
				`<nve-codeblock language="python"`,
			},
		},

		// Edge cases
		{
			name:     "empty code block",
			input:    "```python\n```",
			contains: []string{`<nve-codeblock language="python"></nve-codeblock>`},
		},
		{
			name:  "nested list items",
			input: "- Parent\n  - Child",
			contains: []string{
				`<ul>`,
				`<li>`,
				`Parent`,
				`Child`,
			},
		},
		{
			name:  "bold and italic",
			input: "This is **bold** and *italic*.",
			contains: []string{
				`<strong>bold</strong>`,
				`<em>italic</em>`,
			},
		},
		{
			name:  "raw html is passed through",
			input: "Use <div> tags carefully.",
			contains: []string{
				`<div>`,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := ConvertToHTML(tt.input)
			if err != nil {
				t.Fatalf("ConvertToHTML failed: %v", err)
			}

			for _, substr := range tt.contains {
				if !strings.Contains(result, substr) {
					t.Errorf("Expected output to contain:\n%s\n\nGot:\n%s", substr, result)
				}
			}
		})
	}
}

func TestConvertToHTMLWithOptions_HeadingAnchors(t *testing.T) {
	input := "## Section Title"

	t.Run("anchors enabled by default", func(t *testing.T) {
		result, err := ConvertToHTMLWithOptions(input, RenderOptions{})
		if err != nil {
			t.Fatalf("ConvertToHTMLWithOptions failed: %v", err)
		}

		want := `<h2 id="section-title" class="heading-with-anchor">Section Title <a href="#section-title" class="heading-anchor">#</a></h2>`
		if result != want {
			t.Errorf("got:\n%q\nwant:\n%q", result, want)
		}
	})

	t.Run("anchors disabled", func(t *testing.T) {
		result, err := ConvertToHTMLWithOptions(input, RenderOptions{DisableHeadingAnchors: true})
		if err != nil {
			t.Fatalf("ConvertToHTMLWithOptions failed: %v", err)
		}

		want := `<h2 id="section-title">Section Title</h2>`
		if result != want {
			t.Errorf("got:\n%q\nwant:\n%q", result, want)
		}
	})
}

func TestUntrustedMarkdownCannotCreateActiveContent(t *testing.T) {
	for _, input := range []string{
		`<img src=x onerror=alert(1)>`,
		`<script>alert(1)</script>`,
		`<svg onload=alert(1)>`,
		`[click](javascript:alert%281%29)`,
		`[click](JaVaScRiPt:alert%281%29)`,
		`[click](jav&#x61;script:alert%281%29)`,
		`[click](data:text/html,payload)`,
		`[click](file:///private/data)`,
		`![image](javascript:alert%281%29)`,
		`![image](data:image/svg+xml,payload)`,
		`<javascript:alert(1)>`,
		"[click](<java\nscript:alert(1)>)",
	} {
		t.Run(input, func(t *testing.T) {
			rendered, err := ConvertToHTMLWithOptions(input, RenderOptions{Untrusted: true})
			if err != nil {
				t.Fatal(err)
			}
			doc, err := xhtml.Parse(strings.NewReader(rendered))
			if err != nil {
				t.Fatal(err)
			}
			var inspect func(*xhtml.Node)
			inspect = func(n *xhtml.Node) {
				if n.Type == xhtml.ElementNode {
					switch n.Data {
					case "script", "svg", "iframe", "object", "embed":
						t.Errorf("active element %s in %s", n.Data, rendered)
					}
					for _, a := range n.Attr {
						if strings.HasPrefix(strings.ToLower(a.Key), "on") {
							t.Errorf("event attribute %s in %s", a.Key, rendered)
						}
						if a.Key == "href" || a.Key == "src" {
							lower := strings.ToLower(a.Val)
							for _, scheme := range []string{"javascript:", "vbscript:", "data:", "file:"} {
								if strings.HasPrefix(lower, scheme) {
									t.Errorf("active URL %q in %s", a.Val, rendered)
								}
							}
						}
					}
				}
				for child := n.FirstChild; child != nil; child = child.NextSibling {
					inspect(child)
				}
			}
			inspect(doc)
		})
	}
}

func TestUntrustedMarkdownPreservesFormatting(t *testing.T) {
	input := "# Heading\n\n**Bold** [link](https://example.com?q=1&x=2)\n\n|a|b|\n|-|-|\n|1|2|\n\n```go\n<img src=x onerror=alert(1)>\n```"
	rendered, err := ConvertToHTMLWithOptions(input, RenderOptions{Untrusted: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<h1`, `<strong>Bold</strong>`, `href="https://example.com?q=1&amp;x=2"`, `<table`, `<nve-codeblock language="go">`, `&lt;img`} {
		if !strings.Contains(rendered, want) {
			t.Errorf("missing %q in %s", want, rendered)
		}
	}
}

func TestTrustedMarkdownPreservesRawAnchors(t *testing.T) {
	rendered, err := ConvertToHTML(`<a id="explicit-anchor"></a>`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rendered, `<a id="explicit-anchor"></a>`) {
		t.Errorf("trusted anchor lost: %s", rendered)
	}
}
