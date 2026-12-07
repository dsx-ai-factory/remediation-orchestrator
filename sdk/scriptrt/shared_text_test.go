// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import (
	"encoding/json"
	"strings"
	"testing"
	"unsafe"

	"github.com/google/uuid"
	"go.temporal.io/sdk/converter"
)

func TestScriptDecodeSharesContents(t *testing.T) {
	dataConverter := converter.GetDefaultDataConverter()
	text := strings.Repeat("# decoded from history\n", 512)
	decode := func(tenant uuid.UUID) Script {
		payload, err := dataConverter.ToPayload(Script{Name: "same.star", Contents: text, TenantUUID: tenant, Tags: []string{"first"}})
		if err != nil {
			t.Fatal(err)
		}
		var decoded Script
		if err = dataConverter.FromPayload(payload, &decoded); err != nil {
			t.Fatal(err)
		}
		return decoded
	}
	a, b := decode(uuid.New()), decode(uuid.New())
	if a.Contents != text || unsafe.StringData(a.Contents) != unsafe.StringData(b.Contents) {
		t.Fatal("two decodes of one script text keep separate copies")
	}
	a.Tags[0] = "changed"
	if b.Tags[0] != "first" {
		t.Fatal("decodes share mutable metadata")
	}

	if err := json.Unmarshal([]byte(`{"name":"new.star"}`), &b); err != nil || b.Contents != text || b.Name != "new.star" {
		t.Fatalf("decoding a partial object changed fields it does not name: %v", err)
	}
	if err := json.Unmarshal([]byte(`null`), &b); err != nil || b.Name != "new.star" {
		t.Fatalf("decoding null changed the script: %v", err)
	}
	if err := json.Unmarshal([]byte(`{"contents":42}`), &b); err == nil {
		t.Fatal("a non-string contents was accepted")
	}
	strict := json.NewDecoder(strings.NewReader(`{"contnets":"x"}`))
	strict.DisallowUnknownFields()
	if err := strict.Decode(&Script{}); err == nil {
		t.Fatal("a strict decoder accepted an unknown field")
	}
}

func TestTextPoolEvictsLeastRecentlyUsedWithinBounds(t *testing.T) {
	byEntries := newTextPool(1<<10, 2)
	first := byEntries.intern(strings.Repeat("a", 16))
	second := byEntries.intern(strings.Repeat("b", 16))
	if got := byEntries.intern(strings.Clone(first)); unsafe.StringData(got) != unsafe.StringData(first) {
		t.Fatal("an equal text did not return the pooled string")
	}
	byEntries.intern(strings.Repeat("c", 16))
	if _, kept := byEntries.entries[second]; kept || len(byEntries.entries) != 2 {
		t.Fatal("the entry bound did not drop the least recently used text")
	}
	if _, kept := byEntries.entries[first]; !kept {
		t.Fatal("the entry bound dropped a recently used text")
	}

	byBytes := newTextPool(64, 100)
	dropped := byBytes.intern(strings.Repeat("a", 32))
	byBytes.intern(strings.Repeat("b", 32))
	byBytes.intern("c")
	if _, kept := byBytes.entries[dropped]; kept || len(byBytes.entries) != 2 || byBytes.bytes != 33 {
		t.Fatalf("the byte bound left %d bytes in %d entries", byBytes.bytes, len(byBytes.entries))
	}

	oversized := strings.Repeat("d", 65)
	if got := byBytes.intern(oversized); unsafe.StringData(got) != unsafe.StringData(oversized) || byBytes.bytes != 33 {
		t.Fatal("a text over the byte bound was pooled")
	}
	if byBytes.intern(""); len(byBytes.entries) != 2 {
		t.Fatal("an empty text was pooled")
	}
}
