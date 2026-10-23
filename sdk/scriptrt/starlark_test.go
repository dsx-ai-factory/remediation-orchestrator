// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import (
	"reflect"
	"runtime"
	"sync"
	"testing"
)

func TestMakeStarValueSourceLocation(t *testing.T) {
	_, file, line, _ := runtime.Caller(0)
	first := func() *genericStarValue { return MakeStarValue("", 1) }
	second := func() *genericStarValue { return MakeStarValue("", 2) }
	for range 3 {
		for i, makeValue := range []func() *genericStarValue{first, second} {
			want := SourceLocation{File: file, Line: line + i + 1}
			if got := makeValue().SourceLocation(); got != want {
				t.Errorf("call site %d: got %v, want %v", i, got, want)
			}
		}
	}
}

func inlineStarValue() *genericStarValue { return MakeStarValue("", 1) }

func TestMakeStarValueInlineSourceLocation(t *testing.T) {
	pc := reflect.ValueOf(inlineStarValue).Pointer()
	file, line := runtime.FuncForPC(pc).FileLine(pc)
	want := SourceLocation{File: file, Line: line}
	first := inlineStarValue()
	second := inlineStarValue()
	for _, value := range []*genericStarValue{first, second} {
		if got := value.SourceLocation(); got != want {
			t.Errorf("got %v, want %v", got, want)
		}
	}
}

func TestMakeStarValueConcurrentSourceLocation(t *testing.T) {
	_, file, line, _ := runtime.Caller(0)
	makeValue := func() *genericStarValue { return MakeStarValue("", 1) }
	want := SourceLocation{File: file, Line: line + 1}
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			for range 100 {
				if got := makeValue().SourceLocation(); got != want {
					t.Errorf("got %v, want %v", got, want)
					return
				}
			}
		})
	}
	wg.Wait()
}

func BenchmarkMakeStarValue(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		value := MakeStarValue("A value.", "value")
		if value.SourceLocation().Line == 0 {
			b.Fatal("missing source location")
		}
	}
}
