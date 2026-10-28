// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package bindings

import (
	"encoding/json"
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/rest/gen"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// Parameter keeps HTTP placement separate from request types so serialization
// preserves the native API contract.
type Parameter struct {
	Name    string `json:"name"`
	In      string `json:"in"`
	Explode bool   `json:"explode"`
}

// Operation ties request types to HTTP routes and status-specific schemas so
// each response can be decoded according to the API contract.
type Operation struct {
	Name            string             `json:"name"`
	Method          string             `json:"method"`
	Path            string             `json:"path"`
	Description     string             `json:"description"`
	RequestType     string             `json:"request"`
	ResponseType    string             `json:"response"`
	Parameters      []Parameter        `json:"parameters"`
	ResponseSchemas map[string]*Schema `json:"responses"`
	Paginated       bool               `json:"paginated"`
}

// Catalog keeps validation and documentation tied to the same pinned schema
// as the generated types.
type Catalog struct {
	Version      string             `json:"version"`
	SourceSHA256 string             `json:"source_sha256"`
	Schemas      map[string]*Schema `json:"schemas"`
	Operations   []Operation        `json:"operations"`
}

// NewCatalog uses the embedded catalog so workers need no external schema file
// or NICo connection at startup.
func NewCatalog() (*Catalog, error) {
	var c Catalog
	if err := json.Unmarshal(gen.Catalog(), &c); err != nil {
		return nil, fmt.Errorf("nico.rest: decode generated catalog: %w", err)
	}

	return &c, nil
}

// Wrap preserves the generated Go type so Starlark can reject a request object
// intended for a different operation.
func (c *Catalog) Wrap(name string, values map[string]any) Record {
	return gen.Wrap(record{catalog: c, name: name, values: values})
}

// StarTypes supplies the named types needed for REPL documentation and
// conversion of nested NICo records.
func (c *Catalog) StarTypes() []scriptrt.StarType {
	types := make([]scriptrt.StarType, 0, len(gen.Names()))
	for _, name := range gen.Names() {
		types = append(types, scriptrt.MakeStarTypeWithName(c.Schemas[name].Description, c.Wrap(name, nil), "nico.rest."+name))
	}

	return types
}

// ValidateRequest rejects mismatched types and invalid field values before
// a request is scheduled as an activity.
func (c *Catalog) ValidateRequest(op Operation, request Record) error {
	if request.RESTType() != op.RequestType {
		return fmt.Errorf("nico.rest.%s: request must be %s, got %s", op.Name, op.RequestType, request.RESTType())
	}

	return c.validate(c.Schemas[request.RESTType()], request.RESTFields())
}
