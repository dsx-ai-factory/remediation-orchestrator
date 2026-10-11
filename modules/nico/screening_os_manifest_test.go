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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
)

// screeningManifestDocument is the published shape (schema 5) with the
// sections the parser ignores present, so a test that mutates one field
// exercises the parser against the real surface and not a trimmed one.
func screeningManifestDocument() map[string]any {
	artifact := func(name, sha string) map[string]any {
		return map[string]any{"url": "https://images.example.com/screening/0.3.0/" + name, "size": 1, "sha256": sha, "iso_member": name}
	}
	return map[string]any{
		"schema": 5,
		"image": map[string]any{
			"name": "screening-image", "version": "0.3.0", "arch": "arm64", "delivery": "installer",
			"iso": map[string]any{"url": "https://images.example.com/screening/0.3.0/screening.iso", "size": 1, "sha256": testScreeningDigest},
		},
		"boot": map[string]any{
			"artifacts": map[string]any{
				"boot/grub.cfg": artifact("boot/grub.cfg", strings.Repeat("ef", 32)),
				"boot/initrd":   artifact("boot/initrd", testScreeningInitrdSha),
				"boot/vmlinuz":  artifact("boot/vmlinuz", testScreeningKernelSha),
			},
			"iso_default_cmdline": "autoinstall fsck.mode=skip",
			"installer_cmdline":   testScreeningCmdline,
			"note":                "installer mode: boot kernel+initrd over iPXE",
		},
		"access": map[string]any{
			"user":           "maestro",
			"readiness_file": "/run/screentest-image/ready",
			"userdata":       map[string]any{"cmdline_key": testScreeningUserDataKey, "example": "screentest.userdata=<url>"},
		},
		"store": map[string]any{"kind": "swift", "base_url": "https://images.example.com/screening/0.3.0"},
	}
}

func screeningManifestJSON(t *testing.T, mutate func(doc map[string]any)) []byte {
	t.Helper()
	doc := screeningManifestDocument()
	if mutate != nil {
		mutate(doc)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func bootArtifact(doc map[string]any, name string) map[string]any {
	return doc["boot"].(map[string]any)["artifacts"].(map[string]any)[name].(map[string]any)
}

func TestParseScreeningImageManifest(t *testing.T) {
	got, err := parseScreeningImageManifest(screeningManifestJSON(t, nil))
	if err != nil {
		t.Fatalf("parseScreeningImageManifest returned error: %v", err)
	}
	if want := testScreeningManifest(); *got != *want {
		t.Fatalf("manifest = %+v, want %+v", got, want)
	}

	t.Run("digest case and prefix are normalised", func(t *testing.T) {
		raw := screeningManifestJSON(t, func(doc map[string]any) {
			doc["image"].(map[string]any)["iso"].(map[string]any)["sha256"] = "sha256:" + strings.ToUpper(testScreeningDigest)
		})
		got, err := parseScreeningImageManifest(raw)
		if err != nil || got.ISOSha256 != testScreeningDigest {
			t.Fatalf("iso sha = %q, %v", got.ISOSha256, err)
		}
	})
	t.Run("whitespace around the command line and the key is trimmed", func(t *testing.T) {
		// A padded line would otherwise fail validation or land on the
		// kernel line with its padding.
		raw := screeningManifestJSON(t, func(doc map[string]any) {
			doc["boot"].(map[string]any)["installer_cmdline"] = "  " + testScreeningCmdline + "\n"
			doc["access"].(map[string]any)["userdata"].(map[string]any)["cmdline_key"] = " " + testScreeningUserDataKey + "\t"
		})
		got, err := parseScreeningImageManifest(raw)
		if err != nil || got.InstallerCmdline != testScreeningCmdline || got.UserDataKey != testScreeningUserDataKey {
			t.Fatalf("manifest = %+v, %v; want the padding trimmed", got, err)
		}
	})
}

func TestParseScreeningImageManifestRejects(t *testing.T) {
	for name, tc := range map[string]struct {
		mutate  func(doc map[string]any)
		wantErr string
	}{
		"no kernel artifact": {mutate: func(doc map[string]any) {
			delete(doc["boot"].(map[string]any)["artifacts"].(map[string]any), "boot/vmlinuz")
		}, wantErr: `no "boot/vmlinuz" entry`},
		"no initrd artifact": {mutate: func(doc map[string]any) {
			delete(doc["boot"].(map[string]any)["artifacts"].(map[string]any), "boot/initrd")
		}, wantErr: `no "boot/initrd" entry`},
		"no boot section":      {mutate: func(doc map[string]any) { delete(doc, "boot") }, wantErr: `no "boot/vmlinuz" entry`},
		"truncated iso digest": {mutate: func(doc map[string]any) { doc["image"].(map[string]any)["iso"].(map[string]any)["sha256"] = "3fa85f64" }, wantErr: "image.iso.sha256"},
		"missing iso digest":   {mutate: func(doc map[string]any) { delete(doc, "image") }, wantErr: "image.iso.sha256"},
		"bad kernel digest":    {mutate: func(doc map[string]any) { bootArtifact(doc, "boot/vmlinuz")["sha256"] = "zz" }, wantErr: `boot.artifacts["boot/vmlinuz"].sha256`},
		"relative initrd url":  {mutate: func(doc map[string]any) { bootArtifact(doc, "boot/initrd")["url"] = "boot/initrd" }, wantErr: "initrd url"},
		"kernel url with space": {mutate: func(doc map[string]any) {
			bootArtifact(doc, "boot/vmlinuz")["url"] = "https://images.example.com/boot/vm linuz"
		}, wantErr: "kernel url"},
		"kernel url plain http": {mutate: func(doc map[string]any) {
			bootArtifact(doc, "boot/vmlinuz")["url"] = "http://images.example.com/boot/vmlinuz"
		}, wantErr: "must start with https://"},
		"user data key with ipxe variable": {mutate: func(doc map[string]any) {
			doc["access"].(map[string]any)["userdata"].(map[string]any)["cmdline_key"] = "a${x}"
		}, wantErr: "iPXE token"},
		"missing command line":              {mutate: func(doc map[string]any) { delete(doc["boot"].(map[string]any), "installer_cmdline") }, wantErr: "installer command line"},
		"command line splits the ipxe line": {mutate: func(doc map[string]any) { doc["boot"].(map[string]any)["installer_cmdline"] = "autoinstall && shell" }, wantErr: "iPXE token"},
		"multi-line command line":           {mutate: func(doc map[string]any) { doc["boot"].(map[string]any)["installer_cmdline"] = "autoinstall\nquiet" }, wantErr: "installer command line"},
		"missing user data key":             {mutate: func(doc map[string]any) { delete(doc, "access") }, wantErr: "user data key"},
		"user data key with space": {mutate: func(doc map[string]any) {
			doc["access"].(map[string]any)["userdata"].(map[string]any)["cmdline_key"] = "screentest userdata"
		}, wantErr: "user data key"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseScreeningImageManifest(screeningManifestJSON(t, tc.mutate))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("parseScreeningImageManifest error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
	if _, err := parseScreeningImageManifest([]byte("<html>")); err == nil || !strings.Contains(err.Error(), "does not decode") {
		t.Fatalf("parseScreeningImageManifest(html) error = %v, want does not decode", err)
	}
}

// TestScreeningImageManifestValidateRequiresNormalisedDigest pins the contract
// screeningOSName relies on: the name slices the digest as it is, so validate
// must refuse the forms the parser would have normalised away.
func TestScreeningImageManifestValidateRequiresNormalisedDigest(t *testing.T) {
	for name, digest := range map[string]string{
		"prefixed":  "sha256:" + testScreeningDigest,
		"uppercase": strings.ToUpper(testScreeningDigest),
	} {
		t.Run(name, func(t *testing.T) {
			manifest := testScreeningManifest()
			manifest.ISOSha256 = digest
			err := manifest.validate()
			if err == nil || !strings.Contains(err.Error(), "iso sha256") {
				t.Fatalf("validate() = %v, want the digest named", err)
			}
		})
	}
	if err := testScreeningManifest().validate(); err != nil {
		t.Fatalf("validate() on the fixture = %v, want nil", err)
	}
}

func TestScreeningImageManifestInitrdName(t *testing.T) {
	for url, want := range map[string]string{
		testScreeningInitrdURL: "initrd",
		"https://images.example.com/screening/0.3.0/boot/initrd.img?token=public": "initrd.img",
		"https://images.example.com/":                                              "",
		"https://images.example.com":                                               "",
		"https://images.example.com/screening/0.3.0/boot/initrd/":                  "",
		"https://images.example.com/screening/0.3.0/boot/initrd%20v2":              "",
		"https://images.example.com/screening/0.3.0/boot/..":                       "",
		"https://images.example.com/screening/0.3.0/boot/initrd%0Ashell":           "",
		"https://images.example.com/screening/0.3.0/boot/initrd%24%7Bbuildarch%7D": "",
		"://not a url": "",
	} {
		m := testScreeningManifest()
		m.InitrdURL = url
		if got := m.initrdName(); got != want {
			t.Errorf("initrdName(%q) = %q, want %q", url, got, want)
		}
	}
}

func runFetchScreeningManifest(t *testing.T, a *activities, manifestURL string) (*ScreeningImageManifest, error) {
	t.Helper()
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(a.fetchScreeningImageManifestActivity)
	encoded, err := env.ExecuteActivity(a.fetchScreeningImageManifestActivity, fetchScreeningImageManifestArgs{ManifestURL: manifestURL})
	if err != nil {
		return nil, err
	}
	var result ScreeningImageManifest
	if err := encoded.Get(&result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	return &result, nil
}

// manifestServer is a TLS server because the store URL check requires https.
// The activities use the production client with the server's transport, so
// the test trusts the server's certificate and keeps the redirect rule.
func manifestServer(t *testing.T, handler http.HandlerFunc) (*activities, string) {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	client := newScreeningManifestClient()
	client.Transport = srv.Client().Transport
	return &activities{manifestClient: client}, srv.URL + "/screening/0.3.0/manifest.json"
}

func TestFetchScreeningImageManifestActivity(t *testing.T) {
	var gotAccept string
	a, manifestURL := manifestServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotAccept = r.Header.Get("Accept")
		if r.Method != http.MethodGet || r.URL.Path != "/screening/0.3.0/manifest.json" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(screeningManifestJSON(t, nil))
	})
	got, err := runFetchScreeningManifest(t, a, manifestURL)
	if err != nil {
		t.Fatalf("activity returned error: %v", err)
	}
	if want := testScreeningManifest(); *got != *want {
		t.Fatalf("manifest = %+v, want %+v", got, want)
	}
	if gotAccept != "application/json" {
		t.Fatalf("Accept = %q", gotAccept)
	}
}

func TestFetchScreeningImageManifestActivityFollowsRedirects(t *testing.T) {
	a, manifestURL := manifestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/screening/0.3.0/manifest.json" {
			http.Redirect(w, r, "/screening/0.3.0/manifest.v5.json", http.StatusFound)
			return
		}
		_, _ = w.Write(screeningManifestJSON(t, nil))
	})
	got, err := runFetchScreeningManifest(t, a, manifestURL)
	if err != nil {
		t.Fatalf("activity returned error: %v", err)
	}
	if got.ISOSha256 != testScreeningDigest {
		t.Fatalf("manifest = %+v", got)
	}
}

func TestFetchScreeningImageManifestActivityWithoutClientFails(t *testing.T) {
	served := false
	_, manifestURL := manifestServer(t, func(w http.ResponseWriter, r *http.Request) { served = true })
	_, err := runFetchScreeningManifest(t, &activities{}, manifestURL)
	wantNonRetryable(t, err)
	if served {
		t.Fatal("an activities value without a client must fail before any request is made")
	}
}

func TestFetchScreeningImageManifestActivityErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		handler http.HandlerFunc
		url     func(serverURL string) string
		client  func(a *activities) *http.Client
		wantErr func(t *testing.T, err error)
		// wantMsg pins the branch, since two branches share a retry class.
		wantMsg string
	}{
		"not found is permanent":    {handler: statusHandler(http.StatusNotFound), wantErr: wantNonRetryable, wantMsg: "returned 404"},
		"forbidden is permanent":    {handler: statusHandler(http.StatusForbidden), wantErr: wantNonRetryable, wantMsg: "returned 403"},
		"server error retries":      {handler: statusHandler(http.StatusBadGateway), wantErr: wantRetryable, wantMsg: "returned 502"},
		"request timeout retries":   {handler: statusHandler(http.StatusRequestTimeout), wantErr: wantRetryable, wantMsg: "returned 408"},
		"too many requests retries": {handler: statusHandler(http.StatusTooManyRequests), wantErr: wantRetryable, wantMsg: "returned 429"},
		"redirect loop is permanent": {
			handler: func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, r.URL.Path, http.StatusFound) },
			wantErr: wantNonRetryable,
			wantMsg: "stopped after 10 redirects",
		},
		"truncated body retries": {
			// The server promises more than it sends and closes, so the body
			// read fails after a 200; that is a transport fault, not a verdict
			// on the manifest.
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Length", "4096")
				_, _ = w.Write([]byte("{"))
			},
			wantErr: wantRetryable,
			wantMsg: "read screening image manifest",
		},
		"redirect off https is permanent": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "http://127.0.0.1:1/manifest.json", http.StatusFound)
			},
			wantErr: wantNonRetryable,
			wantMsg: "manifest redirect refused",
		},
		"client timeout retries": {
			handler: func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
			client:  func(a *activities) *http.Client { c := *a.manifestClient; c.Timeout = 50 * time.Millisecond; return &c },
			wantErr: wantRetryable,
			wantMsg: "Client.Timeout",
		},
		"malformed is permanent": {
			handler: func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"schema": 5}`)) },
			wantErr: wantNonRetryable,
			wantMsg: "image.iso.sha256",
		},
		"not json is permanent": {
			handler: func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<html>")) },
			wantErr: wantNonRetryable,
			wantMsg: "does not decode",
		},
		"oversized is permanent": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write(make([]byte, maxScreeningManifestBytes+1))
			},
			wantErr: wantNonRetryable,
			wantMsg: "not a manifest",
		},
		"relative url is permanent": {
			handler: statusHandler(http.StatusOK),
			url:     func(string) string { return "screening/manifest.json" },
			wantErr: wantNonRetryable,
			wantMsg: "absolute http or https",
		},
		"unreachable store retries": {
			handler: statusHandler(http.StatusOK),
			url:     func(string) string { return "https://127.0.0.1:1/manifest.json" },
			wantErr: wantRetryable,
			wantMsg: "dial tcp",
		},
		"plain http is permanent": {
			handler: statusHandler(http.StatusOK),
			url:     func(serverURL string) string { return "http://" + strings.TrimPrefix(serverURL, "https://") },
			wantErr: wantNonRetryable,
			wantMsg: "must start with https://",
		},
	} {
		t.Run(name, func(t *testing.T) {
			a, manifestURL := manifestServer(t, tc.handler)
			if tc.url != nil {
				manifestURL = tc.url(manifestURL)
			}
			if tc.client != nil {
				a.manifestClient = tc.client(a)
			}
			_, err := runFetchScreeningManifest(t, a, manifestURL)
			tc.wantErr(t, err)
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("error = %v, want it to name the branch with %q", err, tc.wantMsg)
			}
		})
	}
}
