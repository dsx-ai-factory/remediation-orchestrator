// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package moduleloader

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

type ParsedTOMLConfig struct {
	moduleConfig              modules.Config
	modules                   map[string]toml.Primitive
	metadata                  toml.MetaData
	secrets                   map[string]string
	requireUIAuth             bool
	logPathLevelOverrides     map[string]string
	logFunctionLevelOverrides map[string]string

	// clusterIDOverride supplies the deployment cluster ID for configs with no
	// slurm section (integration tests that mock slurm); empty in production.
	clusterIDOverride string
}

type configFromTOMLOptions struct {
	resolveExternalPlaceholders bool
}

// ConfigFromTOMLOption configures how TOML placeholders are resolved.
type ConfigFromTOMLOption func(*configFromTOMLOptions)

func defaultConfigFromTOMLOptions() configFromTOMLOptions {
	return configFromTOMLOptions{
		resolveExternalPlaceholders: true,
	}
}

// WithoutExternalPlaceholderResolution leaves {env:...}, {file:...},
// {jsonfile:...}, and {jsonfile_as_file:...} placeholders untouched.
func WithoutExternalPlaceholderResolution() ConfigFromTOMLOption {
	return func(opts *configFromTOMLOptions) {
		opts.resolveExternalPlaceholders = false
	}
}

// NewConfigFromTOML may resolve placeholders by reading environment variables,
// reading files, and materializing secret files. Do not call it from workflow
// context; use NewConfigFromTOMLForWorkflow there so replay does not depend on
// host state or write files.
func NewConfigFromTOML(input string, opts ...ConfigFromTOMLOption) (*ParsedTOMLConfig, error) {
	parsedOpts := defaultConfigFromTOMLOptions()
	for _, opt := range opts {
		if opt != nil {
			opt(&parsedOpts)
		}
	}
	return newConfigFromTOML(input, parsedOpts)
}

// NewConfigFromTOMLForWorkflow parses TOML without resolving placeholders that
// read host state or materialize files. Workflow code only needs deterministic
// module registrations; activity/runtime code should use NewConfigFromTOML when
// it needs real secret values or file paths.
func NewConfigFromTOMLForWorkflow(input string) (*ParsedTOMLConfig, error) {
	return NewConfigFromTOML(input, WithoutExternalPlaceholderResolution())
}

// SetClusterIDOverride sets the deployment cluster ID used when the config has
// no slurm section (integration tests that mock slurm).
func (pt *ParsedTOMLConfig) SetClusterIDOverride(clusterID string) {
	pt.clusterIDOverride = clusterID
}

func newConfigFromTOML(input string, opts configFromTOMLOptions) (*ParsedTOMLConfig, error) {
	input, err := stripCommentsInTomlString(input)
	if err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}

	replacedInput := input
	if opts.resolveExternalPlaceholders {
		replacedInput, err = resolveExternalPlaceholders(replacedInput)
		if err != nil {
			return nil, err
		}
	}

	var config struct {
		CSP                      string `toml:"csp"`
		Datacenter               string `toml:"datacenter"`
		DefaultTenantMetricLabel string `toml:"default_tenant_metric_label"`
		EnvColor                 string `toml:"env_color"`
		TemporalUIBaseURL        string `toml:"temporal_ui_base_url"`
		WorkflowLogsBaseURL      string `toml:"workflow_logs_base_url"`
		MaestroHostname          string `toml:"maestro_hostname,omitempty"`

		Environments []struct {
			Name        string `toml:"name"`
			URL         string `toml:"url"`
			Color       string `toml:"color"`
			Description string `toml:"description"`
		} `toml:"environments"`

		Modules map[string]toml.Primitive `toml:"modules"`

		Secrets map[string]string `toml:"secrets"`

		LogLevels struct {
			PathOverrides     map[string]string `toml:"path_levels"`
			FunctionOverrides map[string]string `toml:"function_levels"`
		} `toml:"loglevels"`
	}
	metadata, err := toml.Decode(replacedInput, &config)
	if err != nil {
		return nil, err
	}

	environments := make([]tenant.Environment, len(config.Environments))
	for i, env := range config.Environments {
		environments[i] = tenant.Environment{
			Name:        env.Name,
			URL:         env.URL,
			Color:       env.Color,
			Description: env.Description,
		}
	}

	return &ParsedTOMLConfig{
		moduleConfig: modules.Config{
			CSP:                      config.CSP,
			Datacenter:               config.Datacenter,
			DefaultTenantMetricLabel: strings.TrimSpace(config.DefaultTenantMetricLabel),
			EnvColor:                 config.EnvColor,
			TemporalUIBaseURL:        config.TemporalUIBaseURL,
			WorkflowLogsBaseURL:      config.WorkflowLogsBaseURL,
			MaestroHostname:          config.MaestroHostname,
			Environments:             environments,
		},
		modules:                   config.Modules,
		metadata:                  metadata,
		secrets:                   config.Secrets,
		logPathLevelOverrides:     config.LogLevels.PathOverrides,
		logFunctionLevelOverrides: config.LogLevels.FunctionOverrides,
	}, nil
}

// LogPathLevelOverrides returns the source-path -> minimum-level map
// configured under [loglevels].path_levels. Keys are path fragments
// matched against log call sites (e.g. "modules/ssh");
// values are slog level names ("debug", "info", "warn", "error").
// Consumed at startup by sdk/loglevels, which parses and validates
// the level names. Returns a defensive copy so mutation by callers
// cannot leak back into the parsed config.
func (pt *ParsedTOMLConfig) LogPathLevelOverrides() map[string]string {
	return maps.Clone(pt.logPathLevelOverrides)
}

// LogFunctionLevelOverrides returns the function-prefix -> minimum-level map
// configured under [loglevels].function_levels.
func (pt *ParsedTOMLConfig) LogFunctionLevelOverrides() map[string]string {
	return maps.Clone(pt.logFunctionLevelOverrides)
}

func (pt *ParsedTOMLConfig) Config() modules.Config {
	return pt.moduleConfig
}

func (pt *ParsedTOMLConfig) Secrets() map[string]string {
	return pt.secrets
}

func resolveExternalPlaceholders(input string) (string, error) {
	envReplacedInput, err := replacePattern(input, regexp.MustCompile(`\{env:([A-Z_][A-Z0-9_]*)\}`),
		func(envVar string) error {
			if _, ok := os.LookupEnv(envVar); !ok {
				return fmt.Errorf("expected env variable %s to be set, but it wasn't", envVar)
			}
			return nil
		},
		func(envVar string) string {
			envVarVal, _ := os.LookupEnv(envVar) // already validated that the env var exists
			return tomlEscapeBasicString(envVarVal)
		},
	)
	if err != nil {
		return "", err
	}

	fileReplacements := map[string]string{}
	replacedInput, err := replacePattern(envReplacedInput, regexp.MustCompile(`\{file:([^\}]+)\}`),
		func(filePath string) error {
			if _, statErr := os.Stat(filePath); statErr != nil {
				return fmt.Errorf("failed to stat file %s: %w", filePath, statErr)
			}
			secret, readErr := os.ReadFile(filePath)
			if readErr != nil {
				return fmt.Errorf("failed to read file %s: %w", filePath, readErr)
			}
			fileReplacements[filePath] = strings.TrimSpace(string(secret))
			return nil
		},
		func(filePath string) string {
			return tomlEscapeBasicString(fileReplacements[filePath])
		},
	)
	if err != nil {
		return "", err
	}

	placeholderResolvers := []struct {
		pattern *regexp.Regexp
		resolve func(string) (string, error)
	}{
		{regexp.MustCompile(`\{jsonfile_as_file:([^\}]+)\}`), resolveJSONFileAsFilePlaceholder},
		{regexp.MustCompile(`\{jsonfile:([^\}]+)\}`), resolveJSONFilePlaceholder},
	}
	for _, r := range placeholderResolvers {
		replacedInput, err = replacePatternWithResolver(replacedInput, r.pattern, r.resolve)
		if err != nil {
			return "", err
		}
	}
	return replacedInput, nil
}

func resolveJSONFilePlaceholder(jsonFileRef string) (string, error) {
	filePath, jsonField, ok := splitJSONFileRef(jsonFileRef)
	if !ok {
		return "", fmt.Errorf("invalid jsonfile reference %q: expected /path/to/file:field", jsonFileRef)
	}

	value, err := readJSONFileField(filePath, jsonField)
	if err != nil {
		return "", err
	}
	return tomlEscapeBasicString(value), nil
}

func splitJSONFileRef(jsonFileRef string) (string, string, bool) {
	i := strings.LastIndex(jsonFileRef, ":")
	if i <= 0 || i == len(jsonFileRef)-1 {
		return "", "", false
	}
	return jsonFileRef[:i], jsonFileRef[i+1:], true
}

func resolveJSONFileAsFilePlaceholder(jsonFileRef string) (string, error) {
	filePath, jsonField, ok := splitJSONFileRef(jsonFileRef)
	if !ok {
		return "", fmt.Errorf("invalid jsonfile_as_file reference %q: expected /path/to/file:field", jsonFileRef)
	}

	secret, err := readJSONFileField(filePath, jsonField)
	if err != nil {
		return "", err
	}
	return writeMaterializedSecret(filePath, jsonField, secret)
}

func readJSONFileField(filePath, jsonField string) (string, error) {
	secretBytes, err := os.ReadFile(filePath)
	if err != nil {
		return "", fmt.Errorf("failed to read file %s: %w", filePath, err)
	}

	var secretJSON map[string]string
	err = json.Unmarshal(secretBytes, &secretJSON)
	if err != nil {
		return "", fmt.Errorf("failed to parse JSON secret file %s: %w", filePath, err)
	}

	secret, ok := secretJSON[jsonField]
	if !ok {
		return "", fmt.Errorf("JSON secret file %s missing field %q", filePath, jsonField)
	}
	return secret, nil
}

func writeMaterializedSecret(sourcePath, jsonField, secret string) (string, error) {
	hash := sha256.Sum256([]byte(sourcePath + "\x00" + jsonField))
	dir := filepath.Join(os.TempDir(), "maestro-config-secrets")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("failed to create materialized secret directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("failed to set materialized secret directory permissions: %w", err)
	}

	// Paths are deterministic so config reloads overwrite the same source field.
	// We intentionally leave old paths in the temp directory for the pod lifetime:
	// deleting them during a reload could break runtimes still using a previous
	// config snapshot.
	path := filepath.Join(dir, hex.EncodeToString(hash[:])+"-"+sanitizeMaterializedSecretName(jsonField))
	tmpFile, err := os.CreateTemp(dir, ".tmp-"+sanitizeMaterializedSecretName(jsonField)+"-")
	if err != nil {
		return "", fmt.Errorf("failed to create materialized secret temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer func() {
		_ = os.Remove(tmpPath)
	}()

	if _, err := tmpFile.WriteString(secret); err != nil {
		_ = tmpFile.Close()
		return "", fmt.Errorf("failed to write materialized secret temp file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return "", fmt.Errorf("failed to close materialized secret temp file: %w", err)
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return "", fmt.Errorf("failed to set materialized secret temp file permissions: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return "", fmt.Errorf("failed to replace materialized secret file: %w", err)
	}
	return path, nil
}

func sanitizeMaterializedSecretName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('_')
	}
	if b.Len() == 0 {
		return "secret"
	}
	return b.String()
}

// GetModuleNames returns the names of all modules configured in this config.
func (pt *ParsedTOMLConfig) GetModuleNames() []string {
	names := make([]string, 0, len(pt.modules))
	for name := range pt.modules {
		names = append(names, name)
	}
	return names
}

func (pt *ParsedTOMLConfig) SetMaestroHostname(maestroHostname string) {
	pt.moduleConfig.MaestroHostname = maestroHostname
}

func (pt *ParsedTOMLConfig) SetRequireUIAuth(requireUIAuth bool) {
	pt.requireUIAuth = requireUIAuth
}

// GetModuleConfig retrieves and decodes the configuration for a specific module
func (pt *ParsedTOMLConfig) GetModuleConfig(moduleName string, configDest modules.ModuleConfig) error {
	mod, ok := pt.modules[moduleName]
	if !ok {
		return fmt.Errorf("module name %q not found in config: %w", moduleName, ErrModuleNotFound)
	}

	err := pt.metadata.PrimitiveDecode(mod, configDest)
	if err != nil {
		return fmt.Errorf("failed to decode config for module %s: %w", moduleName, err)
	}

	return nil
}

// stripCommentsInTomlString marshals and unmarshal a TOML config string. The purpose
// for doing this is to strip away any config that has been commented out.
func stripCommentsInTomlString(input string) (string, error) {
	var originalConfig toml.Primitive
	_, err := toml.Decode(input, &originalConfig)
	if err != nil {
		return "", fmt.Errorf("decoding input: %w", err)
	}

	buf := new(bytes.Buffer)
	err = toml.NewEncoder(buf).Encode(originalConfig)
	if err != nil {
		return "", fmt.Errorf("encoding input: %w", err)
	}

	return buf.String(), nil
}

// tomlEscapeBasicString escapes a resolved placeholder value so it can be
// spliced directly into a TOML basic ("...") string. Placeholder resolution
// is raw text substitution into the TOML source before parsing, so an
// unescaped value containing a quote or control character would terminate
// the surrounding string early and corrupt the rest of the line.
func tomlEscapeBasicString(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

// replacePattern finds all matches of the given regex pattern in input,
// validates each match using the validate function, and replaces each match
// using the replace function. The capture group at index 1 is passed to both functions.
func replacePattern(input string, pattern *regexp.Regexp, validate func(string) error, replace func(string) string) (string, error) {
	matches := pattern.FindAllStringSubmatch(input, -1)
	for _, match := range matches {
		if err := validate(match[1]); err != nil {
			return "", err
		}
	}

	return pattern.ReplaceAllStringFunc(input, func(match string) string {
		captured := pattern.FindStringSubmatch(match)[1]
		return replace(captured)
	}), nil
}

func replacePatternWithResolver(input string, pattern *regexp.Regexp, resolve func(string) (string, error)) (string, error) {
	matches := pattern.FindAllStringSubmatchIndex(input, -1)
	if len(matches) == 0 {
		return input, nil
	}

	var b strings.Builder
	last := 0
	for _, match := range matches {
		// Match indexes are [fullStart, fullEnd, captureStart, captureEnd].
		// This helper only supports patterns with one capture group because the
		// captured placeholder body is the resolver input.
		if len(match) < 4 || match[2] < 0 || match[3] < 0 {
			return "", fmt.Errorf("placeholder pattern %q must include one capture group", pattern.String())
		}
		replacement, err := resolve(input[match[2]:match[3]])
		if err != nil {
			return "", err
		}
		b.WriteString(input[last:match[0]])
		b.WriteString(replacement)
		last = match[1]
	}
	b.WriteString(input[last:])
	return b.String(), nil
}

var ErrModuleNotFound = errors.New("module not found in config")

// MergeConfigTOML deep-merges an override TOML string into a base TOML string.
// Override values replace base values at leaf level; nested maps are merged recursively.
func MergeConfigTOML(base, override string) (string, error) {
	var baseMap map[string]any
	if _, err := toml.Decode(base, &baseMap); err != nil {
		return "", fmt.Errorf("decoding base config: %w", err)
	}
	var overrideMap map[string]any
	if _, err := toml.Decode(override, &overrideMap); err != nil {
		return "", fmt.Errorf("decoding override config: %w", err)
	}
	deepMerge(baseMap, overrideMap)
	buf := new(bytes.Buffer)
	if err := toml.NewEncoder(buf).Encode(baseMap); err != nil {
		return "", fmt.Errorf("encoding merged config: %w", err)
	}
	return buf.String(), nil
}

func deepMerge(base, override map[string]any) {
	for k, ov := range override {
		if bv, ok := base[k]; ok {
			if bMap, bOK := bv.(map[string]any); bOK {
				if oMap, oOK := ov.(map[string]any); oOK {
					deepMerge(bMap, oMap)
					continue
				}
			}
		}
		base[k] = ov
	}
}

func getConfig[T modules.ModuleConfig](c *ParsedTOMLConfig, moduleName string) (*T, error) {
	mod, ok := c.modules[moduleName]
	if !ok {
		return nil, fmt.Errorf("module name %q not found in config: %w", moduleName, ErrModuleNotFound)
	}

	var t T
	err := c.metadata.PrimitiveDecode(mod, &t)
	if err != nil {
		return nil, fmt.Errorf("failed to decode config for module %s: %w", moduleName, err)
	}

	err = t.Validate()
	if err != nil {
		return nil, fmt.Errorf("validation failed for module %s: %w", moduleName, err)
	}

	return &t, nil
}
