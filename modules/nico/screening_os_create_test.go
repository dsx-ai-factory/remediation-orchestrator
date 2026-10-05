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
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
)

const testScreeningSiteID = "9b7f8f66-30f3-4f56-9f7e-2a4dc4b1c111"

func validCreateRequest() OperatingSystemCreateRequest {
	return OperatingSystemCreateRequest{
		Name:        "maestro-screening-3fa85f64",
		SiteIDs:     []string{testScreeningSiteID},
		ImageURL:    "https://images.example.com/screening.img",
		ImageSha:    testScreeningDigest,
		RootFsLabel: "cloudimg-rootfs",
		UserData:    "#cloud-config\n",
	}
}

func TestOperatingSystemCreateRequestValidate(t *testing.T) {
	for name, tc := range map[string]struct {
		mutate  func(r *OperatingSystemCreateRequest)
		wantErr string
	}{
		"valid":               {mutate: func(r *OperatingSystemCreateRequest) {}},
		"with auth":           {mutate: func(r *OperatingSystemCreateRequest) { r.ImageAuthType, r.ImageAuthToken = "bearer", "t" }},
		"empty name":          {mutate: func(r *OperatingSystemCreateRequest) { r.Name = " " }, wantErr: "name is required"},
		"no site":             {mutate: func(r *OperatingSystemCreateRequest) { r.SiteIDs = nil }, wantErr: "exactly one site"},
		"two sites":           {mutate: func(r *OperatingSystemCreateRequest) { r.SiteIDs = append(r.SiteIDs, testScreeningSiteID) }, wantErr: "exactly one site"},
		"site not uuid":       {mutate: func(r *OperatingSystemCreateRequest) { r.SiteIDs = []string{"site-1"} }, wantErr: "must be a UUID"},
		"missing image sha":   {mutate: func(r *OperatingSystemCreateRequest) { r.ImageSha = "" }, wantErr: "imageUrl, imageSha and rootFsLabel"},
		"missing root fs":     {mutate: func(r *OperatingSystemCreateRequest) { r.RootFsLabel = "" }, wantErr: "imageUrl, imageSha and rootFsLabel"},
		"empty user data":     {mutate: func(r *OperatingSystemCreateRequest) { r.UserData = "" }, wantErr: "userData is required"},
		"oversized user data": {mutate: func(r *OperatingSystemCreateRequest) { r.UserData = strings.Repeat("x", maxScreeningUserDataBytes+1) }, wantErr: "over the"},
		"auth type alone":     {mutate: func(r *OperatingSystemCreateRequest) { r.ImageAuthType = "bearer" }, wantErr: "set together"},
	} {
		t.Run(name, func(t *testing.T) {
			r := validCreateRequest()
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
		writeJSON(t, w, map[string]any{"id": "os-1", "name": "maestro-screening-3fa85f64", "status": "Pending", "isActive": true})
	})

	created, err := c.CreateOperatingSystem(context.Background(), validCreateRequest())
	if err != nil {
		t.Fatalf("CreateOperatingSystem returned error: %v", err)
	}
	if created.ID != "os-1" || created.Status != "Pending" {
		t.Fatalf("unexpected response projection: %+v", created)
	}
	sites, _ := body["siteIds"].([]any)
	if len(sites) != 1 || sites[0] != testScreeningSiteID {
		t.Fatalf("siteIds = %v, want exactly the requested site", body["siteIds"])
	}
	if allow, ok := body["allowOverride"]; !ok || allow != false {
		t.Fatalf("allowOverride must be sent explicitly as false, got %v (present %t)", allow, ok)
	}
	if body["userData"] != "#cloud-config\n" || body["rootFsLabel"] != "cloudimg-rootfs" {
		t.Fatalf("body dropped fields: %v", body)
	}
	if _, present := body["imageAuthToken"]; present {
		t.Fatalf("imageAuthToken must be omitted when no credential is configured, got %v", body["imageAuthToken"])
	}
}

func TestCreateOperatingSystemConflictIsTyped(t *testing.T) {
	c := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
	})
	_, err := c.CreateOperatingSystem(context.Background(), validCreateRequest())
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
		writeJSON(t, w, map[string]any{"id": "os-1", "name": body["name"], "status": "Pending", "isActive": true})
	})

	result, err := runCreateScreeningOS(t, a, CreateScreeningOperatingSystemArgs{DataHall: "dh1", SiteID: testScreeningSiteID, CAPublicKey: testScreeningCAKey})
	if err != nil {
		t.Fatalf("activity returned error: %v", err)
	}
	if !result.Success || !result.Created || result.OperatingSystemID != "os-1" || result.Cluster != "dh1" || result.Status != "Pending" {
		t.Fatalf("unexpected result: %+v", result)
	}
	// The name and user data are derived, never supplied by the caller.
	if result.Name != "maestro-screening-3fa85f64" || body["name"] != result.Name {
		t.Fatalf("name = %q (body %v), want the digest derived name", result.Name, body["name"])
	}
	userData, _ := body["userData"].(string)
	if !strings.Contains(userData, "TrustedUserCAKeys /etc/ssh/ca.pub") || !strings.Contains(userData, testScreeningCAKeyCanonical()) {
		t.Fatalf("user data was not rendered from the CA key:\n%s", userData)
	}
	if body["imageSha"] != testScreeningImageSha || body["imageUrl"] != a.screeningImage.ImageURL {
		t.Fatalf("image fields not taken from config: %v", body)
	}
}

func TestCreateScreeningOperatingSystemActivityReportsConflict(t *testing.T) {
	a := screeningActivities(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
	})
	result, err := runCreateScreeningOS(t, a, CreateScreeningOperatingSystemArgs{DataHall: "dh1", SiteID: testScreeningSiteID, CAPublicKey: testScreeningCAKey})
	if err != nil {
		t.Fatalf("a conflict must not fail the activity, got %v", err)
	}
	if !result.Success || result.Created || result.Name != "maestro-screening-3fa85f64" || result.OperatingSystemID != "" {
		t.Fatalf("unexpected result: %+v", result)
	}
	if result.Error != "" {
		t.Fatalf("Error = %q, want empty when the definition already exists, since that is a success with Created false", result.Error)
	}
}

func TestOperatingSystemCreateRequestStringRedactsToken(t *testing.T) {
	r := validCreateRequest()
	r.ImageAuthType, r.ImageAuthToken = "bearer", "secret-token"
	rendered := fmt.Sprintf("%v %s", r, r)
	if strings.Contains(rendered, "secret-token") {
		t.Fatalf("credential leaked through String(): %s", rendered)
	}
	if !strings.Contains(rendered, "[redacted]") || !strings.Contains(rendered, r.Name) {
		t.Fatalf("String() should keep identity fields and mark the token, got %s", rendered)
	}
}

func TestCreateScreeningOperatingSystemActivitySendsImageCredential(t *testing.T) {
	tokenPath := filepath.Join(t.TempDir(), "image-token")
	if err := os.WriteFile(tokenPath, []byte("secret-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	a := screeningActivities(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		writeJSON(t, w, map[string]any{"id": "os-1", "name": body["name"]})
	})
	a.screeningImage.ImageAuthType = "bearer"
	a.screeningImage.ImageAuthTokenPath = tokenPath

	if _, err := runCreateScreeningOS(t, a, CreateScreeningOperatingSystemArgs{DataHall: "dh1", SiteID: testScreeningSiteID, CAPublicKey: testScreeningCAKey}); err != nil {
		t.Fatalf("activity returned error: %v", err)
	}
	if body["imageAuthType"] != "bearer" || body["imageAuthToken"] != "secret-token" {
		t.Fatalf("credential not read from file and trimmed: type=%v token=%v", body["imageAuthType"], body["imageAuthToken"])
	}
}

func TestCreateScreeningOperatingSystemActivityErrors(t *testing.T) {
	nonRetryable := func(t *testing.T, err error) {
		var appErr *temporal.ApplicationError
		if !errors.As(err, &appErr) || !appErr.NonRetryable() {
			t.Fatalf("error = %v, want a non-retryable application error", err)
		}
	}
	retryable := func(t *testing.T, err error) {
		var appErr *temporal.ApplicationError
		if err == nil || (errors.As(err, &appErr) && appErr.NonRetryable()) {
			t.Fatalf("error = %v, want a retryable error", err)
		}
	}
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) }
	}

	for name, tc := range map[string]struct {
		activities func(t *testing.T) *activities
		args       CreateScreeningOperatingSystemArgs
		wantErr    func(t *testing.T, err error)
		wantResult func(t *testing.T, r *CreateScreeningOperatingSystemResult)
	}{
		"image not configured": {
			activities: func(t *testing.T) *activities {
				a := screeningActivities(t, status(http.StatusCreated))
				a.screeningImage = ScreeningImageConfig{}
				return a
			},
			args:    CreateScreeningOperatingSystemArgs{DataHall: "dh1", SiteID: testScreeningSiteID, CAPublicKey: testScreeningCAKey},
			wantErr: nonRetryable,
		},
		"hall without site id": {
			activities: func(t *testing.T) *activities {
				a := screeningActivities(t, status(http.StatusCreated))
				a.halls[0].siteID = ""
				return a
			},
			args:    CreateScreeningOperatingSystemArgs{DataHall: "dh1", CAPublicKey: testScreeningCAKey},
			wantErr: nonRetryable,
		},
		"token file missing is retryable": {
			activities: func(t *testing.T) *activities {
				a := screeningActivities(t, status(http.StatusCreated))
				a.screeningImage.ImageAuthType = "bearer"
				a.screeningImage.ImageAuthTokenPath = filepath.Join(t.TempDir(), "absent")
				return a
			},
			args:    CreateScreeningOperatingSystemArgs{DataHall: "dh1", SiteID: testScreeningSiteID, CAPublicKey: testScreeningCAKey},
			wantErr: retryable,
		},
		"token file blank": {
			activities: func(t *testing.T) *activities {
				a := screeningActivities(t, status(http.StatusCreated))
				path := filepath.Join(t.TempDir(), "blank")
				if err := os.WriteFile(path, []byte(" \n"), 0o600); err != nil {
					t.Fatal(err)
				}
				a.screeningImage.ImageAuthType = "bearer"
				a.screeningImage.ImageAuthTokenPath = path
				return a
			},
			args:    CreateScreeningOperatingSystemArgs{DataHall: "dh1", SiteID: testScreeningSiteID, CAPublicKey: testScreeningCAKey},
			wantErr: nonRetryable,
		},
		"site id not a uuid": {
			activities: func(t *testing.T) *activities {
				a := screeningActivities(t, status(http.StatusCreated))
				a.halls[0].siteID = ""
				return a
			},
			args:    CreateScreeningOperatingSystemArgs{DataHall: "dh1", SiteID: "site-1", CAPublicKey: testScreeningCAKey},
			wantErr: nonRetryable,
		},
		"bad ca key": {
			activities: func(t *testing.T) *activities { return screeningActivities(t, status(http.StatusCreated)) },
			args:       CreateScreeningOperatingSystemArgs{DataHall: "dh1", SiteID: testScreeningSiteID, CAPublicKey: "ssh-rsa notbase64"},
			wantErr:    nonRetryable,
		},
		"forbidden": {
			activities: func(t *testing.T) *activities { return screeningActivities(t, status(http.StatusForbidden)) },
			args:       CreateScreeningOperatingSystemArgs{DataHall: "dh1", SiteID: testScreeningSiteID, CAPublicKey: testScreeningCAKey},
			wantErr:    nonRetryable,
		},
		"server error": {
			activities: func(t *testing.T) *activities { return screeningActivities(t, status(http.StatusInternalServerError)) },
			args:       CreateScreeningOperatingSystemArgs{DataHall: "dh1", SiteID: testScreeningSiteID, CAPublicKey: testScreeningCAKey},
			wantErr:    retryable,
		},
		"unknown data hall": {
			activities: func(t *testing.T) *activities { return screeningActivities(t, status(http.StatusCreated)) },
			args:       CreateScreeningOperatingSystemArgs{DataHall: "dh99", CAPublicKey: testScreeningCAKey},
			wantErr:    nonRetryable,
		},
		"data hall omitted with several halls": {
			activities: func(t *testing.T) *activities {
				a := screeningActivities(t, status(http.StatusCreated))
				a.halls = append(a.halls, dataHallEntry{cluster: "dh2", siteID: testScreeningSiteID, client: a.halls[0].client})
				return a
			},
			args:    CreateScreeningOperatingSystemArgs{SiteID: testScreeningSiteID, CAPublicKey: testScreeningCAKey},
			wantErr: nonRetryable,
		},
	} {
		t.Run(name, func(t *testing.T) {
			result, err := runCreateScreeningOS(t, tc.activities(t), tc.args)
			if tc.wantErr != nil {
				tc.wantErr(t, err)
				return
			}
			if err != nil {
				t.Fatalf("activity returned error: %v", err)
			}
			tc.wantResult(t, result)
		})
	}
}
