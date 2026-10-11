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
	"net/http"
	"strings"
	"testing"

	"go.temporal.io/sdk/testsuite"
)

const testScreeningSiteID = "9b7f8f66-30f3-4f56-9f7e-2a4dc4b1c111"

// validCreateRequest is the request the reconciler would send for the shared
// fixtures, rendered by the production code so the template cannot drift from
// the test.
func validCreateRequest(t *testing.T) OperatingSystemCreateRequest {
	t.Helper()
	return OperatingSystemCreateRequest{
		Name:       screeningFixtureName(t),
		IPXEScript: mustRenderBootScript(t, testScreeningManifest()),
		UserData:   mustRenderUserData(t, testScreeningCAKey),
	}
}

func createArgs() CreateScreeningOperatingSystemArgs {
	return CreateScreeningOperatingSystemArgs{
		DataHall:    "dh1",
		Manifest:    *testScreeningManifest(),
		CAPublicKey: testScreeningCAKey,
	}
}

func TestOperatingSystemCreateRequestValidate(t *testing.T) {
	for name, tc := range map[string]struct {
		mutate  func(r *OperatingSystemCreateRequest)
		wantErr string
	}{
		"valid":                {mutate: func(r *OperatingSystemCreateRequest) {}},
		"empty name":           {mutate: func(r *OperatingSystemCreateRequest) { r.Name = " " }, wantErr: "name is required"},
		"empty script":         {mutate: func(r *OperatingSystemCreateRequest) { r.IPXEScript = "" }, wantErr: "#!ipxe"},
		"script without magic": {mutate: func(r *OperatingSystemCreateRequest) { r.IPXEScript = "kernel x\nboot\n" }, wantErr: "#!ipxe"},
		"empty user data":      {mutate: func(r *OperatingSystemCreateRequest) { r.UserData = "" }, wantErr: "userData is required"},
		"oversized user data":  {mutate: func(r *OperatingSystemCreateRequest) { r.UserData = strings.Repeat("x", maxScreeningUserDataBytes+1) }, wantErr: "over the"},
	} {
		t.Run(name, func(t *testing.T) {
			r := validCreateRequest(t)
			tc.mutate(&r)
			err := r.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Validate() error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestCreateOperatingSystemPostsBodyAndDecodes(t *testing.T) {
	var body map[string]any
	c := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v2/org/test/nico/operating-system" {
			t.Errorf("request = %s %s, want POST /v2/org/test/nico/operating-system", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		writeJSON(t, w, map[string]any{"id": "os-1", "name": "maestro-screening-3fa85f64-0badc0de", "status": "Ready", "isActive": true})
	})

	request := validCreateRequest(t)
	created, err := c.CreateOperatingSystem(context.Background(), request)
	if err != nil {
		t.Fatalf("CreateOperatingSystem returned error: %v", err)
	}
	if created.ID != "os-1" || created.Status != "Ready" || !created.IsActive {
		t.Fatalf("unexpected response projection: %+v", created)
	}
	if body["ipxeScript"] != request.IPXEScript || body["userData"] != request.UserData || body["name"] != request.Name {
		t.Fatalf("body dropped fields: %v", body)
	}
	if allow, ok := body["allowOverride"]; !ok || allow != false {
		t.Fatalf("allowOverride must be sent explicitly as false, got %v (present %t)", allow, ok)
	}
	// NICo rejects siteIds on an iPXE definition even when empty, and image
	// fields would make it an Image one.
	for _, forbidden := range []string{"siteIds", "imageUrl", "imageSha", "rootFsLabel", "imageAuthType", "imageAuthToken"} {
		if _, present := body[forbidden]; present {
			t.Fatalf("body must not carry %q for an iPXE definition: %v", forbidden, body)
		}
	}
}

func TestCreateOperatingSystemConflictIsTyped(t *testing.T) {
	c := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
	})
	_, err := c.CreateOperatingSystem(context.Background(), validCreateRequest(t))
	if !errors.As(err, new(*conflictError)) {
		t.Fatalf("error = %v, want *conflictError", err)
	}
}

func screeningActivities(t *testing.T, handler http.HandlerFunc) *activities {
	t.Helper()
	return &activities{
		halls:          []dataHallEntry{{cluster: "dh1", siteID: testScreeningSiteID, client: restClient(t, handler)}},
		screeningImage: screeningImage(),
	}
}

func runCreateScreeningOS(t *testing.T, a *activities, args CreateScreeningOperatingSystemArgs) (*CreateScreeningOperatingSystemResult, error) {
	t.Helper()
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(a.createScreeningOperatingSystemActivity)
	encoded, err := env.ExecuteActivity(a.createScreeningOperatingSystemActivity, args)
	if err != nil {
		return nil, err
	}
	var result CreateScreeningOperatingSystemResult
	if err := encoded.Get(&result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	return &result, nil
}

func TestCreateScreeningOperatingSystemActivityCreates(t *testing.T) {
	var body map[string]any
	a := screeningActivities(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		writeJSON(t, w, map[string]any{"id": "os-1", "name": body["name"], "status": "Ready", "isActive": true})
	})

	result, err := runCreateScreeningOS(t, a, createArgs())
	if err != nil {
		t.Fatalf("activity returned error: %v", err)
	}
	if !result.Success || !result.Created || result.OperatingSystemID != "os-1" || result.Cluster != "dh1" || result.Status != "Ready" || !result.IsActive {
		t.Fatalf("unexpected result: %+v", result)
	}
	// The name, boot script and user data are derived, never supplied by the caller.
	if want := screeningFixtureName(t); result.Name != want || body["name"] != result.Name {
		t.Fatalf("name = %q (body %v), want %q derived from the manifest and the rendered documents", result.Name, body["name"], want)
	}
	// The script's exact text is TestRenderScreeningBootScript's contract;
	// here only the wiring matters: rendered from this manifest.
	script, _ := body["ipxeScript"].(string)
	if !strings.HasPrefix(script, "#!ipxe\n") || !strings.Contains(script, testScreeningUserDataKey+"="+screeningUserDataSource) {
		t.Fatalf("boot script was not rendered from the arguments:\n%s", script)
	}
	userData, _ := body["userData"].(string)
	if !strings.Contains(userData, "path: /etc/ssh/maestro_ca.pub") || !strings.Contains(userData, testScreeningCAKeyCanonical()) {
		t.Fatalf("user data was not rendered from the CA key:\n%s", userData)
	}
}

func TestCreateScreeningOperatingSystemActivityReportsConflict(t *testing.T) {
	a := screeningActivities(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
	})
	result, err := runCreateScreeningOS(t, a, createArgs())
	if err != nil {
		t.Fatalf("a conflict must not fail the activity, got %v", err)
	}
	if !result.Success || result.Created || result.Name != screeningFixtureName(t) || result.OperatingSystemID != "" {
		t.Fatalf("unexpected result: %+v", result)
	}
	if result.Error != "" {
		t.Fatalf("Error = %q, want empty when the definition already exists, since that is a success with Created false", result.Error)
	}
}

func TestCreateScreeningOperatingSystemActivityErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		activities func(t *testing.T) *activities
		mutate     func(args *CreateScreeningOperatingSystemArgs)
		wantErr    func(t *testing.T, err error)
		// wantMsg pins the branch, since most rows share the non-retryable class.
		wantMsg string
	}{
		"image not configured": {
			activities: func(t *testing.T) *activities {
				a := screeningActivities(t, statusHandler(http.StatusCreated))
				a.screeningImage = ScreeningImageConfig{}
				return a
			},
			wantErr: wantNonRetryable,
			wantMsg: "not configured",
		},
		"bad ca key": {
			activities: func(t *testing.T) *activities { return screeningActivities(t, statusHandler(http.StatusCreated)) },
			mutate:     func(args *CreateScreeningOperatingSystemArgs) { args.CAPublicKey = "ssh-rsa notbase64" },
			wantErr:    wantNonRetryable,
			wantMsg:    "not an OpenSSH public key",
		},
		"manifest without kernel": {
			activities: func(t *testing.T) *activities { return screeningActivities(t, statusHandler(http.StatusCreated)) },
			mutate:     func(args *CreateScreeningOperatingSystemArgs) { args.Manifest.KernelURL = "" },
			wantErr:    wantNonRetryable,
			wantMsg:    "kernel url",
		},
		"manifest with short digest": {
			activities: func(t *testing.T) *activities { return screeningActivities(t, statusHandler(http.StatusCreated)) },
			mutate:     func(args *CreateScreeningOperatingSystemArgs) { args.Manifest.ISOSha256 = "3fa85f64" },
			wantErr:    wantNonRetryable,
			wantMsg:    "iso sha256",
		},
		"forbidden": {
			activities: func(t *testing.T) *activities { return screeningActivities(t, statusHandler(http.StatusForbidden)) },
			wantErr:    wantNonRetryable,
			wantMsg:    "403",
		},
		"server error": {
			activities: func(t *testing.T) *activities {
				return screeningActivities(t, statusHandler(http.StatusInternalServerError))
			},
			wantErr: wantRetryable,
			wantMsg: "500",
		},
		"unknown data hall": {
			activities: func(t *testing.T) *activities { return screeningActivities(t, statusHandler(http.StatusCreated)) },
			mutate:     func(args *CreateScreeningOperatingSystemArgs) { args.DataHall = "dh99" },
			wantErr:    wantNonRetryable,
			wantMsg:    "unknown data hall",
		},
		"data hall omitted with several halls": {
			activities: func(t *testing.T) *activities {
				a := screeningActivities(t, statusHandler(http.StatusCreated))
				a.halls = append(a.halls, dataHallEntry{cluster: "dh2", siteID: testScreeningSiteID, client: a.halls[0].client})
				return a
			},
			mutate:  func(args *CreateScreeningOperatingSystemArgs) { args.DataHall = "" },
			wantErr: wantNonRetryable,
			wantMsg: "data_hall is required",
		},
	} {
		t.Run(name, func(t *testing.T) {
			args := createArgs()
			if tc.mutate != nil {
				tc.mutate(&args)
			}
			_, err := runCreateScreeningOS(t, tc.activities(t), args)
			tc.wantErr(t, err)
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("error = %v, want it to name the branch with %q", err, tc.wantMsg)
			}
		})
	}
}
