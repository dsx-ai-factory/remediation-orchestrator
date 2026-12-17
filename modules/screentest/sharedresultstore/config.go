// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/objectstore"
)

// TransportType selects how the publisher delivers documents.
type TransportType string

const (
	TransportHTTP        TransportType = "http"
	TransportObjectstore TransportType = "objectstore"
)

// Config selects a publication transport and its destination.
// Omitting this configuration disables publishing.
type Config struct {
	// PublishURI is an HTTPS posting URL, s3://<bucket>/<key-prefix>, or gs://<bucket>/<key-prefix>.
	PublishURI string `toml:"publish_uri,omitempty" json:"publish_uri,omitempty"`
	// HTTPAuthProfile selects an existing HTTP-module authentication profile.
	HTTPAuthProfile string `toml:"http_auth_profile,omitempty" json:"http_auth_profile,omitempty"`
	// S3ObjectstoreModule selects the objectstore module for an s3:// destination.
	S3ObjectstoreModule string `toml:"s3_objectstore_module,omitempty" json:"s3_objectstore_module,omitempty"`
	// GCSObjectstoreModule selects the objectstore module for a gs:// destination.
	GCSObjectstoreModule string `toml:"gcs_objectstore_module,omitempty" json:"gcs_objectstore_module,omitempty"`
	// BaseURL and AuthProfile support existing HTTP publisher configuration.
	BaseURL     string `toml:"base_url" json:"base_url"`
	AuthProfile string `toml:"auth_profile" json:"auth_profile"`
	// Format selects the publication document format. An empty value means raw.
	Format string `toml:"format,omitempty" json:"format,omitempty"`
}

// ResolvedConfig is the publisher destination recorded with a workflow execution.
// Its JSON fields also decode snapshots from previous publisher configurations.
type ResolvedConfig struct {
	Type                   TransportType            `json:"type,omitempty"`
	ObjectstoreModule      string                   `json:"objectstore_module,omitempty"`
	KeyPrefix              string                   `json:"key_prefix,omitempty"`
	BaseURL                string                   `json:"base_url"`
	AuthProfile            string                   `json:"auth_profile"`
	Format                 string                   `json:"format,omitempty"`
	ObjectstoreDestination *objectstore.Destination `json:"objectstore_destination,omitempty"`
}

// TransportType defaults snapshots without a transport type to HTTP.
func (c ResolvedConfig) TransportType() TransportType {
	if c.Type == "" {
		return TransportHTTP
	}
	return c.Type
}

func (c ResolvedConfig) publicationFormat() string {
	if c.Format == "" {
		return "raw"
	}
	return c.Format
}

// Validate checks the publisher configuration without making a network request.
func (c Config) Validate() error {
	_, err := c.Resolve()
	return err
}

// Resolve validates the URI configuration and translates it into a destination
// that can be recorded with an execution.
func (c Config) Resolve() (ResolvedConfig, error) {
	resolved := ResolvedConfig{Format: c.Format}
	if c.PublishURI == "" {
		if c.HTTPAuthProfile != "" {
			return ResolvedConfig{}, fmt.Errorf("http_auth_profile requires publish_uri")
		}
		if c.S3ObjectstoreModule != "" || c.GCSObjectstoreModule != "" {
			return ResolvedConfig{}, fmt.Errorf("s3_objectstore_module and gcs_objectstore_module require publish_uri")
		}
		resolved.BaseURL = c.BaseURL
		resolved.AuthProfile = c.AuthProfile
		return resolved, resolved.Validate()
	}
	if c.BaseURL != "" || c.AuthProfile != "" {
		return ResolvedConfig{}, fmt.Errorf("publish_uri cannot be combined with base_url or auth_profile")
	}
	endpoint, err := url.Parse(c.PublishURI)
	if err != nil {
		return ResolvedConfig{}, fmt.Errorf("invalid publisher publish_uri")
	}
	switch endpoint.Scheme {
	case "https":
		if c.S3ObjectstoreModule != "" || c.GCSObjectstoreModule != "" {
			return ResolvedConfig{}, fmt.Errorf("HTTPS publish_uri cannot use s3_objectstore_module or gcs_objectstore_module")
		}
		resolved.Type = TransportHTTP
		resolved.BaseURL = c.PublishURI
		resolved.AuthProfile = c.HTTPAuthProfile
	case "s3", "gs":
		if endpoint.Host == "" || endpoint.Host != endpoint.Hostname() || endpoint.User != nil || endpoint.Opaque != "" ||
			endpoint.RawQuery != "" || endpoint.ForceQuery || strings.Contains(c.PublishURI, "#") {
			return ResolvedConfig{}, fmt.Errorf("objectstore publish_uri must be %s://<bucket>/<key-prefix> without credentials, port, query or fragment", endpoint.Scheme)
		}
		if c.HTTPAuthProfile != "" {
			return ResolvedConfig{}, fmt.Errorf("objectstore publish_uri cannot use http_auth_profile; configure credentials in the objectstore module")
		}
		if strings.Contains(strings.ToLower(endpoint.EscapedPath()), "%2f") {
			return ResolvedConfig{}, fmt.Errorf("objectstore publish_uri must not contain escaped path separators")
		}
		backend := "s3"
		if endpoint.Scheme == "s3" {
			if c.S3ObjectstoreModule == "" || c.GCSObjectstoreModule != "" {
				return ResolvedConfig{}, fmt.Errorf("s3:// publish_uri requires s3_objectstore_module and forbids gcs_objectstore_module")
			}
			resolved.ObjectstoreModule = c.S3ObjectstoreModule
		} else {
			if c.GCSObjectstoreModule == "" || c.S3ObjectstoreModule != "" {
				return ResolvedConfig{}, fmt.Errorf("gs:// publish_uri requires gcs_objectstore_module and forbids s3_objectstore_module")
			}
			backend = "gcs"
			resolved.ObjectstoreModule = c.GCSObjectstoreModule
		}
		resolved.Type = TransportObjectstore
		resolved.ObjectstoreDestination = &objectstore.Destination{Backend: backend, Bucket: endpoint.Host}
		// net/url decodes the prefix once.
		resolved.KeyPrefix = strings.TrimPrefix(endpoint.Path, "/")
	default:
		return ResolvedConfig{}, fmt.Errorf("publisher publish_uri must use https://, s3://, or gs://")
	}
	return resolved, resolved.Validate()
}

// Validate checks a resolved or recorded destination before publication.
func (c ResolvedConfig) Validate() error {
	if _, err := publicationAdapterForFormat(c.Format); err != nil {
		return err
	}
	switch c.TransportType() {
	case TransportObjectstore:
		return c.validateObjectstore()
	case TransportHTTP:
		if c.ObjectstoreModule != "" || c.KeyPrefix != "" {
			return fmt.Errorf("objectstore_module and key_prefix require publisher type objectstore")
		}
	default:
		return fmt.Errorf("publisher type must be http or objectstore")
	}
	endpoint, err := url.Parse(c.BaseURL)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Fragment != "" || endpoint.Opaque != "" {
		return fmt.Errorf("shared result-store base_url must be an HTTPS URL without credentials or fragment")
	}
	if _, err = url.ParseQuery(endpoint.RawQuery); err != nil {
		return fmt.Errorf("publisher base_url query: %w", err)
	}
	if strings.TrimSpace(c.AuthProfile) != c.AuthProfile {
		return fmt.Errorf("publisher auth_profile must have no surrounding whitespace")
	}
	return nil
}

func (c ResolvedConfig) validateObjectstore() error {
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
