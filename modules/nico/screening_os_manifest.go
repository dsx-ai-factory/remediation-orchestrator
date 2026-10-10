// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

const (
	// maxScreeningManifestBytes bounds the manifest read. The published file
	// is tens of kilobytes; a megabyte means the URL points at something else.
	maxScreeningManifestBytes = 1 << 20

	// defaultScreeningManifestTimeout caps one manifest fetch. The file is
	// small and the store is nearby, so a slow answer is a broken store.
	defaultScreeningManifestTimeout = 30 * time.Second

	// maxScreeningManifestRedirects caps a redirect chain. A client with its
	// own CheckRedirect loses net/http's default cap, so it is restated here.
	maxScreeningManifestRedirects = 10

	screeningManifestKernel = "boot/vmlinuz"
	screeningManifestInitrd = "boot/initrd"

	// screeningManifestErrorType marks a manifest problem as distinct from a
	// NICo API failure, since the fix is in the image pipeline or config.
	screeningManifestErrorType = "ScreeningImageManifestError"
)

// ScreeningImageManifest is the slice of the image pipeline's manifest.json a
// NICo definition is built from. It travels in workflow arguments, so it holds
// only what the create activity needs.
type ScreeningImageManifest struct {
	// ISOSha256 identifies the image generation and names the definition.
	ISOSha256 string `json:"iso_sha256"`
	// KernelURL and InitrdURL are what the node's iPXE fetches. The digests
	// are recorded for the log; iPXE cannot verify them, which is why the
	// store URLs are required to be https.
	KernelURL    string `json:"kernel_url"`
	KernelSha256 string `json:"kernel_sha256"`
	InitrdURL    string `json:"initrd_url"`
	InitrdSha256 string `json:"initrd_sha256"`
	// InstallerCmdline is the kernel command line the pipeline tested the
	// installer with, including the url= of the ISO it installs from.
	InstallerCmdline string `json:"installer_cmdline"`
	// UserDataKey is the command line key the installer reads the user data
	// URL from.
	UserDataKey string `json:"user_data_key"`
}

// screeningManifestWire is the published shape (schema 5), decoded leniently:
// the pipeline bumps its schema number often and adds sections freely, so the
// parser pins the fields it reads and ignores the rest.
type screeningManifestWire struct {
	Image struct {
		ISO struct {
			Sha256 string `json:"sha256"`
		} `json:"iso"`
	} `json:"image"`
	Boot struct {
		Artifacts map[string]struct {
			URL    string `json:"url"`
			Sha256 string `json:"sha256"`
		} `json:"artifacts"`
		InstallerCmdline string `json:"installer_cmdline"`
	} `json:"boot"`
	Access struct {
		UserData struct {
			CmdlineKey string `json:"cmdline_key"`
		} `json:"userdata"`
	} `json:"access"`
}

// parseScreeningImageManifest reads the fields the definition needs and
// rejects a manifest that cannot boot anything, so a pipeline change shows up
// as a named field in the reconciler's error rather than as a node that never
// comes up.
func parseScreeningImageManifest(raw []byte) (*ScreeningImageManifest, error) {
	var wire screeningManifestWire
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, fmt.Errorf("manifest does not decode: %w", err)
	}
	manifest := &ScreeningImageManifest{
		InstallerCmdline: strings.TrimSpace(wire.Boot.InstallerCmdline),
		UserDataKey:      strings.TrimSpace(wire.Access.UserData.CmdlineKey),
	}
	var err error
	if manifest.ISOSha256, err = parseScreeningSha256(wire.Image.ISO.Sha256); err != nil {
		return nil, fmt.Errorf("manifest image.iso.sha256: %w", err)
	}
	for _, artifact := range []struct {
		name     string
		url, sha *string
	}{
		{screeningManifestKernel, &manifest.KernelURL, &manifest.KernelSha256},
		{screeningManifestInitrd, &manifest.InitrdURL, &manifest.InitrdSha256},
	} {
		entry, ok := wire.Boot.Artifacts[artifact.name]
		if !ok {
			return nil, fmt.Errorf("manifest boot.artifacts has no %q entry", artifact.name)
		}
		*artifact.url = entry.URL
		if *artifact.sha, err = parseScreeningSha256(entry.Sha256); err != nil {
			return nil, fmt.Errorf("manifest boot.artifacts[%q].sha256: %w", artifact.name, err)
		}
	}
	if err = manifest.validate(); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	return manifest, nil
}

// validate is the contract the boot script renderer relies on. It is cheap
// enough to run again on a manifest received through workflow arguments.
func (m *ScreeningImageManifest) validate() error {
	if m == nil {
		return errors.New("manifest is required")
	}
	// The name takes the digest's first characters as they are, so the
	// digest must already be the normalised form the parser produces.
	if digest, err := parseScreeningSha256(m.ISOSha256); err != nil {
		return fmt.Errorf("iso sha256: %w", err)
	} else if digest != m.ISOSha256 {
		return fmt.Errorf("iso sha256 %q must be lowercase hex without a prefix", m.ISOSha256)
	}
	for _, field := range []struct{ name, value string }{{"kernel url", m.KernelURL}, {"initrd url", m.InitrdURL}} {
		if err := validateScreeningStoreURL(field.value); err != nil {
			return fmt.Errorf("%s: %w", field.name, err)
		}
	}
	if m.initrdName() == "" {
		return fmt.Errorf("initrd url %q has no file name to pass as initrd=", m.InitrdURL)
	}
	if m.InstallerCmdline == "" || strings.ContainsAny(m.InstallerCmdline, "\r\n") {
		return errors.New("installer command line must be a single non-empty line")
	}
	if err := rejectIPXESyntax(m.InstallerCmdline); err != nil {
		return fmt.Errorf("installer command line: %w", err)
	}
	if m.UserDataKey == "" || strings.ContainsAny(m.UserDataKey, " \t\r\n=") {
		return fmt.Errorf("user data key %q must be a single command line token", m.UserDataKey)
	}
	if err := rejectIPXESyntax(m.UserDataKey); err != nil {
		return fmt.Errorf("user data key: %w", err)
	}
	return nil
}

// initrdName is the image name iPXE gives the initrd, the last element of the
// URL path, which the kernel command line's initrd= must repeat.
func (m *ScreeningImageManifest) initrdName() string {
	u, err := url.Parse(m.InitrdURL)
	if err != nil || strings.HasSuffix(u.Path, "/") {
		return ""
	}
	name := path.Base(u.Path)
	if name == "." || name == ".." || name == "/" || strings.ContainsFunc(name, unicode.IsSpace) || rejectIPXESyntax(name) != nil {
		// Percent-encoded whitespace or iPXE syntax passes the URL check but
		// decodes into a name that would split or rewrite the kernel line.
		return ""
	}
	return name
}

// errScreeningManifestRedirect marks a redirect the manifest client refused
// to follow: a hop off https, or a chain past the cap. The store URL check
// covers only the configured URL, so each hop is held to the same rule before
// the redirected request is sent, and a store that redirects without end is
// as misconfigured as one that redirects to plain http.
var errScreeningManifestRedirect = errors.New("manifest redirect refused")

// newScreeningManifestClient builds the client the manifest fetch uses. It
// is separate from the NICo clients because the store is a plain object
// store, and it carries the redirect rule so a store that sends the fetch
// off https cannot hand the boot chain to an unauthenticated host.
func newScreeningManifestClient() *http.Client {
	return &http.Client{Timeout: defaultScreeningManifestTimeout, CheckRedirect: screeningManifestCheckRedirect}
}

func screeningManifestCheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxScreeningManifestRedirects {
		return fmt.Errorf("%w: stopped after %d redirects", errScreeningManifestRedirect, maxScreeningManifestRedirects)
	}
	if err := validateScreeningStoreURL(req.URL.String()); err != nil {
		return fmt.Errorf("%w: %s: %w", errScreeningManifestRedirect, req.URL.Redacted(), err)
	}
	return nil
}

// manifestHTTPClient reports activities built without the client as a
// permanent error rather than fetching with a client of its own: the only
// constructor that omits it is a hand-built literal, and that is a setup
// mistake to surface, not to paper over with different runtime behaviour.
func (a *activities) manifestHTTPClient() (*http.Client, error) {
	if a.manifestClient == nil {
		return nil, nonRetryableScreeningManifestError(errors.New("nico activities were built without a manifest HTTP client"))
	}
	return a.manifestClient, nil
}

type fetchScreeningImageManifestArgs struct {
	ManifestURL string `json:"manifest_url"`
}

// fetchScreeningImageManifestActivity reads and parses one manifest. The
// image store is a plain object store, not NICo, so the activity has its own
// HTTP client. A malformed manifest, a redirect off https, or a status that
// says the URL or the object is wrong, is permanent until the pipeline or the
// config changes; a transport error or a status the store returns while busy
// keeps the default retry policy, the same split classifyNICoActivityError
// makes.
func (a *activities) fetchScreeningImageManifestActivity(ctx context.Context, args fetchScreeningImageManifestArgs) (*ScreeningImageManifest, error) {
	if err := validateScreeningStoreURL(args.ManifestURL); err != nil {
		return nil, nonRetryableScreeningManifestError(fmt.Errorf("manifest url: %w", err))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, args.ManifestURL, nil)
	if err != nil {
		return nil, nonRetryableScreeningManifestError(fmt.Errorf("manifest url: %w", err))
	}
	req.Header.Set("Accept", "application/json")
	httpClient, err := a.manifestHTTPClient()
	if err != nil {
		return nil, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		failure := fmt.Errorf("fetch screening image manifest: %w", err)
		if errors.Is(err, errScreeningManifestRedirect) {
			// A store that redirects off https or without end is misconfigured
			// or hostile, and neither clears on retry.
			return nil, nonRetryableScreeningManifestError(failure)
		}
		return nil, failure
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxScreeningManifestBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read screening image manifest: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		failure := fmt.Errorf("fetch screening image manifest: %s returned %d: %s", args.ManifestURL, resp.StatusCode, truncate(body, 200))
		if manifestStatusRetryable(resp.StatusCode) {
			return nil, failure
		}
		return nil, nonRetryableScreeningManifestError(failure)
	}
	if len(body) > maxScreeningManifestBytes {
		return nil, nonRetryableScreeningManifestError(fmt.Errorf("manifest at %s is over %d bytes, not a manifest", args.ManifestURL, maxScreeningManifestBytes))
	}
	manifest, err := parseScreeningImageManifest(body)
	if err != nil {
		return nil, nonRetryableScreeningManifestError(fmt.Errorf("%s: %w", args.ManifestURL, err))
	}
	activity.GetLogger(ctx).Info("nico.fetch_screening_image_manifest: ok",
		"manifest_url", args.ManifestURL, "iso_sha256", manifest.ISOSha256,
		"kernel_url", manifest.KernelURL, "kernel_sha256", manifest.KernelSha256,
		"initrd_url", manifest.InitrdURL, "initrd_sha256", manifest.InitrdSha256)
	return manifest, nil
}

// manifestStatusRetryable keeps the statuses a store returns while it is
// busy or the request raced on the retry path; every other non-200 answer
// is about the URL or the object and only changes with config.
func manifestStatusRetryable(status int) bool {
	switch status {
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests:
		return true
	}
	return status >= http.StatusInternalServerError
}

func nonRetryableScreeningManifestError(err error) error {
	return temporal.NewNonRetryableApplicationError(err.Error(), screeningManifestErrorType, err)
}

func (m *Module) registerScreeningManifestActivities(w worker.Worker, moduleName string) {
	m.fetchScreeningManifestActFn = temporalutil.RegisterActivity(
		w, moduleName, "fetch_screening_image_manifest",
		m.activities.fetchScreeningImageManifestActivity, screeningStepTimeout,
	)
}
