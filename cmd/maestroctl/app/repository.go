// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptprepare"
)

var teleportAppPattern = regexp.MustCompile(`^[a-z0-9](?:[-a-z0-9]*[a-z0-9])?$`)

// deployment is a deployments/<name>/deployment.yaml matched by -deployments,
// with its tenants' script bundle manifests.
type deployment struct {
	name      string
	file      string
	config    deploymentConfig
	manifests []string
}

type deploymentConfig struct {
	SchemaVersion   int    `yaml:"schema_version"`
	Authentication  string `yaml:"authentication"`
	MaestroURL      string `yaml:"maestro_url"`
	MaestroAPIScope string `yaml:"maestro_api_scope"`
	TeleportApp     string `yaml:"teleport_app"`
}

func repositoryFlags(flags *flag.FlagSet) (root, pattern *string) {
	root = flags.String("repository", ".", "repository root, containing maestro-repository.yaml")
	pattern = flags.String("deployments", "", "glob of deployments/<deployment>/deployment.yaml files, relative to the repository")
	return root, pattern
}

// findDeployments checks the repository at root and returns the deployments
// whose deployment.yaml matches pattern, each with its tenant manifests.
func findDeployments(root, pattern string) ([]deployment, error) {
	if pattern == "" {
		return nil, errors.New("-deployments is required")
	}
	if err := scriptbundle.CheckRepository(root); err != nil {
		return nil, err
	}
	deployments, err := matchDeployments(root, pattern)
	if err != nil {
		return nil, err
	}
	for i := range deployments {
		directories, err := tenantDirectories(root, deployments[i].file)
		if err != nil {
			return nil, err
		}
		for _, directory := range directories {
			manifest := path.Join(directory, scriptbundle.ManifestFilename)
			if !scriptprepare.ValidManifest(manifest) {
				return nil, fmt.Errorf("manifest %q must be deployments/<deployment>/tenants/<tenant>/maestro.yaml", manifest)
			}
			if _, statErr := scriptprepare.LstatWithoutSymlinks(root, manifest); errors.Is(statErr, fs.ErrNotExist) {
				return nil, fmt.Errorf("tenant directory %s has no %s", directory, scriptbundle.ManifestFilename)
			} else if statErr != nil {
				return nil, statErr
			}
			deployments[i].manifests = append(deployments[i].manifests, manifest)
		}
	}
	return deployments, nil
}

// matchDeployments returns the deployments whose deployment.yaml matches
// pattern, relative to root, without their tenants.
func matchDeployments(root, pattern string) ([]deployment, error) {
	if pattern == "" {
		return nil, errors.New("-deployments is required")
	}
	matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(pattern)))
	if err != nil {
		return nil, fmt.Errorf("invalid -deployments pattern %q: %w", pattern, err)
	}
	deployments := make([]deployment, 0, len(matches))
	for _, match := range matches {
		relative, err := filepath.Rel(root, match)
		if err != nil {
			return nil, err
		}
		file := filepath.ToSlash(relative)
		parts := strings.Split(file, "/")
		if len(parts) != 3 || parts[0] != "deployments" || parts[2] != "deployment.yaml" {
			return nil, fmt.Errorf("-deployments matched %s; it must only match deployments/<deployment>/deployment.yaml", file)
		}
		config, err := readDeploymentConfig(match)
		if err != nil {
			return nil, fmt.Errorf("deployment %s: %w", file, err)
		}
		deployments = append(deployments, deployment{name: parts[1], file: file, config: config})
	}
	return deployments, nil
}

// tenantDirectories lists the deployments/<deployment>/tenants/<tenant>
// entries beside a deployment.yaml. Regular files are not tenants, and a
// deployment without a tenants directory has none. Symlinked entries are
// listed so that reading their files fails instead of skipping them.
func tenantDirectories(root, deploymentFile string) ([]string, error) {
	tenants := path.Join(path.Dir(deploymentFile), "tenants")
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(tenants)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	directories := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			continue
		}
		directories = append(directories, path.Join(tenants, entry.Name()))
	}
	return directories, nil
}

func readDeploymentConfig(file string) (deploymentConfig, error) {
	contents, err := os.ReadFile(file)
	if err != nil {
		return deploymentConfig{}, err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(contents))
	decoder.KnownFields(true)
	var config deploymentConfig
	if err := decoder.Decode(&config); err != nil {
		return deploymentConfig{}, fmt.Errorf("decode: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return deploymentConfig{}, errors.New("deployment must contain exactly one YAML document")
		}
		return deploymentConfig{}, fmt.Errorf("decode trailing content: %w", err)
	}
	if config.SchemaVersion != 1 {
		return deploymentConfig{}, fmt.Errorf("unsupported schema_version %d; expected 1", config.SchemaVersion)
	}
	switch config.Authentication {
	case "bearer", "nvproxy":
		if config.MaestroURL == "" || config.MaestroAPIScope == "" || config.TeleportApp != "" {
			return deploymentConfig{}, fmt.Errorf("%s authentication needs maestro_url and maestro_api_scope, and no teleport_app", config.Authentication)
		}
	case "teleport":
		if !teleportAppPattern.MatchString(config.TeleportApp) || config.MaestroURL != "" || config.MaestroAPIScope != "" {
			return deploymentConfig{}, errors.New("teleport authentication needs a lowercase teleport_app, and no maestro_url or maestro_api_scope")
		}
	default:
		return deploymentConfig{}, fmt.Errorf("unsupported authentication %q; expected bearer, nvproxy, or teleport", config.Authentication)
	}
	return config, nil
}
