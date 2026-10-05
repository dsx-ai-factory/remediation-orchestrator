# Starlark-go Patches

This directory contains patches applied to the vendored starlark-go code.

## Current Patches

- `starlark-go_v0.0.0-20250603171236.patch`: Adds Bazel BUILD files for integration with our build system

## How to Update

1. Get the new version of starlark-go
2. Create a clean directory and extract the new version there
3. Apply the patches:
   ```bash
   cd new-starlark-go-dir
   git apply ../patches/starlark-go/*.patch
   ```
4. Fix any conflicts and test the build
5. If changes to the patches are needed:
   ```bash
   # In the original starlark-go directory
   git init
   git add .
   git commit -m "Original starlark-go version X.Y.Z"
   # Make your changes
   git add .
   git diff --cached > ../patches/starlark-go/0001-add-bazel-build-files.patch
   ``` 