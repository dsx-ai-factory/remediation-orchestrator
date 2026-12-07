// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"testing"
)

func TestArchiveModule(t *testing.T) {
	t.Parallel()

	// Create a Starlark script that exercises the archive module's functionality
	script := `
def test_archive_module():
    # Create test files with various structures and content
    print("Creating test files...")
    # Simple text files
    file1 = testing.create_file("test1.txt", "This is test file 1")
    file2 = testing.create_file("test2.txt", "This is test file 2")
    
    # Files in nested directories
    dir1_file1 = testing.create_file("dir1/nested1.txt", "Nested file in dir1")
    dir1_file2 = testing.create_file("dir1/nested2.txt", "Another nested file in dir1")
    dir2_file1 = testing.create_file("dir2/subdir/deep_nested.txt", "Deeply nested file")
    
    # Files with different extensions
    json_file = testing.create_file("data.json", '{"key": "value", "nested": {"array": [1, 2, 3]}}')
    binary_file = testing.create_file("binary.dat", "\\x00\\x01\\x02\\x03\\x04")
    
    # Test Case 1: Basic Archive Creation and Verification
    print("Test Case 1: Basic Archive Creation and Verification")
    ac1 = archive.new(name="basic.tar.gz")
    ac1.add(file1, path="file1.txt")
    ac1.add(file2, path="folder/file2.txt")  # Add with a different path
    archive_file1 = ac1.to_file()
    
    # Verify archive name
    testing.assert("basic.tar.gz", archive_file1.name)
    
    # Open and verify archive contents
    ar1 = archive.open(archive_file1)
    files = ar1.list_files()
    print("Basic archive files: %s" % str(files))
    testing.assert(2, len(files))
    
    # Check if files exist in the list
    file1_exists = False
    file2_exists = False
    for f in files:
        if f == "file1.txt":
            file1_exists = True
        if f == "folder/file2.txt":
            file2_exists = True
    
    testing.assert(True, file1_exists)
    testing.assert(True, file2_exists)
    
    # Extract and verify content
    extracted = ar1.extract_file("file1.txt")
    content = testing.read_file_content(extracted)
    testing.assert("This is test file 1", content)
    testing.assert(file1.size, extracted.size)
    testing.assert("basic.tar.gz", ac1.to_file().name)
    testing.assert(files, archive.open(ac1.to_file()).list_files())

    # Replacing an archive member must preserve one entry with the latest bytes.
    replace_archive = archive.new()
    replace_archive.add(file1, path="same.txt")
    replace_archive.add(file2, path="same.txt")
    replaced = replace_archive.to_file()
    testing.assert("archive.tar.gz", replaced.name)
    replaced_reader = archive.open(replaced)
    testing.assert(["same.txt"], replaced_reader.list_files())
    testing.assert("This is test file 2", testing.read_file_content(replaced_reader.extract_file("same.txt")))

    # Archive members remain usable as sources for another archive.
    outer = archive.new(name="outer.tar.gz")
    outer.add(archive_file1, path="nested/basic.tar.gz")
    inner_file = archive.open(outer.to_file()).extract_file("nested/basic.tar.gz")
    testing.assert("basic.tar.gz", inner_file.name)
    testing.assert(files, archive.open(inner_file).list_files())
    
    # Test Case 2: Complex Directory Structure
    print("Test Case 2: Complex Directory Structure")
    ac2 = archive.new(name="complex.tar.gz")
    
    # Add files with their directory structure
    ac2.add(dir1_file1, path="dir1/nested1.txt")
    ac2.add(dir1_file2, path="dir1/nested2.txt")
    ac2.add(dir2_file1, path="dir2/subdir/deep_nested.txt")
    ac2.add(json_file, path="data.json")
    
    archive_file2 = ac2.to_file()
    ar2 = archive.open(archive_file2)
    
    # Verify we have the expected number of files
    complex_files = ar2.list_files()
    print("Complex archive files: %s" % str(complex_files))
    testing.assert(4, len(complex_files))
    
    # Test pattern-based extraction
    dir1_files = ar2.extract_files("dir1/*.txt")
    testing.assert(2, len(dir1_files))
    testing.assert([], ar2.extract_files("*.absent"))
    testing.assert(["data.json"], [f.name for f in ar2.extract_files("*.json")])
    testing.assert(["nested1.txt", "nested2.txt"], sorted([f.name for f in ar2.extract_files("dir1/*.txt")]))
    
    # Verify the content of extracted files
    for file in dir1_files:
        content = testing.read_file_content(file)
        if file.name == "nested1.txt":
            testing.assert("Nested file in dir1", content)
        elif file.name == "nested2.txt":
            testing.assert("Another nested file in dir1", content)

# Register the workflow for execution
register_workflow(test_archive_module)
`

	env := NewTestEnvironment(t,
		WithScript("archive_test.star", script),
		WithModuleConfig("archive", ""),
		WithModuleConfig("testing", "register_memory_file_source = true"),
	)

	// Run the workflow and only check for execution errors
	workflowRun := env.RunWorkflow("archive_test.star", "test_archive_module", nil)
	err := workflowRun.Get(t.Context(), nil)
	if err != nil {
		t.Fatalf("workflow execution failed: %v", err)
	}
}
