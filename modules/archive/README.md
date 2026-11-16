<a id="archive-module-for-maestro"></a>

# Archive Module for Remediation Orchestrator

<!-- module-catalog:start -->

> **Prerequisites and limitations** — [Module catalog](../../docs/docs/reference/module-catalog.md)
>
> **`archive`: Documented setup.** Archive helpers operate on files supplied by the workflow.
> Prerequisites: Provide accessible input files and storage capacity for the selected archive operation.
>
> Setup guidance does not establish QA validation or production support.

<!-- module-catalog:end -->

The Archive module provides functionality for creating and extracting tar.gz archives in Remediation Orchestrator workflows. It works with `scriptrt.File` instances, allowing for fully deferred file processing with lazy evaluation.

## Features

- Create tar.gz archives with files added individually
- Extract specific files or groups of files matching patterns
- Streaming approach for memory efficiency
- Fully deferred processing (nothing happens until files are actually read)
- Size-aware processing for better performance with large files

## Starlark API

### Basic Usage

```python
# Create test files (using testing module)
file1 = testing.create_file("test1.txt", "This is test file 1")
file2 = testing.create_file("test2.txt", "This is test file 2")

# Create an archive with a custom name
ac = archive.new(name="my_archive.tar.gz")

# Add files to the archive (with optional custom paths)
ac.add(file1, "file1.txt")
ac.add(file2, "folder/file2.txt")  # Add with a different path

# to_file and get the archive file object
archive_file = ac.to_file()

# Open an archive for reading
ar = archive.open(archive_file)

# List all files in the archive
files = ar.list_files()  # Returns a list of strings with file paths

# Extract a specific file
extracted_file = ar.extract_file("file1.txt")

# Extract multiple files matching a pattern
matching_files = ar.extract_files("*.txt")  # Returns a list of files

# Read content from an extracted file. testing.read_file_content is an
# activity-backed binding that exists only where the static loader runs
# (single-tenant deployments); under per-tenant loading the attribute does not
# exist and the call fails when it runs. Extracted files still work as inputs
# to other modules.
content = testing.read_file_content(extracted_file)
```

### Advanced Examples

#### Working with Nested Archives

```python
# Create and populate the first archive
ac1 = archive.create_archive(name="basic.tar.gz")
ac1.add(file1, "file1.txt")
archive_file1 = ac1.to_file()

# Create and populate the second archive
ac2 = archive.create_archive(name="complex.tar.gz")
ac2.add(file2, "file2.txt")
archive_file2 = ac2.to_file()

# Create a "meta-archive" containing other archives
ac3 = archive.create_archive(name="nested_archives.tar.gz")
ac3.add(archive_file1, "basic.tar.gz")
ac3.add(archive_file2, "nested/complex.tar.gz")
archive_file3 = ac3.to_file()

# Extract an archive from the meta-archive
ar3 = archive.open(archive_file3)
extracted_archive = ar3.extract_file("basic.tar.gz")

# Open the extracted archive
ar4 = archive.open(extracted_archive)
inner_files = ar4.list_files()
```

#### Processing Files with Patterns

```python
# Extract all files in a specific directory
dir_files = reader.extract_files("dir1/*.txt")

# Process each extracted file
for file in dir_files:
    content = testing.read_file_content(file)  # single-tenant only, see above
    # Process content...
```

## Implementation Details

The module implements two custom `FileSource` types:

1. **ArchiveCreatorSource**: Creates archives on-the-fly when read
2. **ArchiveExtractorSource**: Extracts files from archives on-the-fly

### Size Optimization

The module makes efficient use of the `Size` field in `scriptrt.File`:

- Uses known file sizes when available to avoid unnecessary reads
- Sets size information on extracted files based on archive headers
- Uses streaming operations to avoid loading entire files into memory

## Best Practices

1. **Set file sizes when possible**: Provide size information to improve performance
2. **Stream large files**: Avoid loading entire files into memory
3. **Close file readers**: Always close readers when done with them
4. **Use activities for file I/O**: In Temporal workflows, perform file operations in activities
5. **Provide context**: Always use proper context when opening files

## Error Handling

Common errors to handle:

- File not found in archive
- Invalid archive format
- Pattern syntax errors in extract_files
- I/O errors during streaming operations 