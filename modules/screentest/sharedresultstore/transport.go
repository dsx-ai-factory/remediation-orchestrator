// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"context"
	"fmt"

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
	Configured(ResolvedConfig) error
	Validate(ResolvedConfig) error
	Publish(context.Context, ResolvedConfig, *scriptrt.File, publicationAdapter, publicationMetadata) error
}

func (p *Publisher) transport(kind TransportType, module string) (publicationTransport, error) {
	switch kind {
	case TransportHTTP:
		return httpPublicationTransport{client: p.client}, nil
	case TransportObjectstore:
		store := p.objectstores[module]
		if store == nil {
			return nil, fmt.Errorf("publisher objectstore module %q is not available", module)
		}
		return objectstorePublicationTransport{store: store}, nil
	default:
		return nil, fmt.Errorf("publisher type must be http or objectstore")
	}
}
