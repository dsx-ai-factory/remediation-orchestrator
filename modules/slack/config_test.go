// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slack

import (
	"testing"
)

// CI-test: Keep transport selection from treating channel IDs as webhook URLs.
func TestIsWebhookURL(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  bool
	}{
		{name: "http", value: "http://example.com/webhook", want: true},
		{name: "https", value: "https://example.com/webhook", want: true},
		{name: "channel ID", value: "C0123456789", want: false},
		{name: "empty", value: "", want: false},
		{name: "other scheme", value: "ftp://example.com/webhook", want: false},
		{name: "embedded scheme", value: "channel-https://example.com", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isWebhookURL(tt.value); got != tt.want {
				t.Errorf("isWebhookURL(%q) = %v, want %v", tt.value, got, tt.want)
			}
		})
	}
}

func TestModuleConfig_Validate(t *testing.T) {
	tests := []struct {
		name    string
		config  ModuleConfig
		wantErr bool
	}{
		{
			name: "Valid config with default webhook",
			config: ModuleConfig{
				Default:  "http://valid_default_url",
				Channels: map[string]string{},
			},
			wantErr: false,
		},
		{
			name: "Valid config with channels",
			config: ModuleConfig{
				Default: "",
				Channels: map[string]string{
					"#alerts": "http://valid_url",
				},
			},
			wantErr: false,
		},
		{
			name: "Valid config with default and channels",
			config: ModuleConfig{
				Default: "http://valid_default_url",
				Channels: map[string]string{
					"#alerts":        "http://valid_url",
					"#notifications": "http://another_valid_url",
				},
			},
			wantErr: false,
		},
		{
			name: "Invalid config with empty default and no channels",
			config: ModuleConfig{
				Default:  "",
				Channels: map[string]string{},
			},
			wantErr: true,
		},
		{
			name: "Invalid default webhook URL format",
			config: ModuleConfig{
				Default:  "invalid-url",
				Channels: map[string]string{},
			},
			wantErr: true,
		},
		{
			name: "Invalid channel webhook URL format",
			config: ModuleConfig{
				Default: "",
				Channels: map[string]string{
					"#alerts": "invalid-url",
				},
			},
			wantErr: true,
		},
		{
			name: "Partially invalid channels",
			config: ModuleConfig{
				Default: "",
				Channels: map[string]string{
					"#alerts":        "http://valid_url",
					"#invalid":       "invalid-url",
					"#notifications": "http://another_valid_url",
				},
			},
			wantErr: true,
		},
		{
			name: "Empty webhook URL in channels",
			config: ModuleConfig{
				Default: "",
				Channels: map[string]string{
					"#alerts": "",
				},
			},
			wantErr: true,
		},
		{
			name: "Empty default and valid channels",
			config: ModuleConfig{
				Default: "",
				Channels: map[string]string{
					"#alerts": "http://valid_url",
				},
			},
			wantErr: false,
		},
		{
			name: "Valid default and empty channels map",
			config: ModuleConfig{
				Default:  "http://valid_default_url",
				Channels: map[string]string{},
			},
			wantErr: false,
		},
		{
			name: "Both default and channels are invalid",
			config: ModuleConfig{
				Default: "invalid-url",
				Channels: map[string]string{
					"#alerts": "invalid-url",
				},
			},
			wantErr: true,
		},
		{
			name: "Valid default and invalid channel URL",
			config: ModuleConfig{
				Default: "http://valid_default_url",
				Channels: map[string]string{
					"#alerts": "invalid-url",
				},
			},
			wantErr: true,
		},
		{
			name: "Default is valid, channels map is nil",
			config: ModuleConfig{
				Default:  "http://valid_default_url",
				Channels: nil,
			},
			wantErr: false,
		},
		{
			name: "Channels map is nil with no default",
			config: ModuleConfig{
				Default:  "",
				Channels: nil,
			},
			wantErr: true,
		},
		{
			name: "Channel name is empty",
			config: ModuleConfig{
				Default: "",
				Channels: map[string]string{
					"": "http://valid_url",
				},
			},
			wantErr: false, // Adjust if empty channel names are not acceptable
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Test %q failed: expected error %v, got error %v", tt.name, tt.wantErr, err)
			}
		})
	}
}
