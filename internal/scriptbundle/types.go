// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptbundle

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// ManifestFilename is the conventional bundle manifest name.
	ManifestFilename = "maestro.yaml"

	// ManifestSchemaVersion is the only manifest schema understood by this
	// implementation.
	ManifestSchemaVersion = 1

	// PayloadSchemaVersion versions the source-neutral JSON transport envelope
	// independently from the operator-authored manifest.
	PayloadSchemaVersion = 1

	// DefaultScriptsRoot keeps the smallest useful manifest to one field while
	// preserving an explicit normalized value for validation and hashing.
	DefaultScriptsRoot = "scripts"
)

const (
	// These are preliminary values based on current usages. Increase as necessary.
	maxRepositoryLength = 2048
	maxCommitSHALength  = 64
	maxRefLength        = 512
	maxCIRunIDLength    = 256
	maxCIRunURLLength   = 2048
	maxModuleNameLength = 128
	maxRequiredModules  = 128

	maxManifestBytes = 64 * 1024
	// MaxScriptCount also bounds snapshots read from legacy storage.
	MaxScriptCount = 512
	// MaxScriptBytes bounds each script before loading stored contents.
	MaxScriptBytes = 1 * 1024 * 1024
	// MaxBundleScriptBytes bounds the complete retained and uploaded source set.
	MaxBundleScriptBytes = 16 * 1024 * 1024
	maxPathBytes         = 1024
	maxLogicalNameBytes  = 255
)

var digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ScriptBundleManifest is the portable, tenant-independent content contract
// authored in maestro.yaml.
type ScriptBundleManifest struct {
	SchemaVersion int                       `json:"schema_version" yaml:"schema_version"`
	Scripts       ScriptSelection           `json:"scripts" yaml:"scripts"`
	Compatibility ScriptBundleCompatibility `json:"compatibility,omitempty" yaml:"compatibility,omitempty"`
}

// ScriptSelection identifies the repository-relative tree containing scripts.
// Every regular .star file below Root is part of the bundle.
type ScriptSelection struct {
	Root string `json:"root,omitempty" yaml:"root,omitempty"`
}

// ScriptBundleCompatibility records requirements that a later authoritative
// server planner evaluates against a tenant runtime. Local validation only
// validates and canonicalizes their representation.
type ScriptBundleCompatibility struct {
	RequiredModules []string `json:"required_modules,omitempty" yaml:"required_modules,omitempty"`
}

// ScriptBundlePayload is the source-neutral complete snapshot consumed by
// bundle validation. Git, a future HTTP client, and local disk can all produce
// this same DTO.
type ScriptBundlePayload struct {
	SchemaVersion int                  `json:"schema_version"`
	Manifest      ScriptBundleManifest `json:"manifest"`
	Files         []ScriptBundleFile   `json:"files"`
	Origin        *ScriptBundleOrigin  `json:"origin,omitempty"`
}

// ScriptBundleFile retains the repository-relative source path for diagnostics.
// The bundle digest is based on the validated logical name and content, not
// this path.
type ScriptBundleFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// ScriptBundleOrigin is bounded, client-asserted diagnostic context. It is
// deliberately excluded from bundle identity and must not be treated as trusted
// server origin.
type ScriptBundleOrigin struct {
	DeliveryKind  string `json:"delivery_kind"`
	Repository    string `json:"repository,omitempty"`
	CommitSHA     string `json:"commit_sha,omitempty"`
	Ref           string `json:"ref,omitempty"`
	CIRunID       string `json:"ci_run_id,omitempty"`
	CIRunURL      string `json:"ci_run_url,omitempty"`
	DirtyWorktree bool   `json:"dirty_worktree"`
}

// Script is a validated script with its stable logical name and direct load()
// dependencies.
type Script struct {
	Name         string   `json:"name"`
	Path         string   `json:"path"`
	Content      string   `json:"content"`
	Dependencies []string `json:"dependencies"`
}

// Bundle is a validated, deterministic snapshot. Scripts and DependencyOrder
// are sorted so callers never depend on map or filesystem iteration order.
type Bundle struct {
	Payload         ScriptBundlePayload `json:"payload"`
	Scripts         []Script            `json:"scripts"`
	DependencyOrder []string            `json:"dependency_order"`
	Digest          Digest              `json:"digest"`
}

// Digest is a canonical lowercase hexadecimal SHA-256 content digest.
type Digest string

// ReleaseIdentity identifies desired script state independently of any stored
// release row. More than one release ID can have the same identity.
type ReleaseIdentity struct {
	BundleDigest        Digest `json:"bundle_digest"`
	ScriptRuntimeDigest Digest `json:"script_runtime_digest"`
}

// ParseDigest validates and returns a strongly typed digest.
func ParseDigest(value string) (Digest, error) {
	if !digestPattern.MatchString(value) {
		return "", fmt.Errorf("digest must match %q", digestPattern.String())
	}
	return Digest(value), nil
}

// String implements fmt.Stringer.
func (d Digest) String() string {
	return string(d)
}

func validateOrigin(origin *ScriptBundleOrigin) error {
	if origin == nil {
		return nil
	}

	if origin.DeliveryKind != "push" {
		return errors.New("origin delivery_kind must be \"push\"")
	}
	if err := validateText("origin repository", origin.Repository, maxRepositoryLength); err != nil {
		return err
	}
	if err := validateText("origin commit_sha", origin.CommitSHA, maxCommitSHALength); err != nil {
		return err
	}
	if err := validateText("origin ref", origin.Ref, maxRefLength); err != nil {
		return err
	}
	if err := validateText("origin ci_run_id", origin.CIRunID, maxCIRunIDLength); err != nil {
		return err
	}
	if err := validateText("origin ci_run_url", origin.CIRunURL, maxCIRunURLLength); err != nil {
		return err
	}
	return nil
}

func validateText(field, value string, maxLength int) error {
	if !utf8.ValidString(value) {
		return fmt.Errorf("%s must be valid UTF-8", field)
	}
	if len(value) > maxLength {
		return fmt.Errorf("%s exceeds %d bytes", field, maxLength)
	}
	if strings.TrimSpace(value) != value {
		return fmt.Errorf("%s must not have surrounding whitespace", field)
	}
	if strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return fmt.Errorf("%s must not contain control characters", field)
	}
	return nil
}
