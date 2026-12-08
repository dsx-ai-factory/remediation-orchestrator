// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

const (
	FeatureFlagWfrunSkipSSHMount = "wfrun_skip_ssh_mount"
	FeatureFlagHealthcheck       = "healthcheck"
	FeatureFlagNvssvt            = "nvssvt"
	FeatureFlagEud               = "eud"
	FeatureFlagFieldDiags        = "field_diags"
	// SNST feature flags
	FeatureFlagSnstEnabled      = "snst_enabled"
	FeatureFlagSnstNcclLoopback = "snst_nccl_loopback"
	FeatureFlagSnstNccl         = "snst_nccl"
	FeatureFlagSnstNemotron     = "snst_nemotron"
	FeatureFlagSnstSdl          = "snst_sdl"
	FeatureFlagSnstLlmbPytorch  = "snst_llmb_pytorch"
	FeatureFlagSnstLlmbNemotron = "snst_llmb_nemotron"
	FeatureFlagSnstLlmbGrok     = "snst_llmb_grok"
)

// ImageConfig represents the configuration for a test container image.
type ImageConfig struct {
	Host string
	Org  string
	Team string
	Name string
	Tag  string
}

// Attrs returns the attributes of the ImageConfig struct for Starlark.
func (c *ImageConfig) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"host": scriptrt.MakeStarValue("The container registry host.", c.Host),
		"org":  scriptrt.MakeStarValue("The organization in the container registry.", c.Org),
		"team": scriptrt.MakeStarValue("The team in the container registry.", c.Team),
		"name": scriptrt.MakeStarValue("The name of the container image.", c.Name),
		"tag":  scriptrt.MakeStarValue("The tag of the container image.", c.Tag),
	}
}

// GetFullImagePath returns the full image path including registry, org, team, name and tag.
// Returns an error if any required field is empty.
func (c *ImageConfig) GetFullImagePath() (string, error) {
	if c.Host == "" {
		return "", fmt.Errorf("ImageConfig invalid: host is empty")
	}
	if c.Org == "" {
		return "", fmt.Errorf("ImageConfig invalid: org is empty")
	}
	if c.Team == "" {
		return "", fmt.Errorf("ImageConfig invalid: team is empty")
	}
	if c.Name == "" {
		return "", fmt.Errorf("ImageConfig invalid: name is empty")
	}
	if c.Tag == "" {
		return "", fmt.Errorf("ImageConfig invalid: tag is empty")
	}

	return fmt.Sprintf("%s/%s/%s/%s:%s", c.Host, c.Org, c.Team, c.Name, c.Tag), nil
}

type ClusterConfig struct {
	ArtifactoryUser    string
	NewArtifactoryUser string
	BmcRedfishUser     string
	BmcNetwork         string
	BmcRoute           string
	ClusterID          string
	// DCGM EUD test restrictions for cloud/virtualized environments.
	// Leave empty for bare metal environments to run all EUD tests.
	DCGMEUDRestrictions       string
	Datacenter                string
	HardwareModel             string
	MellanoxVisibleDevices    string
	WfrunArtifactName         string
	WfrunArtifactVersion      string
	WfrunOutputPath           string
	WfrunImageDownloadTimeout string
	FeatureFlags              []string
	ProviderLogURL            string
	LogOutputBasePath         string
	IstTar                    string
	FieldiagSrc               string
	NodeIDCommand             string
	// HealthCheckScriptPath is the path to the healthcheck.py script on the node.
	// Empty uses the configured module default.
	HealthCheckScriptPath string
	GPUsPerNode           string

	// Sleep duration configurations for testing and operational control
	// All values are Go-style duration strings (e.g., "5m", "30s", "1h")
	BmcRecoveryWait     string // Time to wait after BMC reset for devices to come online (default: "10m")
	BmcOperationWait    string // Time to wait between BMC operations like power off/on (default: "5m")
	GpuDriverUnloadWait string // Time to wait between GPU driver unload attempts (default: "100ms")
	RebootPollInterval  string // Time to wait between reboot polling attempts (default: "1m")
	RebootPollCount     int    // Count that bounds reboot polling; 0 or less selects the effective default (see GetRebootPollCount)
	EudCleanupWait      string // Duration to wait after EUD test for cleanup (e.g., "120s", "2m"); set to "0s" to disable (default: "120s")

	// DEPRECATED: SafeHostSlurm* represents the conditions for a safe host. A host is
	// considered safe if:
	//   - the host's reservations list contains at least one of the
	//     reservations in SafeHostSlurmReservations, and
	//   - the host's state list contains at least one of the states in
	//     SafeHostSlurmStates, and
	//   - the host's partition list contains at least one of the partitions in
	//     SafeHostSlurmPartitions
	//
	// Each of the above 3 filters are applied only if they are defined. If none
	// of the filters are defined in the config, then every host is considered
	// safe.
	SafeHostSlurmReservations []string
	SafeHostSlurmStates       []string
	SafeHostSlurmPartitions   []string

	// DEPRECATED: DcaHostSlurm* represents the conditions for a DCA host. A host is
	// reserved for testing by the DCA team if:
	//   - the host's reservation list contains at least one of the reservations
	//     in DcaHostSlurmReservations
	//
	// If no filters are defined, then none of the hosts are considered to be
	// reserved for DCA.
	DcaHostSlurmReservations []string

	// ControlHostnames represents the control hosts. The ClusterConfig's BmcRoute
	// value will be used to verify that a control host is "working".
	//
	// If none are defined, then it means that the specific datacenter does not
	// have a control host.
	ControlHostnames []NodeHostname

	// Image configurations
	HealthImage     *ImageConfig
	ScreenTestImage *ImageConfig
	DcgmImage       *ImageConfig

	// SNST test-specific images (optional - fall back to ScreenTestImage if not set)
	SnstNcclLoopbackImage *ImageConfig
	SnstNcclImage         *ImageConfig
	SnstNemotronImage     *ImageConfig

	// NVSSVT test configuration
	NvssvtProfile string
	NvssvtTests   []string // List of NVSSVT tests to run (e.g., ["nccl", "fma"]). If empty, runs all tests.

	// SNST migration: Configuration file for SNST tests
	SnstConfigFile string

	// DCGM validation configuration
	DCGMRunLevel int

	// ScontrolNodeID is the datacenter node ID of the scontrol node for hobbits-based SNST tests (optional).
	ScontrolNodeID string
	// SdlTestDurationSeconds is the SDL test duration in seconds (0 = use default 900).
	SdlTestDurationSeconds int
	// HobbitsPath is the path to the hobbits repo on the scontrol node (e.g. Lustre path or local dev path). Required when a hobbits-based SNST feature flag is enabled.
	HobbitsPath string
	// SnstSlurmReservation is the Slurm reservation name passed as --slurm-reservation to hobbits SNST tests (optional).
	SnstSlurmReservation string
	// HobbitsSlurmAccount is the Slurm account passed as --slurm-account to hobbits SNST tests (optional).
	// Clusters that reject jobs without an explicit account need it set; empty leaves the account to hobbits.
	HobbitsSlurmAccount string

	// Configures how Remediation Orchestrator retries wfrun execution when the test reports a retryable infra error
	WfrunRetryMaxAttempts   int     // Maximum number of retry attempts (default: 3)
	WfrunRetryInitialDelay  string  // Initial delay between retries as duration string (default: "15m")
	WfrunRetryBackoffFactor float64 // Backoff multiplier for exponential delay (default: 2.0)
}

func (c *ClusterConfig) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"artifactory_user":             scriptrt.MakeStarValue("The legacy Artifactory user.", c.ArtifactoryUser),
		"new_artifactory_user":         scriptrt.MakeStarValue("The current Artifactory user.", c.NewArtifactoryUser),
		"bmc_redfish_user":             scriptrt.MakeStarValue("The BMC Redfish user.", c.BmcRedfishUser),
		"bmc_network":                  scriptrt.MakeStarValue("The BMC network.", c.BmcNetwork),
		"bmc_route":                    scriptrt.MakeStarValue("The BMC route.", c.BmcRoute),
		"cluster_id":                   scriptrt.MakeStarValue("The cluster ID.", c.ClusterID),
		"dcgm_eud_restrictions":        scriptrt.MakeStarValue("DCGM EUD test restrictions for cloud/virtualized environments. Example: 'run_tests=compute,high_vf,memory,misc'.", c.DCGMEUDRestrictions),
		"datacenter":                   scriptrt.MakeStarValue("The datacenter name.", c.Datacenter),
		"hardware_model":               scriptrt.MakeStarValue("The hardware model.", c.HardwareModel),
		"mellanox_visible_devices":     scriptrt.MakeStarValue("The Mellanox visible devices.", c.MellanoxVisibleDevices),
		"nvssvt_profile":               scriptrt.MakeStarValue("NVSSVT profile.", c.NvssvtProfile),
		"wfrun_artifact_name":          scriptrt.MakeStarValue("The wfrun artifact name.", c.WfrunArtifactName),
		"wfrun_artifact_version":       scriptrt.MakeStarValue("The wfrun artifact version.", c.WfrunArtifactVersion),
		"wfrun_output_path":            scriptrt.MakeStarValue("The wfrun output path.", c.WfrunOutputPath),
		"wfrun_image_download_timeout": scriptrt.MakeStarValue("The wfrun image download timeout.", c.WfrunImageDownloadTimeout),
		"feature_flags":                scriptrt.MakeStarValue("List of enabled feature flags.", c.FeatureFlags),
		"provider_log_url":             scriptrt.MakeStarValue("The provider log URL.", c.ProviderLogURL),
		"log_output_base_path":         scriptrt.MakeStarValue("The base file path for log output.", c.LogOutputBasePath),
		"ist_tar":                      scriptrt.MakeStarValue("The IST tarball name.", c.IstTar),
		"fieldiag_src":                 scriptrt.MakeStarValue("The fieldiag source path.", c.FieldiagSrc),
		"gpus_per_node":                scriptrt.MakeStarValue("The number of GPUs per node.", c.GPUsPerNode),
		"healthcheck_script_path":      scriptrt.MakeStarValue("Path to healthcheck.py on the node; empty uses the configured module default.", c.HealthCheckScriptPath),

		// Sleep duration configurations
		"bmc_recovery_wait":      scriptrt.MakeStarValue("Time to wait after BMC reset for devices to come online (e.g., '10m').", c.BmcRecoveryWait),
		"bmc_operation_wait":     scriptrt.MakeStarValue("Time to wait between BMC operations like power off/on (e.g., '5m').", c.BmcOperationWait),
		"gpu_driver_unload_wait": scriptrt.MakeStarValue("Time to wait between GPU driver unload attempts (e.g., '100ms').", c.GpuDriverUnloadWait),
		"reboot_poll_interval":   scriptrt.MakeStarValue("Time to wait between reboot polling attempts (e.g., '1m').", c.RebootPollInterval),
		"reboot_poll_count":      scriptrt.MakeStarValue("Configured count that bounds reboot polling (default: 0). A value of 0 or less uses 15, or 60 if the workflow had already polled for a reboot with a value of 0 or less before the default changed. Current workflows multiply the effective count by reboot_poll_interval to set the polling timeout, so the number of attempts depends on how long each probe takes. Legacy workflows use the count as the maximum number of attempts.", c.RebootPollCount),
		"eud_cleanup_wait":       scriptrt.MakeStarValue("Wait duration after EUD test completion to allow cleanup and GPU stabilization.", c.EudCleanupWait),

		// Host selections
		"control_hostnames": scriptrt.MakeStarValue("The control hostnames", c.ControlHostnames),
		// DEPRECATED: SafeHostSlurm* and DcaHostSlurm* are deprecated and will be removed in a future release.
		"safe_host_slurm_reservations": scriptrt.MakeStarValue("DEPRECATED: The SLURM reservations a safe host can be in.", c.SafeHostSlurmReservations),
		"safe_host_slurm_states":       scriptrt.MakeStarValue("DEPRECATED: The SLURM states a safe host can be in.", c.SafeHostSlurmStates),
		"safe_host_slurm_partitions":   scriptrt.MakeStarValue("DEPRECATED: The SLURM partitions a safe host can be in.", c.SafeHostSlurmPartitions),
		"dca_host_slurm_reservations":  scriptrt.MakeStarValue("DEPRECATED: The SLURM reservations a DCA host can be in.", c.DcaHostSlurmReservations),

		// Image configurations
		"health_image":      scriptrt.MakeStarValue("Health check image configuration.", c.HealthImage),
		"screen_test_image": scriptrt.MakeStarValue("Screen test image configuration.", c.ScreenTestImage),
		"dcgm_image":        scriptrt.MakeStarValue("Legacy DCGM validation image configuration retained for workflow replay.", c.DcgmImage),

		// SNST test-specific images
		"snst_nccl_loopback_image": scriptrt.MakeStarValue("SNST NCCL loopback test image configuration (overrides screen_test_image).", c.SnstNcclLoopbackImage),
		"snst_nccl_image":          scriptrt.MakeStarValue("SNST NCCL test image configuration (overrides screen_test_image).", c.SnstNcclImage),
		"snst_nemotron_image":      scriptrt.MakeStarValue("SNST Nemotron test image configuration (overrides screen_test_image).", c.SnstNemotronImage),

		// NVSSVT test configuration
		"nvssvt_tests": scriptrt.MakeStarValue("List of NVSSVT tests to run (e.g., ['nccl', 'fma']). If empty, runs all tests.", c.NvssvtTests),

		// SNST migration: Configuration file for SNST tests
		"snst_config_file": scriptrt.MakeStarValue("The SNST configuration file.", c.SnstConfigFile),

		// DCGM validation configuration
		"dcgm_run_level": scriptrt.MakeStarValue("The DCGM validation run level (default: 4).", c.DCGMRunLevel),

		// Hobbits-based SNST tests (run on scontrol node when a hobbits SNST feature flag is in feature_flags)
		"scontrol_node_id":          scriptrt.MakeStarValue("Datacenter node ID of the scontrol node for hobbits-based SNST tests (required when a hobbits SNST feature flag is in feature_flags).", c.ScontrolNodeID),
		"sdl_test_duration_seconds": scriptrt.MakeStarValue("SDL test duration in seconds (0 = use default 60).", c.SdlTestDurationSeconds),
		"hobbits_path":              scriptrt.MakeStarValue("Path to hobbits repo on scontrol node (required when a hobbits SNST feature flag is in feature_flags).", c.HobbitsPath),
		"snst_slurm_reservation":    scriptrt.MakeStarValue("Slurm reservation for hobbits SNST tests (passed as --slurm-reservation).", c.SnstSlurmReservation),
		"hobbits_slurm_account":     scriptrt.MakeStarValue("Slurm account for hobbits SNST tests (passed as --slurm-account when set).", c.HobbitsSlurmAccount),

		// Wfrun retry configuration
		"wfrun_retry_max_attempts":   scriptrt.MakeStarValue("Maximum number of retry attempts for infra errors (default: 3).", c.WfrunRetryMaxAttempts),
		"wfrun_retry_initial_delay":  scriptrt.MakeStarValue("Initial delay between retries as duration string e.g. '15m', '30s' (default: '15m').", c.WfrunRetryInitialDelay),
		"wfrun_retry_backoff_factor": scriptrt.MakeStarValue("Backoff multiplier for exponential delay (default: 2.0).", c.WfrunRetryBackoffFactor),
	}
}

// GetWfrunImageDownloadTimeout returns the WFRUN image download timeout, with a default of 10 minutes
func (c *ClusterConfig) GetWfrunImageDownloadTimeout() time.Duration {
	if c.WfrunImageDownloadTimeout == "" {
		// wfrun defaults to 10 minutes; this just makes it explicit
		return 10 * time.Minute
	}
	if duration, err := time.ParseDuration(c.WfrunImageDownloadTimeout); err == nil {
		return duration
	}
	return 10 * time.Minute
}

// GetBmcRecoveryWait returns the BMC recovery wait duration, with a default of 10 minutes
func (c *ClusterConfig) GetBmcRecoveryWait() time.Duration {
	if c.BmcRecoveryWait == "" {
		return 10 * time.Minute
	}
	if duration, err := time.ParseDuration(c.BmcRecoveryWait); err == nil {
		return duration
	}
	return 10 * time.Minute
}

// GetBmcOperationWait returns the BMC operation wait duration, with a default of 5 minutes
func (c *ClusterConfig) GetBmcOperationWait() time.Duration {
	if c.BmcOperationWait == "" {
		return 5 * time.Minute
	}
	if duration, err := time.ParseDuration(c.BmcOperationWait); err == nil {
		return duration
	}
	return 5 * time.Minute
}

// GetGpuDriverUnloadWait returns the GPU driver unload wait duration, with a default of 100ms
func (c *ClusterConfig) GetGpuDriverUnloadWait() time.Duration {
	if c.GpuDriverUnloadWait == "" {
		return 100 * time.Millisecond
	}
	if duration, err := time.ParseDuration(c.GpuDriverUnloadWait); err == nil {
		return duration
	}
	return 100 * time.Millisecond
}

// GetRebootPollInterval returns the reboot poll interval duration, with a default of 1 minute
func (c *ClusterConfig) GetRebootPollInterval() time.Duration {
	if c.RebootPollInterval == "" {
		return 1 * time.Minute
	}
	if duration, err := time.ParseDuration(c.RebootPollInterval); err == nil {
		return duration
	}
	return 1 * time.Minute
}

// GetEudCleanupWait returns the EUD cleanup wait duration with a default of 120 seconds.
// This delay ensures wfrun cleanup operations and GPU state stabilization complete
// before subsequent tests begin, preventing race conditions in tests that verify idle state.
func (c *ClusterConfig) GetEudCleanupWait() time.Duration {
	if c.EudCleanupWait == "" {
		return 120 * time.Second
	}
	if duration, err := time.ParseDuration(c.EudCleanupWait); err == nil {
		return duration
	}
	return 120 * time.Second
}

// GetRebootPollCount returns the count that bounds reboot polling. Current
// workflows multiply it by the poll interval to set the polling timeout (see
// GetRebootMaxDuration); legacy workflows use it as the maximum number of attempts.
// A positive configured value is returned as is. Otherwise the effective
// default is 15, or 60 for a run whose history passed the nonpositive branch
// of this call before the shorten_reboot_poll_count version marker existed.
// A call with a positive value returns before the marker is read, so a run
// that only polled with positive values before the change, or that first
// reaches the nonpositive branch afterwards, records the marker and gets 15.
func (c *ClusterConfig) GetRebootPollCount(ctx workflow.Context) int {
	// If a positive value is set, return it regardless of ctx
	if c.RebootPollCount > 0 {
		return c.RebootPollCount
	}

	wfVersion := workflow.GetVersion(ctx, "shorten_reboot_poll_count", workflow.DefaultVersion, 1)
	if wfVersion == workflow.DefaultVersion {
		return 60
	} else {
		return 15
	}
}

// GetRebootMaxDuration returns the maximum duration to wait for a reboot.
func (c *ClusterConfig) GetRebootMaxDuration(ctx workflow.Context) time.Duration {
	pollCount := c.GetRebootPollCount(ctx)
	pollInterval := c.GetRebootPollInterval()
	return time.Duration(pollCount) * pollInterval
}

// IsFeatureEnabled checks if a feature flag is enabled
func (c *ClusterConfig) IsFeatureEnabled(featureName string) bool {
	for _, flag := range c.FeatureFlags {
		if flag == featureName {
			return true
		}
	}
	return false
}

// GetDCGMRunLevel returns the DCGM validation run level, with a default of 4
func (c *ClusterConfig) GetDCGMRunLevel() int {
	if c.DCGMRunLevel <= 0 {
		return 4
	}
	return c.DCGMRunLevel
}

func (c *ClusterConfig) GetWfrunRetryMaxAttempts() int {
	if c.WfrunRetryMaxAttempts <= 0 {
		return 3
	}
	return c.WfrunRetryMaxAttempts
}

func (c *ClusterConfig) GetWfrunRetryInitialDelay() time.Duration {
	if c.WfrunRetryInitialDelay == "" {
		return 15 * time.Minute
	}
	if duration, err := time.ParseDuration(c.WfrunRetryInitialDelay); err == nil {
		return duration
	}
	return 15 * time.Minute
}

func (c *ClusterConfig) GetWfrunRetryBackoffFactor() float64 {
	if c.WfrunRetryBackoffFactor <= 0 {
		return 2.0
	}
	return c.WfrunRetryBackoffFactor
}
