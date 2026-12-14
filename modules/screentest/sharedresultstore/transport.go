// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"context"
	"fmt"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/objectstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// ObjectStore uploads files inside the caller's activity. The module owns its
// bucket, credentials, tenant scope and backend-specific transfer implementation.
type ObjectStore interface {
	Destination() objectstore.Destination
	UploadFileInActivity(context.Context, *scriptrt.File, string) error
}

// Option supplies publication dependencies without changing existing HTTP callers.
type Option func(*Publisher)

// WithObjectStore makes a module available by its configured name. Keep modules
// used by pending executions available until those executions have completed.
func WithObjectStore(name string, store ObjectStore) Option {
	return func(p *Publisher) {
		if module, ok := store.(*objectstore.Module); ok && module == nil {
			return
		}
		if store != nil {
			p.objectstores[name] = store
		}
	}
}

// publicationTransport separates delivery from workflow scheduling and wire
// format. Credentials remain in the HTTP or objectstore module.
type publicationTransport interface {
	Configured(Config) error
	Validate(Config) error
	Publish(context.Context, Config, *scriptrt.File, publicationAdapter, publicationMetadata) error
}

// TransportType preserves HTTP as the default for existing configurations and
// recorded activity payloads that predate transport selection.
func (c Config) TransportType() string {
	if c.Type == "" {
		return "http"
	}
	return c.Type
}

func (c Config) validateObjectstore() error {
	if c.BaseURL != "" || c.AuthProfile != "" {
		return fmt.Errorf("objectstore publication cannot use base_url or auth_profile; configure credentials in the objectstore module")
	}
	name := c.ObjectstoreModule
	if name != "objectstore" && (!strings.HasPrefix(name, "objectstore_") || len(name) == len("objectstore_")) {
		return fmt.Errorf("publisher objectstore_module must name objectstore or an objectstore_* module")
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' {
			return fmt.Errorf("publisher objectstore_module contains an invalid character")
		}
	}
	if strings.TrimSpace(c.KeyPrefix) != c.KeyPrefix || strings.HasPrefix(c.KeyPrefix, "/") || strings.ContainsAny(c.KeyPrefix, "\\:\x00") {
		return fmt.Errorf("publisher key_prefix must be a relative object-key prefix within the module's bucket")
	}
	if c.KeyPrefix != "" {
		for _, part := range strings.Split(strings.TrimSuffix(c.KeyPrefix, "/"), "/") {
			if part == "" || part == "." || part == ".." {
				return fmt.Errorf("publisher key_prefix must not contain empty, dot or parent segments")
			}
		}
	}
	return nil
}

func (p *Publisher) transport(kind, module string) (publicationTransport, error) {
	switch kind {
	case "http":
		return httpPublicationTransport{client: p.client}, nil
	case "objectstore":
		store := p.objectstores[module]
		if store == nil {
			return nil, fmt.Errorf("publisher objectstore module %q is not available", module)
		}
		return objectstorePublicationTransport{store: store}, nil
	default:
		return nil, fmt.Errorf("publisher type must be http or objectstore")
	}
}
