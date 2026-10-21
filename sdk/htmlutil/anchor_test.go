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
	"context"
	"html/template"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestSanitizeIDSegment(t *testing.T) {
	cases := []struct{ in, want string }{
		{"host-b01", "host-b01"},
		{"node.a01", "node-a01"},
		{`host"><script>`, "host---script-"},
		{"", ""},
	}
	for _, c := range cases {
		if got := SanitizeIDSegment(c.in); got != c.want {
			t.Errorf("SanitizeIDSegment(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestAnchorID(t *testing.T) {
	report, err := NewAnchorNamespace("report")
	if err != nil {
		t.Fatal(err)
	}
	atCap := strings.Repeat("a", maxAnchorPartLen)
	threeRacks := "rack1-n01-18--rack2-n01-18--rack3-n01-18"
	cases := []struct {
		name      string
		namespace AnchorNamespace
		identity  string
		parts     []string
		want      string // regexp
	}{
		{"parts are sanitized and joined, then suffixed", report, "run-a", []string{"MNST", "node.a01"}, `^report-MNST-node-a01-[0-9a-f]{8}$`},
		{"a zero namespace gives no id", AnchorNamespace{}, "run-a", []string{"host-b01"}, `^$`},
		{"blank parts are skipped", report, "run-a", []string{"MNST", " ", "host-b01"}, `^report-MNST-host-b01-[0-9a-f]{8}$`},
		{"a part at the cap stays whole", report, "run-a", []string{"MNST", atCap, "summary"}, `^report-MNST-` + atCap + `-summary-[0-9a-f]{8}$`},
		{"a longer part is cut at its last separator", report, "run-a", []string{"MRST", threeRacks}, `^report-MRST-rack1-n01-18--rack2-n01-18-[0-9a-f]{8}$`},
		{"a longer part with no separator is cut at the cap", report, "run-a", []string{strings.Repeat("a", maxAnchorPartLen+8)}, `^report-a{32}-[0-9a-f]{8}$`},
		{"a blank identity gives no id", report, "  ", []string{"host-b01"}, `^$`},
		{"no usable parts gives no id", report, "run-a", []string{"", "  "}, `^$`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := AnchorID(c.namespace, c.identity, c.parts...); !regexp.MustCompile(c.want).MatchString(got) {
				t.Errorf("AnchorID = %q, want a match for %s", got, c.want)
			}
		})
	}

	// Shared links depend on this exact value; change it only on purpose.
	t.Run("the id for a fixed input never changes", func(t *testing.T) {
		if got, want := AnchorID(report, "run-a", "MNST", "host-b01"), "report-MNST-host-b01-c6a5f051"; got != want {
			t.Errorf("AnchorID = %q, want %q", got, want)
		}
	})

	t.Run("different identities give different ids", func(t *testing.T) {
		if AnchorID(report, "run-a", "host-b01") == AnchorID(report, "run-b", "host-b01") {
			t.Error("two identities share an id")
		}
	})

	t.Run("parts that cut to the same prefix give different ids", func(t *testing.T) {
		if AnchorID(report, "run-a", "MRST", threeRacks) == AnchorID(report, "run-a", "MRST", threeRacks+"--rack4-n01-18") {
			t.Error("the suffix does not cover the full part")
		}
	})
}

func TestNewAnchorNamespace(t *testing.T) {
	for _, name := range []string{"report", "r", "snst_matrix-2"} {
		t.Run("accepts "+name, func(t *testing.T) {
			ns, err := NewAnchorNamespace(name)
			if err != nil {
				t.Fatalf("NewAnchorNamespace(%q) error = %v", name, err)
			}
			if got := AnchorID(ns, "run-a", "host-b01"); !strings.HasPrefix(got, name+"-host-b01-") {
				t.Errorf("AnchorID = %q, want the prefix %q", got, name+"-host-b01-")
			}
		})
	}
	for _, name := range []string{"", "1x", "-x", "_x", "a b", "a.b", "a#b"} {
		t.Run("rejects "+strconv.Quote(name), func(t *testing.T) {
			if _, err := NewAnchorNamespace(name); err == nil {
				t.Errorf("NewAnchorNamespace(%q) returned no error", name)
			}
		})
	}
}

func TestAnchorHref(t *testing.T) {
	cases := []struct {
		name   string
		anchor *Anchor
		want   string
	}{
		{"an anchor with an id links to its fragment", &Anchor{ID: "report-x"}, "#report-x"},
		{"an anchor without an id has no href", &Anchor{Label: "host-b01"}, ""},
		{"a nil anchor has no href", nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.anchor.Href(); got != c.want {
				t.Errorf("Href = %q, want %q", got, c.want)
			}
		})
	}
}

func TestAnchorLink(t *testing.T) {
	cases := []struct {
		name   string
		anchor *Anchor
		want   string
	}{
		{"an anchor with an id renders a self-link", &Anchor{ID: "report-x", Label: "host-b01"}, `<a id="report-x" href="#report-x" data-anchor-target>host-b01</a>`},
		{"the label is escaped inside the link", &Anchor{ID: "report-x", Label: "<b>"}, `<a id="report-x" href="#report-x" data-anchor-target>&lt;b&gt;</a>`},
		{"an anchor without an id renders its label as text", &Anchor{Label: "<b>"}, `&lt;b&gt;`},
		{"a nil anchor renders nothing", nil, ``},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := AnchorLink(c.anchor); string(got) != c.want {
				t.Errorf("AnchorLink = %q, want %q", got, c.want)
			}
		})
	}
}

func TestAnchorLinkTemplateFunc(t *testing.T) {
	tmpl, err := template.New("t").Funcs(Funcs(context.Background())).Parse(`<p>{{anchorLink .}}</p>`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	var out strings.Builder
	if err := tmpl.Execute(&out, &Anchor{ID: "report-x", Label: "<b>"}); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if got, want := out.String(), `<p><a id="report-x" href="#report-x" data-anchor-target>&lt;b&gt;</a></p>`; got != want {
		t.Errorf("anchorLink rendered %q, want %q", got, want)
	}
}
