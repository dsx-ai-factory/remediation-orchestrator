// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package internal

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestParseGoFiles(t *testing.T) {
	testDir := t.TempDir()
	testDataDir := filepath.Join(testDir, "testdata")
	if err := os.MkdirAll(testDataDir, 0o755); err != nil {
		t.Fatal(err)
	}

	testFiles := map[string]string{
		"file1.go": `package testpkg

import (
	"fmt"
	"strings"
)

func Hello() {
	fmt.Println("Hello from file1")
}

func ProcessString(s string) string {
	return strings.ToUpper(s)
}`,
		"file2.go": `package testpkg

import (
	"fmt"
	"time"
)

func Goodbye() {
	fmt.Println("Goodbye from file2")
}

func GetTime() time.Time {
	return time.Now()
}`,
		"file3.go": `package testpkg

import (
	"context"
	"fmt"
	
	"github.com/example/pkg"
)

func DoWork(ctx context.Context) error {
	fmt.Println("Doing work")
	return pkg.Process(ctx)
}`,
		"file_with_alias.go": `package testpkg

import (
	"fmt"
	stdtime "time"
	
	. "github.com/example/dot"
	_ "github.com/example/blank"
)

func TimeFunc() stdtime.Time {
	fmt.Println("Time func")
	return stdtime.Now()
}`,
	}

	for name, content := range testFiles {
		if err := os.WriteFile(filepath.Join(testDataDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	result, err := ParseGoFiles(testDataDir)
	if err != nil {
		t.Fatalf("ParseGoFiles failed: %v", err)
	}

	if result.PackageName != "testpkg" {
		t.Errorf("Expected package name 'testpkg', got '%s'", result.PackageName)
	}

	expectedImports := []Import{
		{Path: "context", Alias: ""},
		{Path: "fmt", Alias: ""},
		{Path: "strings", Alias: ""},
		{Path: "time", Alias: "stdtime"},
		{Path: "time", Alias: ""},
		{Path: "github.com/example/blank", Alias: "_"},
		{Path: "github.com/example/dot", Alias: "."},
		{Path: "github.com/example/pkg", Alias: ""},
	}

	if len(result.Imports) != len(expectedImports) {
		t.Errorf("Expected %d imports, got %d", len(expectedImports), len(result.Imports))
		for _, imp := range result.Imports {
			t.Logf("Got import: alias='%s' path='%s'", imp.Alias, imp.Path)
		}
	}

	if len(result.CodeBlocks) != len(testFiles) {
		t.Errorf("Expected %d code blocks, got %d", len(testFiles), len(result.CodeBlocks))
	}

	concatenated := strings.Join(result.CodeBlocks, "\n")
	expectedFunctions := []string{"Hello()", "Goodbye()", "DoWork(", "TimeFunc()"}
	for _, fn := range expectedFunctions {
		if !strings.Contains(concatenated, fn) {
			t.Errorf("Expected to find function %s in concatenated code", fn)
		}
	}
}

func TestWriteConcatenated(t *testing.T) {
	result := &ParseResult{
		PackageName: "testpkg",
		Imports: []Import{
			{Path: "fmt", Alias: ""},
			{Path: "time", Alias: ""},
			{Path: "github.com/example/pkg", Alias: ""},
			{Path: "time", Alias: "stdtime"},
		},
		CodeBlocks: []string{
			`func Hello() {
	fmt.Println("Hello")
}`,
			`func GetTime() time.Time {
	return time.Now()
}`,
		},
	}

	var buf bytes.Buffer
	if err := WriteConcatenated(&buf, result); err != nil {
		t.Fatalf("WriteConcatenated failed: %v", err)
	}

	output := buf.String()

	if !strings.HasPrefix(output, "package testpkg\n") {
		t.Error("Output should start with package declaration")
	}

	if !strings.Contains(output, "import (") {
		t.Error("Output should contain import block")
	}

	fmtIndex := strings.Index(output, `"fmt"`)
	githubIndex := strings.Index(output, `"github.com/example/pkg"`)
	if fmtIndex > githubIndex {
		t.Error("Standard library imports should come before third-party imports")
	}

	if !strings.Contains(output, `stdtime "time"`) {
		t.Error("Import with alias should be properly formatted")
	}

	if !strings.Contains(output, "func Hello()") {
		t.Error("First code block should be included")
	}
	if !strings.Contains(output, "func GetTime()") {
		t.Error("Second code block should be included")
	}
}

func TestParseGoFiles_EmptyDir(t *testing.T) {
	testDir := t.TempDir()
	_, err := ParseGoFiles(testDir)
	if err == nil {
		t.Error("Expected error for empty directory")
	}
	if !strings.Contains(err.Error(), "no Go files found") {
		t.Errorf("Expected 'no Go files found' error, got: %v", err)
	}
}

func TestParseGoFiles_InconsistentPackage(t *testing.T) {
	testDir := t.TempDir()

	file1 := `package pkg1

func F1() {}`
	file2 := `package pkg2

func F2() {}`

	if err := os.WriteFile(filepath.Join(testDir, "file1.go"), []byte(file1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(testDir, "file2.go"), []byte(file2), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := ParseGoFiles(testDir)
	if err == nil {
		t.Error("Expected error for inconsistent package names")
	}
	if !strings.Contains(err.Error(), "inconsistent package names") {
		t.Errorf("Expected 'inconsistent package names' error, got: %v", err)
	}
}

func TestIsStandardLibrary(t *testing.T) {
	tests := []struct {
		path     string
		expected bool
	}{
		{"fmt", true},
		{"net/http", true},
		{"golang.org/x/tools", true},
		{"github.com/example/pkg", false},
		{"google.golang.org/grpc", false},
		{"example.com/module", false},
	}

	for _, test := range tests {
		result := isStandardLibrary(test.path)
		if result != test.expected {
			t.Errorf("isStandardLibrary(%q) = %v, want %v", test.path, result, test.expected)
		}
	}
}

func TestParseGoFiles_FileWithOnlyImports(t *testing.T) {
	testDir := t.TempDir()

	fileContent := `package testpkg

import (
	"fmt"
	"time"
)
`

	if err := os.WriteFile(filepath.Join(testDir, "imports_only.go"), []byte(fileContent), 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := ParseGoFiles(testDir)
	if err != nil {
		t.Fatalf("ParseGoFiles failed: %v", err)
	}

	// Should have imports but no code
	if len(result.Imports) != 2 {
		t.Errorf("Expected 2 imports, got %d", len(result.Imports))
	}

	// Should have no code blocks (or empty code block)
	if len(result.CodeBlocks) > 0 {
		for i, block := range result.CodeBlocks {
			if strings.TrimSpace(block) != "" {
				t.Errorf("Expected empty code block %d, got: %q", i, block)
			}
		}
	}
}

func TestParseGoFiles_RecursiveDirectories(t *testing.T) {
	testDir := t.TempDir()

	modelDir := filepath.Join(testDir, "model")
	apiDir := filepath.Join(testDir, "api")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(apiDir, 0o755); err != nil {
		t.Fatal(err)
	}

	files := map[string]string{
		filepath.Join(testDir, "client.go"): `package openapi

type Client struct {
	BaseURL string
}`,
		filepath.Join(modelDir, "pet.go"): `package openapi

type Pet struct {
	ID   int64
	Name string
}`,
		filepath.Join(modelDir, "category.go"): `package openapi

type Category struct {
	ID   int64
	Name string
}`,
		filepath.Join(apiDir, "pet_api.go"): `package openapi

import "net/http"

type PetAPIService struct {
	client *Client
}

func (s *PetAPIService) GetPet(id int64) (*Pet, error) {
	return nil, nil
}`,
	}

	for path, content := range files {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	result, err := ParseGoFiles(testDir)
	if err != nil {
		t.Fatalf("ParseGoFiles failed: %v", err)
	}

	t.Logf("Found %d code blocks", len(result.CodeBlocks))
	for i, block := range result.CodeBlocks {
		t.Logf("Code block %d: %s...", i, strings.Split(block, "\n")[0])
	}

	if len(result.CodeBlocks) != 4 {
		t.Errorf("Expected 4 code blocks, got %d", len(result.CodeBlocks))
	}

	// Verify all types are found
	var buf bytes.Buffer
	if err := WriteConcatenated(&buf, result); err != nil {
		t.Fatalf("WriteConcatenated failed: %v", err)
	}

	output := buf.String()
	expectedTypes := []string{"type Client struct", "type Pet struct", "type Category struct", "type PetAPIService struct"}
	for _, expectedType := range expectedTypes {
		if !strings.Contains(output, expectedType) {
			t.Errorf("Expected to find %q in output", expectedType)
		}
	}
}

func TestFindGoFiles(t *testing.T) {
	testDir := t.TempDir()

	subDir := filepath.Join(testDir, "subdir")
	deepDir := filepath.Join(subDir, "deep")
	if err := os.MkdirAll(deepDir, 0o755); err != nil {
		t.Fatal(err)
	}

	testFiles := map[string]bool{ // path -> should be found
		"main.go":                         true,
		"helper.go":                       true,
		"main_test.go":                    false, // test files excluded
		"helper_test.go":                  false, // test files excluded
		"README.md":                       false, // non-go files excluded
		"subdir/sub.go":                   true,
		"subdir/sub_test.go":              false,
		"subdir/deep/deep.go":             true,
		"subdir/deep/deep_test.go":        false,
		"subdir/deep/integration_test.go": false,
		".hidden.go":                      true, // hidden files included if they're .go
	}

	for path := range testFiles {
		fullPath := filepath.Join(testDir, path)
		dir := filepath.Dir(fullPath)
		if dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		content := `package test

func Example() {}`
		if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	foundFiles, err := findGoFiles(testDir)
	if err != nil {
		t.Fatalf("findGoFiles failed: %v", err)
	}

	// Convert to relative paths for easier comparison
	var relativePaths []string
	for _, f := range foundFiles {
		rel, err := filepath.Rel(testDir, f)
		if err != nil {
			t.Fatal(err)
		}
		relativePaths = append(relativePaths, rel)
	}

	expectedFiles := []string{
		".hidden.go",
		"helper.go",
		"main.go",
		"subdir/sub.go",
		"subdir/deep/deep.go",
	}

	sort.Strings(expectedFiles)

	if len(relativePaths) != len(expectedFiles) {
		t.Errorf("Expected %d files, got %d", len(expectedFiles), len(relativePaths))
		t.Logf("Found files: %v", relativePaths)
	}

	for i, expected := range expectedFiles {
		if i >= len(relativePaths) {
			break
		}
		if relativePaths[i] != expected {
			t.Errorf("Expected file %d to be %s, got %s", i, expected, relativePaths[i])
		}
	}

	for _, path := range relativePaths {
		if strings.HasSuffix(path, "_test.go") {
			t.Errorf("Test file should not be included: %s", path)
		}
	}
}
