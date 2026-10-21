// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptprepare

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const registrySource = `TEMPLATE_NAMES = ["value", "other"]
VARIANTS_DEFAULT = ["plain"]
TEMPLATE_VARIANTS = {"value": ["plain", "source", "defaults", "both"]}
VARIANT_SCRIPT_DIRS = {
    "plain": "deployments/example/tenants/plain/scripts",
    "source": "deployments/example/tenants/source/scripts",
    "defaults": "deployments/example/tenants/defaults/scripts",
    "both": "deployments/example/tenants/both/scripts",
}
`

// fixture covers each selection: base sources with an override, a variant
// template, a variant default, both, and a template without configs.
func fixture() map[string]string {
	files := map[string]string{
		"maestro-repository.yaml":                                    "schema_version: 1\n",
		"template_registry.bzl":                                      registrySource,
		"_shared/shared_value.star":                                  "SHARED = 1\n",
		"_templates/value.template.star":                             "def value():\n    return NAME\n",
		"_templates/value-source.template.star":                      "def value():\n    return KEEP, NAME, \"source\"\n",
		"_templates/value-both.template.star":                        "def value():\n    return NAME, \"both\"\n",
		"_templates/other.template.star":                             "def other():\n    return 1\n",
		"_configs/value-default.config.star":                         "KEEP = \"base\"\nNAME = [\n    \"base\",\n]\n",
		"_configs/value-plain.config.star":                           "NAME = \"override\"\n",
		"_configs/value-defaults-default.config.star":                "NAME = \"scoped default\"\n",
		"_configs/value-both-default.config.star":                    "NAME = \"both default\"\n",
		"deployments/example/tenants/plain/scripts/handwritten.star": "def handwritten():\n    return 1\n",
		"deployments/example/deployment.yaml":                        "schema_version: 1\n",
	}
	for _, tenant := range []string{"plain", "source", "defaults", "both"} {
		files["deployments/example/tenants/"+tenant+"/maestro.yaml"] = "schema_version: 1\n"
	}
	return files
}

func writeRepository(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func readTree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := os.ReadFile(path)
		relative, _ := filepath.Rel(root, path)
		files[filepath.ToSlash(relative)] = string(content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestFilterDefaults(t *testing.T) {
	tests := []struct{ name, override, defaults, want string }{
		{
			name:     "override removes whole multiline defaults",
			override: "OVERRIDE_STR = \"from_variant\"\nOVERRIDE_LIST = [\"v1\"]\nOVERRIDE_DICT = {\"k\": \"v\"}\n",
			defaults: "KEEP = \"a\"\nOVERRIDE_STR = \"a\" + \\\n    \"b\"\nOVERRIDE_LIST = [\n    \"x\",\n]\nOVERRIDE_DICT = {\n    \"k1\": \"v1\",\n}\nALSO_KEEP = 4\n",
			want:     "KEEP = \"a\"\nALSO_KEEP = 4\n",
		},
		{name: "empty override keeps defaults", defaults: "DEFAULT_VALUE = 1\n", want: "DEFAULT_VALUE = 1\n"},
		{name: "empty defaults", override: "OVERRIDE_VALUE = 2\n"},
		{name: "final newline added", defaults: "A = 1\n\nB = 2", want: "A = 1\n\nB = 2\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := string(filterDefaults([]byte(test.override), []byte(test.defaults))); got != test.want {
				t.Fatalf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestRender(t *testing.T) {
	outputs, err := render(t.Context(), writeRepository(t, fixture()), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, output := range outputs {
		got[output.path] = string(output.content)
	}
	want := map[string]string{
		"deployments/example/tenants/plain/scripts/value.star":    "KEEP = \"base\"\nNAME = \"override\"\ndef value():\n    return NAME\n",
		"deployments/example/tenants/source/scripts/value.star":   "KEEP = \"base\"\nNAME = [\n    \"base\",\n]\ndef value():\n    return KEEP, NAME, \"source\"\n",
		"deployments/example/tenants/defaults/scripts/value.star": "NAME = \"scoped default\"\ndef value():\n    return NAME\n",
		"deployments/example/tenants/both/scripts/value.star":     "NAME = \"both default\"\ndef value():\n    return NAME, \"both\"\n",
		"deployments/example/tenants/plain/scripts/other.star":    "def other():\n    return 1\n",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestRenderSettings(t *testing.T) {
	root := writeRepository(t, fixture())
	tenants := map[string]bool{}
	for _, tenant := range []string{"plain", "source", "defaults", "both"} {
		tenants["deployments/example/tenants/"+tenant] = true
	}
	outputs, err := render(t.Context(), root, tenants, map[string][]byte{"value": []byte("NAME = \"test\"")})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, output := range outputs {
		got[output.path] = string(output.content)
	}
	want := map[string]string{
		"deployments/example/tenants/plain/scripts/value.star":    "KEEP = \"base\"\nNAME = \"test\"\ndef value():\n    return NAME\n",
		"deployments/example/tenants/source/scripts/value.star":   "KEEP = \"base\"\nNAME = \"test\"\ndef value():\n    return KEEP, NAME, \"source\"\n",
		"deployments/example/tenants/defaults/scripts/value.star": "NAME = \"test\"\ndef value():\n    return NAME\n",
		"deployments/example/tenants/both/scripts/value.star":     "NAME = \"test\"\ndef value():\n    return NAME, \"both\"\n",
		"deployments/example/tenants/plain/scripts/other.star":    "def other():\n    return 1\n",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	// Assignment-like lines inside multiline values, even unindented ones,
	// neither end a skipped value nor count as settings.
	files := fixture()
	files["_configs/value-default.config.star"] = "LIST = [\n    dict(\n        name = \"base\",\n    ),\n]\nDOC = \"\"\"\nKEEP = \"doc\"\n\"\"\"\nKEEP = \"base\"\nNAME = \"base\"\n"
	multiline := writeRepository(t, files)
	outputs, err = render(t.Context(), multiline, tenants, map[string][]byte{"value": []byte("LIST = []\nDOC = \"\"\nNAME = dict(\nKEEP = 1,\n)\n")})
	if err != nil {
		t.Fatal(err)
	}
	got = map[string]string{}
	for _, output := range outputs {
		got[output.path] = string(output.content)
	}
	if want := "KEEP = \"base\"\nLIST = []\nDOC = \"\"\nNAME = dict(\nKEEP = 1,\n)\ndef value():\n    return NAME\n"; got["deployments/example/tenants/plain/scripts/value.star"] != want {
		t.Fatalf("got %q\nwant %q", got["deployments/example/tenants/plain/scripts/value.star"], want)
	}
	// Settings leave unselected variants as prepare renders them. In a selected
	// variant, a config line that reads a set name now runs before the setting.
	derivedFiles := fixture()
	derivedFiles["_configs/value-plain.config.star"] = "BASE_PATH = \"/plain\"\nNAME = \"override\"\n"
	derivedFiles["_configs/value-both-default.config.star"] = "BASE_PATH = \"/both\"\nFULL_PATH = BASE_PATH + \"/x\"\nNAME = \"both default\"\n"
	derived := writeRepository(t, derivedFiles)
	setting := map[string][]byte{"value": []byte("BASE_PATH = \"/test\"\n")}
	outputs, err = render(t.Context(), derived, map[string]bool{"deployments/example/tenants/plain": true}, setting)
	if err != nil {
		t.Fatal(err)
	}
	got = map[string]string{}
	for _, output := range outputs {
		got[output.path] = string(output.content)
	}
	if want := derivedFiles["_configs/value-both-default.config.star"] + "def value():\n    return NAME, \"both\"\n"; got["deployments/example/tenants/both/scripts/value.star"] != want {
		t.Fatalf("got %q\nwant %q", got["deployments/example/tenants/both/scripts/value.star"], want)
	}
	if _, err = render(t.Context(), derived, map[string]bool{"deployments/example/tenants/both": true}, setting); err == nil || !strings.Contains(err.Error(), `undefined variable "BASE_PATH"`) {
		t.Fatalf("got %v, want a derived config line to fail before the setting", err)
	}
	if _, err = render(t.Context(), multiline, tenants, map[string][]byte{"value": []byte("name = 1\n")}); err == nil || !strings.Contains(err.Error(), "template value has no setting name") {
		t.Fatalf("got %v, want an unknown setting", err)
	}
	delete(files, "template_registry.bzl")
	if _, err = render(t.Context(), writeRepository(t, files), tenants, map[string][]byte{"value": []byte("NAME = 1\n")}); err == nil || !strings.Contains(err.Error(), "template settings need template_registry.bzl") {
		t.Fatalf("got %v, want settings rejected without a registry", err)
	}
	for want, settings := range map[string]map[string][]byte{
		`settings for unknown template "missing"`: {"missing": []byte("NAME = 1\n")},
		"template value has no setting OTHER":     {"value": []byte("OTHER = 1\n")},
	} {
		if _, err := render(t.Context(), root, tenants, settings); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("got %v, want %q", err, want)
		}
	}
	// Only the plain and source configs assign KEEP, so it is no setting for both.
	if _, err := render(t.Context(), root, map[string]bool{"deployments/example/tenants/both": true}, map[string][]byte{"value": []byte("KEEP = 1\n")}); err == nil || !strings.Contains(err.Error(), "template value has no setting KEEP") {
		t.Fatalf("got %v, want a setting of an unselected variant rejected", err)
	}
}

func TestRenderRejectsInvalidSources(t *testing.T) {
	tests := []struct {
		name, before, after string
		files               map[string]string
		want                string
	}{
		{name: "unknown template", before: `{"value":`, after: `{"unknown": [], "value":`, want: "unknown template in TEMPLATE_VARIANTS: unknown"},
		{name: "unknown variant", before: `VARIANTS_DEFAULT = ["plain"]`, after: `VARIANTS_DEFAULT = ["unknown"]`, want: "missing explicit destination for variant: unknown"},
		{name: "missing manifest", files: map[string]string{"deployments/example/tenants/both/maestro.yaml": ""}, want: "missing tenant manifest: deployments/example/tenants/both/maestro.yaml"},
		{name: "duplicate output", before: `VARIANTS_DEFAULT = ["plain"]`, after: `VARIANTS_DEFAULT = ["plain", "plain"]`, want: "script output collision: deployments/example/tenants/plain/scripts/other.star"},
		{name: "handwritten collision", files: map[string]string{"deployments/example/tenants/plain/scripts/other.star": "x\n"}, want: "script output collision"},
		{name: "traversal", before: "tenants/both/scripts", after: "tenants/../scripts", want: "invalid variant destination"},
		{name: "missing template source", files: map[string]string{"_templates/other.template.star": ""}, want: "missing template source: _templates/other.template.star"},
		{name: "duplicate template", before: `["value", "other"]`, after: `["value", "other", "other"]`, want: "duplicate template name"},
		{name: "invalid template name", before: `["value", "other"]`, after: `["value", "Other"]`, want: "invalid template name: Other"},
		{name: "unsafe config filename", files: map[string]string{"_configs/bad'file.config.star": "X = 1\n"}, want: "invalid config filename: _configs/bad'file.config.star"},
		{name: "unused invalid config", files: map[string]string{"_configs/unused-default.config.star": "lower = 1\n"}, want: `got "lower"`},
		{name: "undefined generated variable", files: map[string]string{"_templates/other.template.star": "def other():\n    return MISSING_VALUE\n"}, want: `other.star:2:12: undefined variable "MISSING_VALUE"`},
		{name: "missing registry global", before: `VARIANTS_DEFAULT = ["plain"]`, after: "", want: "template_registry.bzl must define VARIANTS_DEFAULT"},
		{name: "registry load", before: "TEMPLATE_NAMES", after: "load(\"other.bzl\", \"X\")\nTEMPLATE_NAMES", want: "template_registry.bzl"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			files := fixture()
			files["template_registry.bzl"] = strings.Replace(registrySource, test.before, test.after, 1)
			for name, content := range test.files {
				if content == "" {
					delete(files, name)
				} else {
					files[name] = content
				}
			}
			if _, err := render(t.Context(), writeRepository(t, files), nil, nil); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("got %v, want %q", err, test.want)
			}
		})
	}
}

func TestPrepare(t *testing.T) {
	root := writeRepository(t, fixture())
	output := filepath.Join(root, ".prepared-bundles")
	if err := Prepare(t.Context(), root, output, []string{"deployments/example/tenants/plain/maestro.yaml", "deployments/example/tenants/both/maestro.yaml"}, nil); err != nil {
		t.Fatal(err)
	}
	files := fixture()
	want := map[string]string{
		"maestro-repository.yaml":                                    files["maestro-repository.yaml"],
		"deployments/example/deployment.yaml":                        files["deployments/example/deployment.yaml"],
		"_shared/shared_value.star":                                  files["_shared/shared_value.star"],
		"deployments/example/tenants/plain/maestro.yaml":             files["deployments/example/tenants/plain/maestro.yaml"],
		"deployments/example/tenants/plain/scripts/handwritten.star": files["deployments/example/tenants/plain/scripts/handwritten.star"],
		"deployments/example/tenants/plain/scripts/value.star":       "KEEP = \"base\"\nNAME = \"override\"\ndef value():\n    return NAME\n",
		"deployments/example/tenants/plain/scripts/other.star":       "def other():\n    return 1\n",
		"deployments/example/tenants/both/maestro.yaml":              files["deployments/example/tenants/both/maestro.yaml"],
		"deployments/example/tenants/both/scripts/value.star":        "NAME = \"both default\"\ndef value():\n    return NAME, \"both\"\n",
	}
	if got := readTree(t, output); !maps.Equal(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}

	// A failed run leaves the previous output and no staging directory behind.
	if err := os.WriteFile(filepath.Join(root, "_configs/value-plain.config.star"), []byte("lower = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Prepare(t.Context(), root, output, []string{"deployments/example/tenants/plain/maestro.yaml"}, nil); err == nil {
		t.Fatal("invalid config accepted")
	}
	if got := readTree(t, output); !maps.Equal(got, want) {
		t.Fatalf("failed run changed output: %q", got)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".prepared-bundles-") {
			t.Fatalf("staging directory left behind: %s", entry.Name())
		}
	}

	// No manifests prepares only the repository manifest, so the invalid config
	// above is never rendered.
	if err := Prepare(t.Context(), root, output, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got, want := readTree(t, output), map[string]string{"maestro-repository.yaml": files["maestro-repository.yaml"]}; !maps.Equal(got, want) {
		t.Fatalf("empty preparation staged %q", got)
	}

	// Settings that reach no selected tenant would otherwise be dropped silently.
	files["template_registry.bzl"] = strings.Replace(registrySource, `["plain", "source", "defaults", "both"]`, `["plain"]`, 1)
	if err := Prepare(t.Context(), writeRepository(t, files), filepath.Join(t.TempDir(), "output"), []string{"deployments/example/tenants/both/maestro.yaml"}, map[string][]byte{"value": []byte("NAME = 1\n")}); err == nil || !strings.Contains(err.Error(), `settings for template "value", which no selected tenant generates`) {
		t.Fatalf("got %v, want settings for an ungenerated template rejected", err)
	}
}

func TestChanged(t *testing.T) {
	const tenants = "deployments/example/tenants/"
	var manifests []string
	files := fixture()
	for _, tenant := range []string{"plain", "source", "defaults", "both"} {
		files[tenants+tenant+"/maestro.yaml"] = "schema_version: 1\nscripts:\n  root: scripts\n"
		manifests = append(manifests, tenants+tenant+"/maestro.yaml")
	}
	// Only the both tenant loads the shared script, through its generated script.
	files["_templates/value-both.template.star"] = "load(\"shared_value.star\", \"SHARED\")\ndef value():\n    return NAME, SHARED\n"
	root := writeRepository(t, files)
	base := func(before, after string) []byte {
		return []byte(strings.Replace(registrySource, before, after, 1))
	}
	tests := []struct {
		name    string
		root    string
		changed []string
		base    []byte
		want    []string
	}{
		{name: "base template", changed: []string{"_templates/value.template.star"}, want: []string{"plain", "defaults"}},
		{name: "variant template", changed: []string{"_templates/value-source.template.star"}, want: []string{"source"}},
		{name: "added or deleted variant template", changed: []string{"_templates/value-defaults.template.star"}, want: []string{"defaults"}},
		{name: "template default", changed: []string{"_configs/value-default.config.star"}, want: []string{"plain", "source"}},
		{name: "variant default", changed: []string{"_configs/value-defaults-default.config.star"}, want: []string{"defaults"}},
		{name: "variant config", changed: []string{"_configs/value-plain.config.star"}, want: []string{"plain"}},
		{name: "unregistered template", changed: []string{"_templates/unused.template.star"}},
		{name: "shared script loaded by a generated script", changed: []string{"_shared/shared_value.star"}, want: []string{"both"}},
		{name: "unloaded shared script", changed: []string{"_shared/shared_other.star"}},
		{name: "repository manifest", changed: []string{"maestro-repository.yaml"}, want: []string{"plain", "source", "defaults", "both"}},
		{name: "registry without base", changed: []string{"template_registry.bzl"}, want: []string{"plain", "source", "defaults", "both"}},
		{name: "registry comment", changed: []string{"template_registry.bzl"}, base: []byte("# old\n" + registrySource)},
		{name: "registry template variants", changed: []string{"template_registry.bzl"}, base: base(`"defaults", "both"]`, `"defaults"]`), want: []string{"both"}},
		{name: "registry default variants", changed: []string{"template_registry.bzl"}, base: base(`VARIANTS_DEFAULT = ["plain"]`, `VARIANTS_DEFAULT = ["source"]`), want: []string{"plain", "source"}},
		{name: "registry templates", changed: []string{"template_registry.bzl"}, base: base(`["value", "other"]`, `["value"]`), want: []string{"plain"}},
		{name: "registry script directory", changed: []string{"template_registry.bzl"}, base: base(`tenants/source/scripts`, `tenants/old/scripts`), want: []string{"source"}},
		{name: "other file", changed: []string{"README.md"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := Changed(t.Context(), root, manifests, test.changed, test.base)
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]bool{}
			for _, tenant := range test.want {
				want[tenants+tenant+"/maestro.yaml"] = true
			}
			if !maps.Equal(got, want) {
				t.Fatalf("got %v, want %v", got, want)
			}
		})
	}

	// A deleted registry reaches every tenant it generated scripts for.
	deleted := maps.Clone(files)
	delete(deleted, "template_registry.bzl")
	got, err := Changed(t.Context(), writeRepository(t, deleted), manifests, []string{"template_registry.bzl"}, []byte(registrySource))
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]bool{manifests[0]: true, manifests[1]: true, manifests[2]: true, manifests[3]: true}; !maps.Equal(got, want) {
		t.Fatalf("deleted registry reached %v, want %v", got, want)
	}

	// A deleted shared script reaches the tenant that still loads it.
	deleted = maps.Clone(files)
	delete(deleted, "_shared/shared_value.star")
	deleted["_shared/shared_other.star"] = "OTHER = 1\n"
	got, err = Changed(t.Context(), writeRepository(t, deleted), manifests, []string{"_shared/shared_value.star"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]bool{manifests[3]: true}; !maps.Equal(got, want) {
		t.Fatalf("deleted shared script reached %v, want %v", got, want)
	}

	// A registry that no longer renders fails even when it changes no tenant's scripts.
	ghost := strings.Replace(registrySource, `VARIANTS_DEFAULT = ["plain"]`, `VARIANTS_DEFAULT = ["plain", "ghost"]`, 1)
	newt := strings.Replace(strings.Replace(registrySource, `["value", "other"]`, `["value", "other", "newt"]`, 1), `TEMPLATE_VARIANTS = {`, `TEMPLATE_VARIANTS = {"newt": [], `, 1)
	for registry, want := range map[string]string{ghost: "missing explicit destination for variant: ghost", newt: "missing template source: _templates/newt.template.star"} {
		broken := maps.Clone(files)
		broken["template_registry.bzl"] = registry
		if _, err := Changed(t.Context(), writeRepository(t, broken), manifests, []string{"template_registry.bzl"}, []byte(registrySource)); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("got %v, want %q", err, want)
		}
	}

	// A canceled discovery fails rather than reaching tenants.
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, change := range []string{"README.md", "_templates/value.template.star", "_shared/shared_value.star"} {
		if _, err := Changed(canceled, root, manifests, []string{change}, nil); !errors.Is(err, context.Canceled) {
			t.Fatalf("%s: got %v, want context canceled", change, err)
		}
	}

	// A config that no output reads still fails when it does not parse.
	unread := maps.Clone(files)
	unread["_configs/unused-default.config.star"] = "X = (\n"
	if _, err := Changed(t.Context(), writeRepository(t, unread), manifests, []string{"_configs/unused-default.config.star"}, nil); err == nil {
		t.Fatal("broken unread config accepted")
	}

	// A template that no longer renders fails rather than selecting nothing.
	files["_templates/value.template.star"] = "def value(:\n"
	if _, err := Changed(t.Context(), writeRepository(t, files), manifests, []string{"_templates/value.template.star"}, nil); err == nil {
		t.Fatal("broken template accepted")
	}
}

func TestPrepareRejectsUnsafePaths(t *testing.T) {
	manifest := []string{"deployments/example/tenants/plain/maestro.yaml"}
	tests := []struct {
		name      string
		setup     func(t *testing.T, root string) string
		manifests []string
		want      string
	}{
		{name: "absolute manifest", manifests: []string{"/deployments/example/tenants/plain/maestro.yaml"}, want: "must be deployments/<deployment>/tenants/<tenant>/maestro.yaml"},
		{name: "escaping manifest", manifests: []string{"deployments/example/tenants/../maestro.yaml"}, want: "must be deployments/<deployment>/tenants/<tenant>/maestro.yaml"},
		{name: "deployment manifest", manifests: []string{"deployments/example/maestro.yaml"}, want: "must be deployments/<deployment>/tenants/<tenant>/maestro.yaml"},
		{name: "root file", manifests: []string{"maestro-repository.yaml"}, want: "must be deployments/<deployment>/tenants/<tenant>/maestro.yaml"},
		{name: "invalid tenant name", manifests: []string{"deployments/example/tenants/bad_name/maestro.yaml"}, want: "must be deployments/<deployment>/tenants/<tenant>/maestro.yaml"},
		{name: "tenant symlink", setup: func(t *testing.T, root string) string {
			symlink(t, filepath.Join(root, "_shared/shared_value.star"), filepath.Join(root, "deployments/example/tenants/plain/scripts/link.star"))
			return ""
		}, want: "symlink is not supported: deployments/example/tenants/plain/scripts/link.star"},
		{name: "deployment symlink", setup: func(t *testing.T, root string) string {
			moved := filepath.Join(t.TempDir(), "example")
			if err := os.Rename(filepath.Join(root, "deployments/example"), moved); err != nil {
				t.Fatal(err)
			}
			symlink(t, moved, filepath.Join(root, "deployments/example"))
			return ""
		}, want: "symlink is not supported: deployments/example"},
		{name: "template symlink", setup: func(t *testing.T, root string) string {
			symlink(t, filepath.Join(root, "_templates/other.template.star"), filepath.Join(root, "_templates/linked.template.star"))
			return ""
		}, want: "symlink is not supported: _templates/linked.template.star"},
		{name: "output symlink", setup: func(t *testing.T, root string) string {
			output := filepath.Join(root, "linked-output")
			symlink(t, t.TempDir(), output)
			return output
		}, want: "must not be a symlink"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := writeRepository(t, fixture())
			output := filepath.Join(root, ".prepared-bundles")
			if test.setup != nil {
				if custom := test.setup(t, root); custom != "" {
					output = custom
				}
			}
			manifests := test.manifests
			if manifests == nil {
				manifests = manifest
			}
			if err := Prepare(t.Context(), root, output, manifests, nil); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("got %v, want %q", err, test.want)
			}
		})
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}
