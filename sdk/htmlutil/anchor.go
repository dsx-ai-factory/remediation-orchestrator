// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package htmlutil

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html/template"
	"regexp"
	"strings"
)

var idSegmentUnsafe = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// maxAnchorPartLen caps each sanitized part so ids built from long values,
// such as a list of names, stay short enough to read in a pasted link.
const maxAnchorPartLen = 32

// SanitizeIDSegment makes s safe inside an HTML id or a CSS selector. It keeps
// a leading digit, which a selector rejects, so use it after a prefix.
func SanitizeIDSegment(s string) string {
	return idSegmentUnsafe.ReplaceAllString(s, "-")
}

var anchorNamespaceValid = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]*$`)

// AnchorNamespace starts with a letter so every anchor id also works as a CSS
// selector, such as an hx-target. The zero value gives no id.
type AnchorNamespace struct {
	name string
}

// NewAnchorNamespace rejects a name that cannot start a CSS selector.
func NewAnchorNamespace(name string) (AnchorNamespace, error) {
	if !anchorNamespaceValid.MatchString(name) {
		return AnchorNamespace{}, fmt.Errorf("anchor namespace %q must be a letter followed by letters, digits, '_' or '-'", name)
	}
	return AnchorNamespace{name: name}, nil
}

// AnchorID returns the same id on every render, so a shared link keeps
// pointing at the same section. identity separates sections whose parts match.
// It must be hard to guess, such as a UUID: the hash of a sequential id can be
// found by trying each in turn.
func AnchorID(namespace AnchorNamespace, identity string, parts ...string) string {
	identity = strings.TrimSpace(identity)
	if namespace.name == "" || identity == "" {
		return ""
	}
	var full, shown []string
	for _, p := range parts {
		s := SanitizeIDSegment(strings.TrimSpace(p))
		if s == "" {
			continue
		}
		full = append(full, s)
		shown = append(shown, abbreviatePart(s))
	}
	if len(full) == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.Join(append([]string{namespace.name, identity}, full...), "\x00")))
	shown = append([]string{namespace.name}, shown...)
	return strings.Join(append(shown, hex.EncodeToString(sum[:])[:8]), "-")
}

// abbreviatePart cuts at a separator so an id never ends partway through a
// name. Sanitized parts are ASCII, so byte offsets are character offsets.
func abbreviatePart(s string) string {
	if len(s) <= maxAnchorPartLen {
		return s
	}
	if i := strings.LastIndexAny(s[:maxAnchorPartLen+1], "-_"); i > 0 {
		if cut := strings.TrimRight(s[:i], "-_"); cut != "" {
			return cut
		}
	}
	return s[:maxAnchorPartLen]
}

// Anchor is a section of a page that can be linked to.
type Anchor struct {
	ID    string
	Label string
}

// Href returns a fragment-only URL. The browser resolves it against the
// current page URL, so the page's query string is kept.
func (a *Anchor) Href() string {
	if a == nil || a.ID == "" {
		return ""
	}
	return "#" + a.ID
}

// AnchorLink escapes both fields because an Anchor can be built by hand.
func AnchorLink(a *Anchor) template.HTML {
	if a == nil {
		return ""
	}
	label := template.HTMLEscapeString(a.Label)
	if a.ID == "" {
		return template.HTML(label)
	}
	id := template.HTMLEscapeString(a.ID)
	return template.HTML(fmt.Sprintf(`<a id="%s" href="#%s" data-anchor-target>%s</a>`, id, id, label))
}
