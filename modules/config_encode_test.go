// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package modules

import (
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

type testConfig struct {
	Name    string `toml:"name"`
	Count   int    `toml:"count"`
	Enabled bool   `toml:"enabled"`
}

func (c testConfig) Validate() error { return nil }

type nestedConfig struct {
	Host  string            `toml:"host"`
	Inner testInnerConfig   `toml:"inner"`
	Tags  map[string]string `toml:"tags"`
	Ports []testInnerConfig `toml:"ports"`
}

func (c nestedConfig) Validate() error { return nil }

type testInnerConfig struct {
	Port int `toml:"port"`
}

type emptyConfig struct{}

func (c emptyConfig) Validate() error { return nil }

func TestEncodeModuleConfigToTOML(t *testing.T) {
	tests := []struct {
		name         string
		config       ModuleConfig
		want         string
		wantContains []string
		wantErr      bool
	}{
		{
			name:   "simple struct",
			config: testConfig{Name: "foo", Count: 3, Enabled: true},
			want:   "name = \"foo\"\ncount = 3\nenabled = true",
		},
		{
			name:   "zero values included",
			config: testConfig{},
			want:   "name = \"\"\ncount = 0\nenabled = false",
		},
		{
			name:   "nested struct with map",
			config: nestedConfig{Host: "localhost", Inner: testInnerConfig{Port: 8080}, Tags: map[string]string{"env": "prod"}},
			wantContains: []string{
				"host = \"localhost\"",
				"port = 8080",
				`env = "prod"`,
			},
		},
		{
			name:    "nil config",
			config:  nil,
			wantErr: true,
		},
		{
			name:   "empty struct",
			config: emptyConfig{},
			want:   "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := EncodeModuleConfigToTOML(tt.config)
			if (err != nil) != tt.wantErr {
				t.Fatalf("EncodeModuleConfigToTOML() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if tt.want != "" && got != tt.want {
				t.Errorf("EncodeModuleConfigToTOML() =\n%s\nwant:\n%s", got, tt.want)
			}
			for _, substr := range tt.wantContains {
				if !strings.Contains(got, substr) {
					t.Errorf("EncodeModuleConfigToTOML() output missing %q, got:\n%s", substr, got)
				}
			}
		})
	}
}

func TestEncodeModuleConfigSectionToTOML(t *testing.T) {
	tests := []struct {
		name       string
		moduleName string
		config     ModuleConfig
		wantPrefix string
		wantErr    bool
	}{
		{
			name:       "adds section header",
			moduleName: "ssh",
			config:     testConfig{Name: "bar", Count: 1, Enabled: false},
			wantPrefix: "[modules.ssh]\n",
		},
		{
			name:       "different module name",
			moduleName: "slurm",
			config:     testConfig{Name: "x"},
			wantPrefix: "[modules.slurm]\n",
		},
		{
			name:       "nil config returns error",
			moduleName: "ssh",
			config:     nil,
			wantErr:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := EncodeModuleConfigSectionToTOML(tt.moduleName, tt.config)
			if (err != nil) != tt.wantErr {
				t.Fatalf("EncodeModuleConfigSectionToTOML() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if !strings.HasPrefix(got, tt.wantPrefix) {
				t.Errorf("EncodeModuleConfigSectionToTOML() should start with %q, got:\n%s", tt.wantPrefix, got)
			}

			body, err := EncodeModuleConfigToTOML(tt.config)
			if err != nil {
				t.Fatalf("EncodeModuleConfigToTOML() unexpected error: %v", err)
			}
			want := tt.wantPrefix + body
			if got != want {
				t.Errorf("EncodeModuleConfigSectionToTOML() =\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestEncodeModuleConfigSectionToTOMLSeparatesNestedTables(t *testing.T) {
	got, err := EncodeModuleConfigSectionToTOML("ssh", nestedConfig{
		Host:  "localhost",
		Inner: testInnerConfig{Port: 8080},
		Tags:  map[string]string{"env": "prod"},
		Ports: []testInnerConfig{{Port: 22}, {Port: 2222}},
	})
	if err != nil {
		t.Fatalf("EncodeModuleConfigSectionToTOML() unexpected error: %v", err)
	}
	// BurntSushi already separates arrays of tables, so they keep one empty line.
	want := "[modules.ssh]\nhost = \"localhost\"\n\n[modules.ssh.inner]\nport = 8080\n\n[modules.ssh.tags]\nenv = \"prod\"\n\n[[modules.ssh.ports]]\nport = 22\n\n[[modules.ssh.ports]]\nport = 2222"
	if got != want {
		t.Errorf("EncodeModuleConfigSectionToTOML() =\n%s\nwant:\n%s", got, want)
	}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	tests := []struct {
		name  string
		input testConfig
	}{
		{
			name:  "all fields populated",
			input: testConfig{Name: "roundtrip", Count: 42, Enabled: true},
		},
		{
			name:  "zero values",
			input: testConfig{},
		},
		{
			name:  "special characters in string",
			input: testConfig{Name: "hello \"world\"\nnewline", Count: -1, Enabled: false},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			encoded, err := EncodeModuleConfigToTOML(tt.input)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}

			var decoded testConfig
			if _, err := toml.Decode(encoded, &decoded); err != nil {
				t.Fatalf("decode: %v", err)
			}

			if decoded != tt.input {
				t.Errorf("round-trip mismatch:\n  got:  %+v\n  want: %+v", decoded, tt.input)
			}
		})
	}
}

func TestEncodeDecodeRoundTripNested(t *testing.T) {
	input := nestedConfig{
		Host:  "db.example.com",
		Inner: testInnerConfig{Port: 5432},
		Tags:  map[string]string{"env": "staging", "region": "us-east-1"},
	}

	encoded, err := EncodeModuleConfigToTOML(input)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}

	var decoded nestedConfig
	if _, err := toml.Decode(encoded, &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if decoded.Host != input.Host {
		t.Errorf("Host = %q, want %q", decoded.Host, input.Host)
	}
	if decoded.Inner != input.Inner {
		t.Errorf("Inner = %+v, want %+v", decoded.Inner, input.Inner)
	}
	if len(decoded.Tags) != len(input.Tags) {
		t.Fatalf("Tags length = %d, want %d", len(decoded.Tags), len(input.Tags))
	}
	for k, v := range input.Tags {
		if decoded.Tags[k] != v {
			t.Errorf("Tags[%q] = %q, want %q", k, decoded.Tags[k], v)
		}
	}
}

func TestEncodeDecodeSectionRoundTrip(t *testing.T) {
	input := testConfig{Name: "section-test", Count: 7, Enabled: true}
	moduleName := "mymod"

	encoded, err := EncodeModuleConfigSectionToTOML(moduleName, input)
	if err != nil {
		t.Fatalf("encode section: %v", err)
	}

	var wrapper struct {
		Modules map[string]testConfig `toml:"modules"`
	}
	if _, err := toml.Decode(encoded, &wrapper); err != nil {
		t.Fatalf("decode section: %v", err)
	}

	decoded, ok := wrapper.Modules[moduleName]
	if !ok {
		t.Fatalf("module %q not found in decoded output, keys: %v", moduleName, keysOf(wrapper.Modules))
	}
	if decoded != input {
		t.Errorf("section round-trip mismatch:\n  got:  %+v\n  want: %+v", decoded, input)
	}
}

func keysOf[K comparable, V any](m map[K]V) []K {
	keys := make([]K, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

func TestAsEncodableRoundTrip(t *testing.T) {
	input := testConfig{Name: "encodable-rt", Count: 99, Enabled: true}
	enc := AsEncodable(input)

	encoded, err := enc.EncodeTOML()
	if err != nil {
		t.Fatalf("EncodeTOML: %v", err)
	}

	var decoded testConfig
	if _, err := toml.Decode(encoded, &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if decoded != input {
		t.Errorf("AsEncodable round-trip mismatch:\n  got:  %+v\n  want: %+v", decoded, input)
	}
}

func TestAsEncodable(t *testing.T) {
	cfg := testConfig{Name: "test", Count: 5, Enabled: true}
	enc := AsEncodable(cfg)

	if err := enc.Validate(); err != nil {
		t.Fatalf("AsEncodable().Validate() unexpected error: %v", err)
	}

	got, err := enc.EncodeTOML()
	if err != nil {
		t.Fatalf("AsEncodable().EncodeTOML() unexpected error: %v", err)
	}

	direct, err := EncodeModuleConfigToTOML(cfg)
	if err != nil {
		t.Fatalf("EncodeModuleConfigToTOML() unexpected error: %v", err)
	}

	if got != direct {
		t.Errorf("AsEncodable().EncodeTOML() = %q, want %q (same as EncodeModuleConfigToTOML)", got, direct)
	}
}
