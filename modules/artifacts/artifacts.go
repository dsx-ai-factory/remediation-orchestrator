// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package artifacts

import (
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/artifacts/registry"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/ssh"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

var errSSHRequired = errors.New("SSH module required for binary deployment")

const (
	// defaultCacheTTL is the default cache TTL if not configured
	// Set to 4 hours as platform/binaries are unlikely to change during workflow
	// unless machine is reimaged or power cycled
	defaultCacheTTL = 4 * time.Hour

	// tlsCacheKey is the ThreadLocalStorage key for artifacts cache
	tlsCacheKey = "__artifacts_cache"
)

// ModuleConfig defines the configuration for the artifacts module.
type ModuleConfig struct {
	// RemoteBinaryDir is the directory on remote hosts where binaries are cached.
	// Defaults to "/tmp/maestro/binaries"
	RemoteBinaryDir string `toml:"remote_binary_dir,omitempty"`

	// CacheTTL is how long to cache platform detection and binary paths within a workflow.
	// Defaults to 4 hours. Set to 0 to disable caching.
	CacheTTL time.Duration `toml:"cache_ttl,omitempty"`
}

// Validate implements the modules.ModuleConfig interface.
func (c ModuleConfig) Validate() error {
	// No validation needed - all fields have sensible defaults
	return nil
}

type Module struct {
	ssh    *ssh.Module
	config ModuleConfig
	store  registry.Store
}

// platformEntry represents a cached platform detection result
type platformEntry struct {
	platform string
	cachedAt time.Time
}

// binaryEntry represents a cached binary deployment
type binaryEntry struct {
	remotePath string
	cachedAt   time.Time
}

// artifactsCache stores workflow-scoped cache data in workflow.Context
type artifactsCache struct {
	platforms   map[string]platformEntry // host -> platform entry
	binaries    map[string]binaryEntry   // "host:binary:checksum" -> binary entry
	directories map[string]time.Time     // "host:dir" -> timestamp
	cacheTTL    time.Duration
}

// NewModule creates a new artifacts module, depends on the SSH module
func NewModule(w worker.Worker, cfg ModuleConfig, sshMod *ssh.Module) (*Module, error) {
	// Apply defaults
	if cfg.RemoteBinaryDir == "" {
		cfg.RemoteBinaryDir = "/tmp/maestro/binaries"
	}
	if cfg.CacheTTL == 0 {
		cfg.CacheTTL = defaultCacheTTL
	}

	return &Module{
		ssh:    sshMod,
		config: cfg,
		store:  registry.Default,
	}, nil
}

func (*Module) FileSourceSpecs() []scriptrt.FileSourceSpec {
	return []scriptrt.FileSourceSpec{registry.FileSourceSpec()}
}

func (m *Module) Doc() string {
	return "Artifacts module provides utilities for deploying/running binaries on remote hosts."
}

// getOrCreateCache retrieves the artifacts cache from ThreadLocalStorage or creates a new one.
// The cache is stored by pointer, so mutations to the returned cache are persisted.
func (m *Module) getOrCreateCache(tls *scriptrt.ThreadLocalStorage) *artifactsCache {
	if tls == nil {
		// No ThreadLocalStorage - return empty cache (won't persist)
		return &artifactsCache{
			platforms:   make(map[string]platformEntry),
			binaries:    make(map[string]binaryEntry),
			directories: make(map[string]time.Time),
			cacheTTL:    m.config.CacheTTL,
		}
	}

	// Try to get existing cache
	if val := tls.GetAny(tlsCacheKey); val != nil {
		if cache, ok := val.(*artifactsCache); ok {
			return cache
		}
	}

	// Create new cache
	cache := &artifactsCache{
		platforms:   make(map[string]platformEntry),
		binaries:    make(map[string]binaryEntry),
		directories: make(map[string]time.Time),
		cacheTTL:    m.config.CacheTTL,
	}

	// Store in ThreadLocalStorage
	tls.SetAny(tlsCacheKey, cache)
	return cache
}

// invalidateCache clears the entire artifacts cache from ThreadLocalStorage
func (m *Module) invalidateCache(tls *scriptrt.ThreadLocalStorage) {
	if tls == nil {
		return
	}
	tls.SetAny(tlsCacheKey, nil)
}

// detectPlatform runs `uname -s && uname -m` on the remote host to determine platform.
// Returns platform string like "linux_x86_64" or "macos_arm64" and whether it was cached.
// Results are cached in ThreadLocalStorage for the duration of the workflow.
func (m *Module) detectPlatform(ctx workflow.Context, tls *scriptrt.ThreadLocalStorage, nodeID string) (platform string, cacheHit bool, err error) {
	if m.ssh == nil {
		return "", false, errSSHRequired
	}

	// Get or create cache
	cache := m.getOrCreateCache(tls)

	// Check cache first
	if entry, ok := cache.platforms[nodeID]; ok {
		// Check if cache entry is still valid
		now := workflow.Now(ctx)
		if now.Sub(entry.cachedAt) < cache.cacheTTL {
			return entry.platform, true, nil
		}
	}

	// Cache miss or expired - detect platform
	result, err := m.ssh.ExecuteCommand(ctx, command.ExecuteCommandArgs{
		NodeID:  nodeID,
		Command: "uname",
		Args:    []string{"-s"},
	})
	if err != nil {
		return "", false, fmt.Errorf("failed to detect OS: %w", err)
	}
	if result.ExitCode != 0 {
		return "", false, fmt.Errorf("uname -s failed with exit code %d: %s", result.ExitCode, result.Stderr)
	}
	osName := strings.TrimSpace(result.Stdout)

	result, err = m.ssh.ExecuteCommand(ctx, command.ExecuteCommandArgs{
		NodeID:  nodeID,
		Command: "uname",
		Args:    []string{"-m"},
	})
	if err != nil {
		return "", false, fmt.Errorf("failed to detect architecture: %w", err)
	}
	if result.ExitCode != 0 {
		return "", false, fmt.Errorf("uname -m failed with exit code %d: %s", result.ExitCode, result.Stderr)
	}
	archName := strings.TrimSpace(result.Stdout)

	platform = normalizePlatform(osName, archName)

	// Store in cache (mutates cache map, no context update needed)
	cache.platforms[nodeID] = platformEntry{
		platform: platform,
		cachedAt: workflow.Now(ctx),
	}

	return platform, false, nil
}

// normalizePlatform converts uname output to our platform format.
func normalizePlatform(osName, archName string) string {
	os := strings.ToLower(osName)
	if os == "darwin" {
		os = "macos"
	}

	arch := strings.ToLower(archName)
	switch arch {
	case "amd64":
		arch = "x86_64"
	case "aarch64":
		arch = "arm64"
	}

	return os + "_" + arch
}

// ensureBinaryResult contains the result of ensuring a binary exists on the remote host.
type ensureBinaryResult struct {
	remotePath     string
	binaryCacheHit bool
	dirCacheHit    bool
}

// ensureBinary checks if the binary exists on the remote host, and uploads it if not.
// Returns the absolute path to the binary on the remote host and cache hit information.
// Binary paths and directory creation are cached to avoid redundant SSH operations.
func (m *Module) ensureBinary(ctx workflow.Context, tls *scriptrt.ThreadLocalStorage, nodeID, baseName, platform string) (ensureBinaryResult, error) {
	if m.ssh == nil {
		return ensureBinaryResult{}, errSSHRequired
	}

	// Resolve binary from registry
	checksum, err := m.store.Resolve(baseName, platform)
	if err != nil {
		return ensureBinaryResult{}, fmt.Errorf("failed to resolve binary %q for platform %q: %w", baseName, platform, err)
	}

	// Compute remote path
	remotePath := filepath.Join(m.config.RemoteBinaryDir, fmt.Sprintf("%s_%s_%s", baseName, platform, checksum))

	// Get or create cache
	cache := m.getOrCreateCache(tls)

	// Check cache first
	cacheKey := fmt.Sprintf("%s:%s:%s", nodeID, baseName, checksum)
	if entry, ok := cache.binaries[cacheKey]; ok {
		now := workflow.Now(ctx)
		if now.Sub(entry.cachedAt) < cache.cacheTTL {
			return ensureBinaryResult{
				remotePath:     entry.remotePath,
				binaryCacheHit: true,
				dirCacheHit:    true, // If binary is cached, directory must exist
			}, nil
		}
	}

	// Check if binary exists and is executable on remote host
	result, err := m.ssh.ExecuteCommand(ctx, command.ExecuteCommandArgs{
		NodeID:  nodeID,
		Command: "test",
		Args:    []string{"-x", remotePath},
	})
	if err != nil {
		return ensureBinaryResult{}, fmt.Errorf("failed to check if binary exists: %w", err)
	}

	if result.ExitCode == 0 {
		// Binary already exists and is executable - cache and return
		cache.binaries[cacheKey] = binaryEntry{
			remotePath: remotePath,
			cachedAt:   workflow.Now(ctx),
		}
		// Also cache the directory since binary exists
		dirCacheKey := fmt.Sprintf("%s:%s", nodeID, m.config.RemoteBinaryDir)
		cache.directories[dirCacheKey] = workflow.Now(ctx)

		return ensureBinaryResult{
			remotePath:     remotePath,
			binaryCacheHit: false, // Not from workflow cache, but found on remote
			dirCacheHit:    false, // Not from workflow cache (just discovered)
		}, nil
	}

	// Binary doesn't exist, need to upload
	path, _, err := m.store.GetBinary(baseName, platform)
	if err != nil {
		return ensureBinaryResult{}, fmt.Errorf("failed to get binary path: %w", err)
	}

	// Create scriptrt.File for the binary
	file := &scriptrt.File{
		Name:                 filepath.Base(path),
		FileSource:           registry.FileSourceName,
		FileSourceInternalID: checksum,
	}

	// Check if we've already created the directory for this host
	dirCacheKey := fmt.Sprintf("%s:%s", nodeID, m.config.RemoteBinaryDir)
	dirCacheHit := false
	if _, dirExists := cache.directories[dirCacheKey]; !dirExists {
		// Create parent directory using mkdir -p
		result, err = m.ssh.ExecuteCommand(ctx, command.ExecuteCommandArgs{
			NodeID:  nodeID,
			Command: "mkdir",
			Args:    []string{"-p", m.config.RemoteBinaryDir},
		})
		if err != nil {
			return ensureBinaryResult{}, fmt.Errorf("failed to create remote binary directory: %w", err)
		}
		if result.ExitCode != 0 {
			return ensureBinaryResult{}, fmt.Errorf("mkdir failed with exit code %d: %s", result.ExitCode, result.Stderr)
		}
		// Cache directory creation
		cache.directories[dirCacheKey] = workflow.Now(ctx)
	} else {
		dirCacheHit = true
	}

	// Upload via SFTP (using ssh module's write_file)
	_, err = m.ssh.WriteFile(ctx, ssh.WriteFileArgs{
		NodeID:     nodeID,
		RemotePath: remotePath,
		File:       file,
	})
	if err != nil {
		return ensureBinaryResult{}, fmt.Errorf("failed to upload binary: %w", err)
	}

	// Make executable
	result, err = m.ssh.ExecuteCommand(ctx, command.ExecuteCommandArgs{
		NodeID:  nodeID,
		Command: "chmod",
		Args:    []string{"+x", remotePath},
	})
	if err != nil {
		return ensureBinaryResult{}, fmt.Errorf("failed to make binary executable: %w", err)
	}
	if result.ExitCode != 0 {
		return ensureBinaryResult{}, fmt.Errorf("chmod failed with exit code %d: %s", result.ExitCode, result.Stderr)
	}

	// Cache the successful binary deployment
	cache.binaries[cacheKey] = binaryEntry{
		remotePath: remotePath,
		cachedAt:   workflow.Now(ctx),
	}

	return ensureBinaryResult{
		remotePath:     remotePath,
		binaryCacheHit: false,
		dirCacheHit:    dirCacheHit,
	}, nil
}

// RunArgs defines arguments for running a binary on a remote host.
type RunArgs struct {
	NodeID     string                       // Target Datacenter Node ID
	BinaryName string                       // Base name of binary (e.g., "hello_bin")
	Args       []string                     // Arguments to pass to the binary
	Env        map[string]string            // Environment variables
	TLS        *scriptrt.ThreadLocalStorage // Optional TLS for caching (if nil, no caching)
}

// CacheHits tracks which operations hit the cache vs. performed actual work.
type CacheHits struct {
	Platform  bool // true if platform was cached
	Binary    bool // true if binary path was cached
	Directory bool // true if directory was already created
}

// RunResult contains the result of running a binary.
type RunResult struct {
	Stdout    string
	Stderr    string
	ExitCode  int
	CacheHits CacheHits // Cache hit information for monitoring and debugging
}

// Run auto-detects the platform, deploys the binary if needed, and executes it.
// This is the primary Go API for running binaries on remote hosts.
// If execution fails due to missing or invalid binary, the cache is invalidated and retried once.
// TLS can be provided in RunArgs for caching; if nil, no caching is performed.
func (m *Module) Run(ctx workflow.Context, args RunArgs) (*RunResult, error) {
	if m.ssh == nil {
		return nil, errSSHRequired
	}

	result, err := m.runWithCache(ctx, args.TLS, args, false)
	if err != nil {
		return nil, err
	}

	// Check if execution failed due to binary not found or permission issues
	if m.isBinaryNotFoundError(result) {
		// Invalidate cache and retry once
		m.invalidateCache(args.TLS)
		return m.runWithCache(ctx, args.TLS, args, true)
	}

	return result, nil
}

// EnsureBinaryArgs defines arguments for ensuring a binary is deployed.
type EnsureBinaryArgs struct {
	NodeID     string                       // Target Datacenter Node ID
	BinaryName string                       // Base name of binary (e.g., "ibinterface")
	TLS        *scriptrt.ThreadLocalStorage // Optional TLS for caching (if nil, no caching)
}

// EnsureBinaryResult contains the result of ensuring a binary exists on the remote host.
type EnsureBinaryResult struct {
	RemotePath string    // Absolute path to the binary on the remote host
	CacheHits  CacheHits // Cache hit information for monitoring and debugging
}

// EnsureBinary deploys the binary to the remote host and returns its path.
// Does NOT execute the binary - useful when you need the path for other operations.
func (m *Module) EnsureBinary(ctx workflow.Context, args EnsureBinaryArgs) (*EnsureBinaryResult, error) {
	if m.ssh == nil {
		return nil, errSSHRequired
	}

	// Detect platform
	platform, platformCacheHit, err := m.detectPlatform(ctx, args.TLS, args.NodeID)
	if err != nil {
		return nil, fmt.Errorf("failed to detect platform: %w", err)
	}

	// Ensure binary is deployed
	binaryResult, err := m.ensureBinary(ctx, args.TLS, args.NodeID, args.BinaryName, platform)
	if err != nil {
		return nil, fmt.Errorf("failed to ensure binary: %w", err)
	}

	return &EnsureBinaryResult{
		RemotePath: binaryResult.remotePath,
		CacheHits: CacheHits{
			Platform:  platformCacheHit,
			Binary:    binaryResult.binaryCacheHit,
			Directory: binaryResult.dirCacheHit,
		},
	}, nil
}

// runWithCache is the internal implementation of Run
func (m *Module) runWithCache(ctx workflow.Context, tls *scriptrt.ThreadLocalStorage, args RunArgs, isRetry bool) (*RunResult, error) {
	// Detect platform
	platform, platformCacheHit, err := m.detectPlatform(ctx, tls, args.NodeID)
	if err != nil {
		return nil, fmt.Errorf("failed to detect platform: %w", err)
	}

	// Ensure binary is deployed
	binaryResult, err := m.ensureBinary(ctx, tls, args.NodeID, args.BinaryName, platform)
	if err != nil {
		return nil, fmt.Errorf("failed to ensure binary: %w", err)
	}

	// Execute
	result, err := m.ssh.ExecuteCommand(ctx, command.ExecuteCommandArgs{
		NodeID:      args.NodeID,
		Command:     binaryResult.remotePath,
		Args:        args.Args,
		Environment: args.Env,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to execute binary: %w", err)
	}

	return &RunResult{
		Stdout:   result.Stdout,
		Stderr:   result.Stderr,
		ExitCode: result.ExitCode,
		CacheHits: CacheHits{
			Platform:  platformCacheHit,
			Binary:    binaryResult.binaryCacheHit,
			Directory: binaryResult.dirCacheHit,
		},
	}, nil
}

// isBinaryNotFoundError checks if execution failed due to missing/invalid binary
func (m *Module) isBinaryNotFoundError(result *RunResult) bool {
	// Exit code 127: command not found
	// Exit code 126: command found but not executable
	if result.ExitCode == 126 || result.ExitCode == 127 {
		return true
	}

	// Check stderr for common error patterns
	stderrLower := strings.ToLower(result.Stderr)
	errorPatterns := []string{
		"no such file or directory",
		"command not found",
		"cannot execute",
		"permission denied",
	}

	for _, pattern := range errorPatterns {
		if strings.Contains(stderrLower, pattern) {
			return true
		}
	}

	return false
}

func (m *Module) ToStarDict(s *scriptrt.Session, l *slog.Logger) scriptrt.StarDict {
	dict := scriptrt.StarDict{}

	// Expose each binary as a direct function if SSH is available
	if m.ssh != nil {
		// Get all available binaries from the registry
		binaries := m.store.ListBinaries()
		for _, binaryName := range binaries {
			// Capture binaryName for closure
			name := binaryName
			dict[name] = scriptrt.MakeStarFn(
				fmt.Sprintf("Auto-detect platform, deploy %s binary if needed, and run it on a remote host.", name),
				[]scriptrt.Param{
					{Name: "node_id", Doc: "Target Datacenter Node ID."},
					{Name: "args", Doc: "List of arguments to pass to the binary.", Optional: true, Default: []string{}},
					{Name: "env", Doc: "Dictionary of environment variables.", Optional: true, Default: map[string]string{}},
				},
				[]scriptrt.Return{
					{Name: "result", Doc: "Dictionary with 'stdout', 'stderr', 'exit_code', and 'cache_hits' keys."},
				},
				func(thread *starlark.Thread, nodeID string, args []string, env map[string]string) (map[string]any, error) {
					ctx, ok := scriptrt.TemporalWorkflowContextFromThread(thread)
					if !ok {
						return nil, fmt.Errorf("workflow context not available")
					}

					// Get TLS for caching (may be nil if not available)
					tls, _ := scriptrt.GetThreadLocalStorage(thread)

					result, err := m.Run(ctx, RunArgs{
						NodeID:     nodeID,
						BinaryName: name,
						Args:       args,
						Env:        env,
						TLS:        tls,
					})
					if err != nil {
						return nil, err
					}

					return map[string]any{
						"stdout":    result.Stdout,
						"stderr":    result.Stderr,
						"exit_code": result.ExitCode,
						"cache_hits": map[string]any{
							"platform":  result.CacheHits.Platform,
							"binary":    result.CacheHits.Binary,
							"directory": result.CacheHits.Directory,
						},
					}, nil
				},
			)
		}
	}

	return dict
}
