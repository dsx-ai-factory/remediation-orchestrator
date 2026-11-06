// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func TestClusterConfig_IsFeatureEnabled(t *testing.T) {
	tests := []struct {
		name          string
		featureFlags  []string
		featureName   string
		expectedFound bool
	}{
		{
			name:          "feature is enabled",
			featureFlags:  []string{"feature1", "feature2", "feature3"},
			featureName:   "feature2",
			expectedFound: true,
		},
		{
			name:          "feature is not enabled",
			featureFlags:  []string{"feature1", "feature3"},
			featureName:   "feature2",
			expectedFound: false,
		},
		{
			name:          "empty feature flags",
			featureFlags:  []string{},
			featureName:   "feature1",
			expectedFound: false,
		},
		{
			name:          "nil feature flags",
			featureFlags:  nil,
			featureName:   "feature1",
			expectedFound: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := &ClusterConfig{
				FeatureFlags: tt.featureFlags,
			}
			result := config.IsFeatureEnabled(tt.featureName)
			if result != tt.expectedFound {
				t.Errorf("IsFeatureEnabled(%q) = %v, want %v", tt.featureName, result, tt.expectedFound)
			}
		})
	}
}

func TestClusterConfig_Attrs(t *testing.T) {
	config := &ClusterConfig{
		BmcRedfishUser:            "user1",
		BmcNetwork:                "network1",
		BmcRoute:                  "route1",
		ClusterID:                 "192.0.2.1",
		HardwareModel:             "model1",
		LogOutputBasePath:         "/path/to/logs",
		WfrunArtifactName:         "artifact1",
		WfrunArtifactVersion:      "version1",
		FeatureFlags:              []string{"feature1", "feature2"},
		SafeHostSlurmReservations: []string{},
		SafeHostSlurmStates:       []string{},
		SafeHostSlurmPartitions:   []string{},
		DcaHostSlurmReservations:  []string{},
		ControlHostnames:          []NodeHostname{},
		HealthImage:               &ImageConfig{},
		ScreenTestImage:           &ImageConfig{},
		NvssvtProfile:             "testprofile",
		NvssvtTests:               []string{"nccl", "fma"},
		DCGMRunLevel:              4,
	}

	attrs := config.Attrs()

	// Check that the return type is a scriptrt.StarDict
	if _, ok := interface{}(attrs).(scriptrt.StarDict); !ok {
		t.Errorf("Attrs() did not return a scriptrt.StarDict")
	}

	// Check that all expected keys are present
	expectedKeys := []string{
		"artifactory_user", "new_artifactory_user", "bmc_redfish_user", "bmc_network", "bmc_route", "hardware_model", "mellanox_visible_devices",
		"wfrun_artifact_name", "wfrun_artifact_version", "wfrun_output_path", "wfrun_image_download_timeout", "feature_flags",
		"safe_host_slurm_reservations", "safe_host_slurm_states",
		"safe_host_slurm_partitions", "dca_host_slurm_reservations",
		"control_hostnames",
		"health_image", "screen_test_image", "dcgm_image",
		// SNST test-specific images
		"snst_nccl_loopback_image", "snst_nccl_image", "snst_nemotron_image",
		"nvssvt_profile", "nvssvt_tests",
		"cluster_id", "provider_log_url", "log_output_base_path",
		"ist_tar", "fieldiag_src", "datacenter", "dcgm_eud_restrictions", "gpus_per_node", "healthcheck_script_path",
		// SNST migration configuration
		"snst_config_file",
		// Hobbits-based SNST (on scontrol)
		"scontrol_node_id", "sdl_test_duration_seconds", "hobbits_path", "snst_slurm_reservation", "hobbits_slurm_account",
		// DCGM validation configuration
		"dcgm_run_level",
		// Sleep duration configurations
		"bmc_recovery_wait", "bmc_operation_wait", "gpu_driver_unload_wait", "reboot_poll_interval", "reboot_poll_count", "eud_cleanup_wait",
		// Wfrun retry configuration
		"wfrun_retry_max_attempts", "wfrun_retry_initial_delay", "wfrun_retry_backoff_factor",
	}

	for _, key := range expectedKeys {
		if _, ok := attrs[key]; !ok {
			t.Errorf("Expected key %q not found in Attrs()", key)
		}
	}

	// Check exact number of keys
	if len(attrs) != len(expectedKeys) {
		t.Errorf("Expected %d attributes, got %d", len(expectedKeys), len(attrs))
		// Print actual keys for debugging
		for k := range attrs {
			t.Logf("Actual key: %s", k)
		}
	}
}

func TestClusterConfig_GetBmcRecoveryWait(t *testing.T) {
	tests := []struct {
		name         string
		config       *ClusterConfig
		expectedWait time.Duration
	}{
		{
			name:         "empty string defaults to 10 minutes",
			config:       &ClusterConfig{BmcRecoveryWait: ""},
			expectedWait: 10 * time.Minute,
		},
		{
			name:         "valid duration string",
			config:       &ClusterConfig{BmcRecoveryWait: "5m"},
			expectedWait: 5 * time.Minute,
		},
		{
			name:         "seconds duration",
			config:       &ClusterConfig{BmcRecoveryWait: "30s"},
			expectedWait: 30 * time.Second,
		},
		{
			name:         "hours duration",
			config:       &ClusterConfig{BmcRecoveryWait: "1h"},
			expectedWait: 1 * time.Hour,
		},
		{
			name:         "invalid duration falls back to default",
			config:       &ClusterConfig{BmcRecoveryWait: "invalid"},
			expectedWait: 10 * time.Minute,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.config.GetBmcRecoveryWait()
			if result != tt.expectedWait {
				t.Errorf("GetBmcRecoveryWait() = %v, want %v", result, tt.expectedWait)
			}
		})
	}
}

func TestClusterConfig_GetBmcOperationWait(t *testing.T) {
	tests := []struct {
		name         string
		config       *ClusterConfig
		expectedWait time.Duration
	}{
		{
			name:         "empty string defaults to 5 minutes",
			config:       &ClusterConfig{BmcOperationWait: ""},
			expectedWait: 5 * time.Minute,
		},
		{
			name:         "valid duration string",
			config:       &ClusterConfig{BmcOperationWait: "2m"},
			expectedWait: 2 * time.Minute,
		},
		{
			name:         "seconds duration",
			config:       &ClusterConfig{BmcOperationWait: "45s"},
			expectedWait: 45 * time.Second,
		},
		{
			name:         "invalid duration falls back to default",
			config:       &ClusterConfig{BmcOperationWait: "not-a-duration"},
			expectedWait: 5 * time.Minute,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.config.GetBmcOperationWait()
			if result != tt.expectedWait {
				t.Errorf("GetBmcOperationWait() = %v, want %v", result, tt.expectedWait)
			}
		})
	}
}

func TestClusterConfig_GetGpuDriverUnloadWait(t *testing.T) {
	tests := []struct {
		name         string
		config       *ClusterConfig
		expectedWait time.Duration
	}{
		{
			name:         "empty string defaults to 100ms",
			config:       &ClusterConfig{GpuDriverUnloadWait: ""},
			expectedWait: 100 * time.Millisecond,
		},
		{
			name:         "valid milliseconds duration",
			config:       &ClusterConfig{GpuDriverUnloadWait: "50ms"},
			expectedWait: 50 * time.Millisecond,
		},
		{
			name:         "seconds duration",
			config:       &ClusterConfig{GpuDriverUnloadWait: "2s"},
			expectedWait: 2 * time.Second,
		},
		{
			name:         "microseconds duration",
			config:       &ClusterConfig{GpuDriverUnloadWait: "500us"},
			expectedWait: 500 * time.Microsecond,
		},
		{
			name:         "invalid duration falls back to default",
			config:       &ClusterConfig{GpuDriverUnloadWait: "bad-duration"},
			expectedWait: 100 * time.Millisecond,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.config.GetGpuDriverUnloadWait()
			if result != tt.expectedWait {
				t.Errorf("GetGpuDriverUnloadWait() = %v, want %v", result, tt.expectedWait)
			}
		})
	}
}

func TestClusterConfig_GetRebootPollInterval(t *testing.T) {
	tests := []struct {
		name         string
		config       *ClusterConfig
		expectedWait time.Duration
	}{
		{
			name:         "empty string defaults to 1 minute",
			config:       &ClusterConfig{RebootPollInterval: ""},
			expectedWait: 1 * time.Minute,
		},
		{
			name:         "valid duration string",
			config:       &ClusterConfig{RebootPollInterval: "30s"},
			expectedWait: 30 * time.Second,
		},
		{
			name:         "minutes duration",
			config:       &ClusterConfig{RebootPollInterval: "2m"},
			expectedWait: 2 * time.Minute,
		},
		{
			name:         "milliseconds duration",
			config:       &ClusterConfig{RebootPollInterval: "500ms"},
			expectedWait: 500 * time.Millisecond,
		},
		{
			name:         "invalid duration falls back to default",
			config:       &ClusterConfig{RebootPollInterval: "invalid-format"},
			expectedWait: 1 * time.Minute,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.config.GetRebootPollInterval()
			if result != tt.expectedWait {
				t.Errorf("GetRebootPollInterval() = %v, want %v", result, tt.expectedWait)
			}
		})
	}
}

func TestClusterConfig_GetDCGMRunLevel(t *testing.T) {
	tests := []struct {
		name          string
		config        *ClusterConfig
		expectedLevel int
	}{
		{
			name: "custom run level",
			config: &ClusterConfig{
				DCGMRunLevel: 3,
			},
			expectedLevel: 3,
		},
		{
			name: "zero run level",
			config: &ClusterConfig{
				DCGMRunLevel: 0,
			},
			expectedLevel: 4, // Default value
		},
		{
			name: "negative run level",
			config: &ClusterConfig{
				DCGMRunLevel: -1,
			},
			expectedLevel: 4, // Default value
		},
		{
			name: "unset run level",
			config: &ClusterConfig{
				DCGMRunLevel: 0, // Zero value
			},
			expectedLevel: 4, // Default value
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.config.GetDCGMRunLevel()
			if result != tt.expectedLevel {
				t.Errorf("GetDCGMRunLevel() = %v, want %v", result, tt.expectedLevel)
			}
		})
	}
}

func TestImageConfig_GetFullImagePath(t *testing.T) {
	tests := []struct {
		name            string
		config          *ImageConfig
		expectedPath    string
		expectError     bool
		expectedErrText string
	}{
		{
			name: "valid config",
			config: &ImageConfig{
				Host: "registry.example.com",
				Org:  "org1",
				Team: "team1",
				Name: "image1",
				Tag:  "latest",
			},
			expectedPath: "registry.example.com/org1/team1/image1:latest",
			expectError:  false,
		},
		{
			name: "missing name",
			config: &ImageConfig{
				Host: "registry.example.com",
				Org:  "org1",
				Team: "team1",
				Name: "", // Empty name
				Tag:  "latest",
			},
			expectedPath:    "",
			expectError:     true,
			expectedErrText: "ImageConfig invalid: name is empty",
		},
		{
			name: "missing host",
			config: &ImageConfig{
				Host: "", // Empty host
				Org:  "org1",
				Team: "team1",
				Name: "image1",
				Tag:  "latest",
			},
			expectedPath:    "",
			expectError:     true,
			expectedErrText: "ImageConfig invalid: host is empty",
		},
		{
			name: "missing org",
			config: &ImageConfig{
				Host: "registry.example.com",
				Org:  "", // Empty org
				Team: "team1",
				Name: "image1",
				Tag:  "latest",
			},
			expectedPath:    "",
			expectError:     true,
			expectedErrText: "ImageConfig invalid: org is empty",
		},
		{
			name: "missing team",
			config: &ImageConfig{
				Host: "registry.example.com",
				Org:  "org1",
				Team: "", // Empty team
				Name: "image1",
				Tag:  "latest",
			},
			expectedPath:    "",
			expectError:     true,
			expectedErrText: "ImageConfig invalid: team is empty",
		},
		{
			name: "missing tag",
			config: &ImageConfig{
				Host: "registry.example.com",
				Org:  "org1",
				Team: "team1",
				Name: "image1",
				Tag:  "", // Empty tag
			},
			expectedPath:    "",
			expectError:     true,
			expectedErrText: "ImageConfig invalid: tag is empty",
		},
		{
			name:         "preserve supplied spelling",
			config:       &ImageConfig{Host: "registry.example.com:5000", Org: "org/sub", Team: "team", Name: "tool", Tag: " v1 "},
			expectedPath: "registry.example.com:5000/org/sub/team/tool: v1 ",
		},
		{name: "all fields missing", config: &ImageConfig{}, expectError: true, expectedErrText: "ImageConfig invalid: host is empty"},
		{name: "first missing org", config: &ImageConfig{Host: "registry.example.com"}, expectError: true, expectedErrText: "ImageConfig invalid: org is empty"},
		{name: "first missing team", config: &ImageConfig{Host: "registry.example.com", Org: "org"}, expectError: true, expectedErrText: "ImageConfig invalid: team is empty"},
		{name: "first missing name", config: &ImageConfig{Host: "registry.example.com", Org: "org", Team: "team"}, expectError: true, expectedErrText: "ImageConfig invalid: name is empty"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			actual, err := tt.config.GetFullImagePath()

			// Check error case
			if tt.expectError {
				if actual != "" {
					t.Errorf("GetFullImagePath() path on error = %q, want empty", actual)
				}
				if err == nil {
					t.Errorf("GetFullImagePath() expected error, got nil")
				} else if err.Error() != tt.expectedErrText {
					t.Errorf("GetFullImagePath() error = %v, want %v", err.Error(), tt.expectedErrText)
				}
				return
			}

			// Check success case
			if err != nil {
				t.Errorf("GetFullImagePath() unexpected error = %v", err)
				return
			}

			if actual != tt.expectedPath {
				t.Errorf("GetFullImagePath() = %v, want %v", actual, tt.expectedPath)
			}
		})
	}
}

func TestClusterConfig_NvssvtTests(t *testing.T) {
	tests := []struct {
		name           string
		config         *ClusterConfig
		expectedTests  []string
		expectedLength int
	}{
		{
			name: "single test specified",
			config: &ClusterConfig{
				NvssvtTests: []string{"nccl"},
			},
			expectedTests:  []string{"nccl"},
			expectedLength: 1,
		},
		{
			name: "multiple tests specified",
			config: &ClusterConfig{
				NvssvtTests: []string{"nccl", "fma", "dgemm"},
			},
			expectedTests:  []string{"nccl", "fma", "dgemm"},
			expectedLength: 3,
		},
		{
			name: "empty tests list",
			config: &ClusterConfig{
				NvssvtTests: []string{},
			},
			expectedTests:  []string{},
			expectedLength: 0,
		},
		{
			name: "nil tests list",
			config: &ClusterConfig{
				NvssvtTests: nil,
			},
			expectedTests:  nil,
			expectedLength: 0,
		},
		{
			name: "all available tests",
			config: &ClusterConfig{
				NvssvtTests: []string{"dgemm", "fma", "multichase", "stream", "l1l3", "cublas", "nccl", "nvbandwidth", "fio"},
			},
			expectedTests:  []string{"dgemm", "fma", "multichase", "stream", "l1l3", "cublas", "nccl", "nvbandwidth", "fio"},
			expectedLength: 9,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Test that the field is accessible
			if len(tt.config.NvssvtTests) != tt.expectedLength {
				t.Errorf("NvssvtTests length = %d, want %d", len(tt.config.NvssvtTests), tt.expectedLength)
			}

			// Test that the field contains the expected values
			if tt.expectedLength > 0 {
				for i, expectedTest := range tt.expectedTests {
					if i >= len(tt.config.NvssvtTests) {
						t.Errorf("Expected test at index %d, but NvssvtTests has only %d elements", i, len(tt.config.NvssvtTests))
						continue
					}
					if tt.config.NvssvtTests[i] != expectedTest {
						t.Errorf("NvssvtTests[%d] = %s, want %s", i, tt.config.NvssvtTests[i], expectedTest)
					}
				}
			}

			// Test that the field is exposed in Attrs()
			attrs := tt.config.Attrs()
			if nvssvtTestsAttr, ok := attrs["nvssvt_tests"]; !ok {
				t.Errorf("nvssvt_tests not found in Attrs()")
			} else {
				// Verify the attribute exists and has the correct value
				if nvssvtTestsAttr == nil {
					t.Errorf("nvssvt_tests attribute is nil")
				}
			}
		})
	}
}
