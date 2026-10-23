// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import (
	"fmt"
	"sync"
	"testing"

	"github.com/neilotoole/slogt"
)

func TestGetStarTypeAliasPrecedence(t *testing.T) {
	first := MakeStarTypeWithName("First.", &someStructType{}, "shared.Record")
	last := MakeStarTypeWithName("Last.", &someStructType{}, "shared.Record")
	exact := MakeStarTypeWithName("Exact.", &someNestedStructType{}, "example.Record")
	registrations := []struct {
		module string
		star   StarType
	}{
		{"a", first},
		{"z", last},
		{"shared", exact},
	}
	for _, order := range [][]int{{0, 1, 2}, {2, 1, 0}, {1, 0, 2}} {
		rt := NewRuntime(slogt.New(t))
		for _, index := range order {
			registration := registrations[index]
			rt.registerStarType(registration.module, registration.star)
			if _, err := rt.GetStarType("shared.Record"); err != nil {
				t.Fatal(err)
			}
		}
		for name, want := range map[string]StarType{
			"a.Record":                      first,
			"z.Record":                      last,
			"shared.Record":                 first,
			"example.Record":                exact,
			"scriptrt.SomeStructType":       first,
			"scriptrt.SomeNestedStructType": exact,
		} {
			got, err := rt.GetStarType(name)
			if err != nil || got != want {
				t.Errorf("order %v, GetStarType(%q) = %v, %v; want %v", order, name, got, err, want)
			}
		}
	}
}

func TestGetStarTypeRebuildsAfterRegistration(t *testing.T) {
	rt := NewRuntime(slogt.New(t))
	if _, err := rt.GetStarType("module.Record"); err == nil {
		t.Fatal("unregistered type resolved")
	}
	old := MakeStarTypeWithName("Old.", &someStructType{}, "old.Record")
	rt.registerStarType("module", old)
	if got, err := rt.GetStarType("module.Record"); err != nil || got != old {
		t.Fatalf("new registration = %v, %v; want %v", got, err, old)
	}
	snapshot := rt.starTypeCache()
	replacement := MakeStarTypeWithName("Replacement.", &someNestedStructType{}, "new.Record")
	rt.registerStarType("module", replacement)
	for _, name := range []string{"module.Record", "new.Record", "scriptrt.SomeNestedStructType"} {
		if got, err := rt.GetStarType(name); err != nil || got != replacement {
			t.Errorf("GetStarType(%q) = %v, %v; want %v", name, got, err, replacement)
		}
	}
	for _, name := range []string{"old.Record", "scriptrt.SomeStructType"} {
		if _, err := rt.GetStarType(name); err == nil {
			t.Errorf("obsolete alias %q still resolves", name)
		}
	}
	for _, name := range []string{"module.Record", "old.Record", "scriptrt.SomeStructType"} {
		if got := snapshot[name]; got != old {
			t.Errorf("original cache[%q] = %v; want %v", name, got, old)
		}
	}
	if _, exists := snapshot["new.Record"]; exists {
		t.Error("original cache contains replacement alias")
	}
}

func TestGetStarTypeConcurrentRegistration(t *testing.T) {
	rt := NewRuntime(slogt.New(t))
	star := MakeStarType("A record.", &someStructType{})
	rt.registerStarType("module", star)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 100 {
				if got, err := rt.GetStarType("module.SomeStructType"); err != nil || got != star {
					t.Errorf("concurrent lookup = %v, %v; want %v", got, err, star)
					return
				}
			}
		})
	}
	for range 100 {
		rt.registerStarType("other", star)
	}
	wg.Wait()
}

func BenchmarkGetStarType(b *testing.B) {
	for _, count := range []int{4, 100, 1000} {
		b.Run(fmt.Sprintf("registered_%d", count), func(b *testing.B) {
			rt := NewRuntime(slogt.New(b))
			for i := range count {
				rt.registerStarType("module", MakeStarTypeWithName("A record.", &someStructType{}, fmt.Sprintf("example.Record%04d", i)))
			}
			name := fmt.Sprintf("module.Record%04d", count-1)
			if _, err := rt.GetStarType(name); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := rt.GetStarType(name); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
