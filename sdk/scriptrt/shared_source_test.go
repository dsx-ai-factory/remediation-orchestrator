// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"unsafe"

	"github.com/google/uuid"
)

func TestScriptUnmarshalJSONSharesContents(t *testing.T) {
	original := Script{Name: "same.star", Contents: strings.Repeat("# content\n", 512), TenantUUID: uuid.New(), Tags: []string{"first"}}
	encoded, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	var a, b Script
	for _, target := range []*Script{&a, &b} {
		if err = json.Unmarshal(encoded, target); err != nil {
			t.Fatal(err)
		}
	}
	if unsafe.StringData(a.Contents) != unsafe.StringData(b.Contents) {
		t.Fatal("two decodes of one script text keep separate copies")
	}

	a.Tags[0] = "changed"
	a.Name = "changed.star"
	if b.Tags[0] != "first" || b.Name != original.Name {
		t.Fatal("decodes share mutable metadata")
	}

	roundtrip, err := json.Marshal(b)
	if err != nil || !bytes.Equal(roundtrip, encoded) {
		t.Fatalf("wire format changed: %s, %v", roundtrip, err)
	}

	if err = json.Unmarshal([]byte(`{"name":"new.star"}`), &b); err != nil {
		t.Fatal(err)
	}
	if b.Contents != original.Contents || b.Name != "new.star" {
		t.Fatal("decoding a partial object changed fields it does not name")
	}
	if err = json.Unmarshal([]byte(`null`), &b); err != nil || b.Name != "new.star" {
		t.Fatalf("decoding null changed the script: %v", err)
	}
	if err = json.Unmarshal([]byte(`{"contents":42}`), &b); err == nil {
		t.Fatal("a non-string contents was accepted")
	}
}

func TestSourcePoolBoundsAndTenantIsolation(t *testing.T) {
	p := newSourcePool(64, 2)
	tenant := uuid.New()
	first := p.intern(tenant, strings.Repeat("a", 32))
	if second := p.intern(tenant, strings.Clone(first)); unsafe.StringData(first) != unsafe.StringData(second) {
		t.Fatal("equal texts of one tenant are not shared")
	}
	if other := p.intern(uuid.New(), strings.Clone(first)); unsafe.StringData(first) == unsafe.StringData(other) {
		t.Fatal("a text is shared across tenants")
	}

	p.intern(tenant, strings.Repeat("b", 33))
	if p.bytes > 64 || len(p.values) > 2 {
		t.Fatalf("pool holds %d bytes in %d entries, over its bounds", p.bytes, len(p.values))
	}
	if first != strings.Repeat("a", 32) {
		t.Fatal("dropping an entry changed a string a caller holds")
	}

	before := p.bytes
	oversized := strings.Repeat("c", 65)
	if got := p.intern(tenant, oversized); unsafe.StringData(got) != unsafe.StringData(oversized) || p.bytes != before {
		t.Fatal("a text over the byte bound was pooled")
	}
	if got := p.intern(tenant, ""); got != "" || p.bytes != before {
		t.Fatal("an empty text was pooled")
	}
}

func TestScriptUnmarshalJSONConcurrentDecodesShareContents(t *testing.T) {
	original := Script{Name: "parallel.star", Contents: strings.Repeat("# kept text\n", 256), TenantUUID: uuid.New(), Tags: []string{"private"}}
	encoded, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}

	scripts := make([]Script, 32)
	errs := make([]error, len(scripts))
	var wg sync.WaitGroup
	for i := range scripts {
		wg.Go(func() {
			errs[i] = json.Unmarshal(encoded, &scripts[i])
		})
	}
	wg.Wait()

	for i := range scripts {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if unsafe.StringData(scripts[i].Contents) != unsafe.StringData(scripts[0].Contents) {
			t.Fatal("concurrent decodes of one text keep separate copies")
		}
		if i > 0 && &scripts[i].Tags[0] == &scripts[0].Tags[0] {
			t.Fatal("concurrent decodes share mutable metadata")
		}
	}
}
