# OpenAPI Go Generator Rules

Public API for generating Go code from OpenAPI specifications.

## Rules

- [go_openapi_library](#go_openapi_library)

## Overview

The `go_openapi_library` rule generates Go client/server code from OpenAPI (Swagger) specifications. It uses the [OpenAPI Generator tool](../../../../tools/openapi-generator-cli) to generate the  Go client.

## Setup

To use these rules in your `BUILD` files, load them from the `defs.bzl` file:

```starlark
load("//rules/go/private/openapi_generator:defs.bzl", "go_openapi_library")
```

## go_openapi_library

Generates Go code from an OpenAPI specification file.

### Example

```starlark
load("@rules_go//go:def.bzl", "go_library")
load("//rules/go/private/openapi_generator:defs.bzl", "go_openapi_library")

# Generate Go code from OpenAPI spec
go_openapi_library(
    name = "petstore_openapi",
    spec = "petstore.yaml",
    importpath = "github.com/example/petstore/api",
    package_name = "api",
    additional_properties = {
        "enumClassPrefix": "true",
        "structPrefix": "true",
    },
    model_name_mappings = {
        "APIKey": "PetstoreAPIKey",
    },
)

# Use the generated code in a go_library
go_library(
    name = "petstore_client",
    srcs = [":petstore_openapi"],
    importpath = "github.com/example/petstore/client",
    deps = [
        "@com_github_golang_protobuf//proto:go_default_library",
        # other dependencies as needed
    ],
)
```

### Attributes

| Name | Description | Type | Mandatory | Default |
| :------------- | :------------- | :------------- | :------------- | :------------- |
| <a id="go_openapi_library-spec"></a>spec | OpenAPI specification file (JSON or YAML format) | <a href="https://bazel.build/docs/build-ref.html#labels">Label</a> | required |  |
| <a id="go_openapi_library-importpath"></a>importpath | Go import path for the generated library | String | required |  |
| <a id="go_openapi_library-package_name"></a>package_name | Go package name for generated code. If not specified, defaults to the last segment of the importpath | String | optional | `""` |
| <a id="go_openapi_library-deps"></a>deps | Go dependencies required by the generated code | <a href="https://bazel.build/docs/build-ref.html#labels">List of labels</a> | optional | `[]` |
| <a id="go_openapi_library-additional_properties"></a>additional_properties | Additional properties to pass to the OpenAPI Generator. Each key-value pair is passed as `--additional-properties=key=value` | <a href="https://bazel.build/docs/skylark/lib/dict.html">Dictionary: String -> String</a> | optional | `{}` |
| <a id="go_openapi_library-model_name_mappings"></a>model_name_mappings | Model names to remap before generating code. Each key-value pair is passed as `--model-name-mappings=key=value` | <a href="https://bazel.build/docs/skylark/lib/dict.html">Dictionary: String -> String</a> | optional | `{}` |

### Outputs

The rule produces the following outputs:

- **Default output**: A single `{name}_api.go` file containing all generated Go code
- **Output group `go_generated_srcs`**: The generated Go source file
- **Output group `all_files`**: All generated files including the intermediate directory
