// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package objectstore

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/neilotoole/slogt"
)

func TestS3WebIdentityUploadAndTokenRotation(t *testing.T) {
	setWebIdentityTestEnv(t)
	const (
		roleARN      = "arn:aws:iam::123456789012:role/result-writer"
		initialJWT   = "initial-workload-jwt"
		rotatedJWT   = "rotated-workload-jwt"
		initialKeyID = "ASIAWEBIDENTITY1"
		rotatedKeyID = "ASIAWEBIDENTITY2"
		payload      = `{"result":"passed"}`
	)
	start := time.Now().UTC().Truncate(time.Second)
	var mu sync.Mutex
	var exchangedJWTs []string
	stsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse STS request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if got := r.PostForm.Get("Action"); got != "AssumeRoleWithWebIdentity" {
			t.Errorf("STS action = %q, want AssumeRoleWithWebIdentity", got)
		}
		if got := r.PostForm.Get("RoleArn"); got != roleARN {
			t.Errorf("STS role = %q, want %q", got, roleARN)
		}
		if got := r.PostForm.Get("RoleSessionName"); got != "nro-session" {
			t.Errorf("STS session name = %q, want nro-session", got)
		}
		if r.PostForm.Has("DurationSeconds") {
			t.Errorf("STS DurationSeconds = %q, want omitted with default configuration", r.PostForm.Get("DurationSeconds"))
		}
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("Web Identity exchange included Authorization header %q", got)
		}
		if got := r.Header.Get("X-Amz-Security-Token"); got != "" {
			t.Errorf("Web Identity exchange included ambient session token %q", got)
		}
		token := r.PostForm.Get("WebIdentityToken")
		keyID := initialKeyID
		expires := start.Add(time.Hour)
		if token == rotatedJWT {
			keyID = rotatedKeyID
			expires = start.Add(80 * time.Minute)
		} else if token != initialJWT {
			t.Errorf("unexpected Web Identity token %q", token)
		}
		mu.Lock()
		exchangedJWTs = append(exchangedJWTs, token)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/xml")
		fmt.Fprintf(w, `<AssumeRoleWithWebIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/">
  <AssumeRoleWithWebIdentityResult>
    <Credentials>
      <AccessKeyId>%s</AccessKeyId>
      <SecretAccessKey>temporary-test-secret</SecretAccessKey>
      <SessionToken>session-%s</SessionToken>
      <Expiration>%s</Expiration>
    </Credentials>
  </AssumeRoleWithWebIdentityResult>
</AssumeRoleWithWebIdentityResponse>`, keyID, keyID, expires.Format(time.RFC3339))
	}))
	defer stsServer.Close()
	t.Setenv("AWS_ENDPOINT_URL_STS", stsServer.URL)

	var s3Headers []http.Header
	var uploadedBodies []string
	s3Server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read S3 request: %v", err)
		}
		mu.Lock()
		s3Headers = append(s3Headers, r.Header.Clone())
		if r.Method == http.MethodPut {
			uploadedBodies = append(uploadedBodies, string(body))
		}
		mu.Unlock()
		if r.URL.Path != "/bucket/result.json" {
			t.Errorf("S3 path = %q, want /bucket/result.json", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/xml")
		switch {
		case r.Method == http.MethodPost && r.URL.Query().Has("uploads"):
			io.WriteString(w, `<InitiateMultipartUploadResult><Bucket>bucket</Bucket><Key>result.json</Key><UploadId>upload-id</UploadId></InitiateMultipartUploadResult>`)
		case r.Method == http.MethodPut && r.URL.Query().Get("uploadId") == "upload-id":
			w.Header().Set("ETag", `"test-part"`)
		case r.Method == http.MethodPost && r.URL.Query().Get("uploadId") == "upload-id":
			io.WriteString(w, `<CompleteMultipartUploadResult><Bucket>bucket</Bucket><Key>result.json</Key><ETag>"test-object"</ETag></CompleteMultipartUploadResult>`)
		default:
			t.Errorf("unexpected S3 request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer s3Server.Close()

	tokenPath := filepath.Join(t.TempDir(), "jwt_svid")
	writeWebIdentityTestToken(t, tokenPath, initialJWT)
	provider, err := newS3ObjectStoreProviderFromConfig(context.Background(), &ModuleConfig{
		BucketName:                  "bucket",
		BaseEndpoint:                s3Server.URL,
		Region:                      "us-east-2",
		RoleArn:                     roleARN,
		WebIdentityTokenFile:        tokenPath,
		DisableIntegrityProtections: true,
	})
	if err != nil {
		t.Fatalf("create provider: %v", err)
	}
	s3Provider := provider.(*s3ObjectStoreProvider)
	client := s3Provider.s3Client.(*s3.Client)
	cache, ok := client.Options().Credentials.(*webIdentityCredentialsCache)
	if !ok {
		t.Fatalf("S3 credentials = %T, want *webIdentityCredentialsCache", client.Options().Credentials)
	}
	now := start
	cache.now = func() time.Time { return now }

	upload := func(phase, wantKeyID string) {
		t.Helper()
		if err := provider.Upload(context.Background(), "bucket", "result.json", io.NopCloser(strings.NewReader(payload))); err != nil {
			t.Fatalf("upload %s: %v", phase, err)
		}

		mu.Lock()
		headers, bodies := s3Headers, uploadedBodies
		s3Headers, uploadedBodies = nil, nil
		mu.Unlock()
		if len(headers) == 0 {
			t.Fatalf("upload %s made no S3 requests", phase)
		}
		if got := strings.Join(bodies, ""); got != payload {
			t.Errorf("upload %s body = %q, want %q", phase, got, payload)
		}
		for i, header := range headers {
			if got := header.Get("Authorization"); !strings.Contains(got, "Credential="+wantKeyID+"/") {
				t.Errorf("upload %s S3 request %d Authorization = %q, want exchanged key %q", phase, i, got, wantKeyID)
			}
			if got := header.Get("X-Amz-Security-Token"); got != "session-"+wantKeyID {
				t.Errorf("upload %s S3 request %d session token = %q, want session-%s", phase, i, got, wantKeyID)
			}
			for _, values := range header {
				for _, value := range values {
					if strings.Contains(value, initialJWT) || strings.Contains(value, rotatedJWT) {
						t.Errorf("upload %s S3 request %d leaked JWT in headers", phase, i)
					}
				}
			}
		}
	}

	mu.Lock()
	initialExchanges := len(exchangedJWTs)
	mu.Unlock()
	if initialExchanges != 0 {
		t.Fatal("provider construction contacted STS before an upload")
	}
	upload("with initial token", initialKeyID)

	writeWebIdentityTestToken(t, tokenPath, rotatedJWT)
	now = start.Add(20*time.Minute - time.Second)
	upload("before refresh", initialKeyID)
	mu.Lock()
	cachedExchanges := len(exchangedJWTs)
	mu.Unlock()
	if cachedExchanges != 1 {
		t.Fatalf("STS exchanges after two uploads = %d, want one cached exchange", cachedExchanges)
	}

	now = start.Add(20 * time.Minute)
	upload("at refresh", rotatedKeyID)

	mu.Lock()
	defer mu.Unlock()
	if len(exchangedJWTs) != 2 || exchangedJWTs[0] != initialJWT || exchangedJWTs[1] != rotatedJWT {
		t.Errorf("STS exchanged JWTs = %v, want initial then rotated token", exchangedJWTs)
	}
}

func TestS3WebIdentityFailureDoesNotUseAmbientCredentials(t *testing.T) {
	for _, missingToken := range []bool{true, false} {
		name := "STS rejects token"
		if missingToken {
			name = "missing token file"
		}
		t.Run(name, func(t *testing.T) {
			setWebIdentityTestEnv(t)
			var mu sync.Mutex
			var stsRequests, s3Requests int
			stsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				stsRequests++
				mu.Unlock()
				w.Header().Set("Content-Type", "text/xml")
				w.WriteHeader(http.StatusForbidden)
				io.WriteString(w, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>AccessDenied</Code><Message>test token rejected</Message></Error></ErrorResponse>`)
			}))
			defer stsServer.Close()
			t.Setenv("AWS_ENDPOINT_URL_STS", stsServer.URL)
			s3Server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				s3Requests++
				mu.Unlock()
				w.WriteHeader(http.StatusNoContent)
			}))
			defer s3Server.Close()
			tokenPath := filepath.Join(t.TempDir(), "jwt_svid")
			if !missingToken {
				writeWebIdentityTestToken(t, tokenPath, "rejected-workload-jwt")
			}
			provider, err := newS3ObjectStoreProviderFromConfig(context.Background(), &ModuleConfig{
				BucketName:           "bucket",
				BaseEndpoint:         s3Server.URL,
				Region:               "us-east-2",
				RoleArn:              "arn:aws:iam::123456789012:role/result-writer",
				WebIdentityTokenFile: tokenPath,
			})
			if err != nil {
				t.Fatalf("create lazy credentials provider: %v", err)
			}
			err = provider.Upload(context.Background(), "bucket", "result.json", io.NopCloser(strings.NewReader("result")))
			if err == nil {
				t.Fatal("upload succeeded without usable Web Identity credentials")
			}
			if missingToken && !strings.Contains(err.Error(), tokenPath) {
				t.Errorf("missing-token error = %v, want the failed token path", err)
			}
			if !missingToken && !strings.Contains(err.Error(), "AccessDenied") {
				t.Errorf("STS rejection error = %v, want AccessDenied", err)
			}
			mu.Lock()
			defer mu.Unlock()
			wantSTSRequests := 1
			if missingToken {
				wantSTSRequests = 0
			}
			if stsRequests != wantSTSRequests || s3Requests != 0 {
				t.Errorf("requests: STS=%d S3=%d, want STS=%d S3=0", stsRequests, s3Requests, wantSTSRequests)
			}
		})
	}
}

func TestS3WebIdentityInitializationIgnoresAmbientIdentity(t *testing.T) {
	setWebIdentityTestEnv(t)
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_WEB_IDENTITY_TOKEN_FILE", filepath.Join(t.TempDir(), "unrelated-token"))
	t.Setenv("AWS_ROLE_ARN", "")

	var mu sync.Mutex
	var stsRequests int
	stsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		stsRequests++
		mu.Unlock()
		w.WriteHeader(http.StatusForbidden)
	}))
	defer stsServer.Close()
	t.Setenv("AWS_ENDPOINT_URL_STS", stsServer.URL)

	tokenPath := filepath.Join(t.TempDir(), "jwt_svid")
	writeWebIdentityTestToken(t, tokenPath, "module-workload-jwt")
	provider, err := newS3ObjectStoreProviderFromConfig(context.Background(), &ModuleConfig{
		BucketName:           "bucket",
		BaseEndpoint:         "http://localhost:0",
		Region:               "us-east-2",
		RoleArn:              "arn:aws:iam::123456789012:role/result-writer",
		WebIdentityTokenFile: tokenPath,
	})
	if err != nil {
		t.Fatalf("module-scoped identity initialization used incomplete ambient identity: %v", err)
	}
	if provider == nil {
		t.Fatal("provider is nil")
	}
	mu.Lock()
	defer mu.Unlock()
	if stsRequests != 0 {
		t.Fatalf("provider initialization made %d STS requests, want none", stsRequests)
	}
}

func TestS3WebIdentityPresignLifetime(t *testing.T) {
	tests := []struct {
		name            string
		session         time.Duration
		allowedPresign  time.Duration
		rejectedPresign time.Duration
	}{
		{"requested duration granted", 2 * time.Hour, time.Hour, 3 * time.Hour},
		{"granted session is shorter than requested", 20 * time.Minute, 10 * time.Minute, time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testS3WebIdentityPresignLifetime(t, tt.session, tt.allowedPresign, tt.rejectedPresign)
		})
	}
}

func testS3WebIdentityPresignLifetime(t *testing.T, session, duration, rejectedPresign time.Duration) {
	t.Helper()
	setWebIdentityTestEnv(t)
	const sessionToken = "web-identity-test-session"
	var mu sync.Mutex
	var exchanges int
	stsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse STS request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if got := r.PostForm.Get("DurationSeconds"); got != "7200" {
			t.Errorf("STS DurationSeconds = %q, want 7200", got)
		}
		mu.Lock()
		exchanges++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprintf(w, `<AssumeRoleWithWebIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/">
  <AssumeRoleWithWebIdentityResult><Credentials>
    <AccessKeyId>ASIAWEBIDENTITY1</AccessKeyId>
    <SecretAccessKey>web-identity-test-secret</SecretAccessKey>
    <SessionToken>%s</SessionToken>
    <Expiration>%s</Expiration>
  </Credentials></AssumeRoleWithWebIdentityResult>
</AssumeRoleWithWebIdentityResponse>`, sessionToken, time.Now().Add(session).UTC().Format(time.RFC3339))
	}))
	defer stsServer.Close()
	t.Setenv("AWS_ENDPOINT_URL_STS", stsServer.URL)

	tokenPath := filepath.Join(t.TempDir(), "jwt_svid")
	writeWebIdentityTestToken(t, tokenPath, "workload-jwt")
	ctx := t.Context()
	provider, err := newS3ObjectStoreProviderFromConfig(ctx, &ModuleConfig{
		BucketName:                 "bucket",
		BaseEndpoint:               "https://s3.example.invalid",
		Region:                     "us-east-2",
		RoleArn:                    "arn:aws:iam::123456789012:role/result-writer",
		WebIdentityTokenFile:       tokenPath,
		WebIdentitySessionDuration: 2 * time.Hour,
	})
	assertNoErr(t, err)
	logger := slogt.New(t)

	request, err := provider.CreateReadOnlyPresignedURL(ctx, "bucket", "result.json", duration, logger)
	assertNoErr(t, err)
	readURL, err := url.Parse(request.URL)
	assertNoErr(t, err)
	if query := readURL.Query(); query.Get("X-Amz-Expires") != fmt.Sprintf("%d", duration/time.Second) || query.Get("X-Amz-Security-Token") != sessionToken {
		t.Fatal("GET signature did not preserve the requested duration and STS session")
	}

	post, err := provider.CreateWritePresignedPost(ctx, "bucket", "uploads/", duration, logger)
	assertNoErr(t, err)
	if post.Fields["X-Amz-Security-Token"] != sessionToken {
		t.Fatal("POST signature did not use the STS session")
	}
	policyJSON, err := base64.StdEncoding.DecodeString(post.Fields["policy"])
	assertNoErr(t, err)
	var policy struct {
		Expiration time.Time `json:"expiration"`
	}
	assertNoErr(t, json.Unmarshal(policyJSON, &policy))
	signingTime, err := time.Parse("20060102T150405Z", post.Fields["X-Amz-Date"])
	assertNoErr(t, err)
	if got := policy.Expiration.Truncate(time.Second).Sub(signingTime); got != duration {
		t.Errorf("POST policy duration = %s, want %s", got, duration)
	}

	for _, tooLong := range []time.Duration{rejectedPresign, MaxPresignedDuration} {
		request, err := provider.CreateReadOnlyPresignedURL(ctx, "bucket", "result.json", tooLong, logger)
		if request != nil || !errors.Is(err, errWebIdentityPresignExpiry) {
			t.Errorf("GET with duration %s = (request returned: %t, %v), want expiry error", tooLong, request != nil, err)
		}
		post, err := provider.CreateWritePresignedPost(ctx, "bucket", "uploads/", tooLong, logger)
		if post != nil || !errors.Is(err, errWebIdentityPresignExpiry) {
			t.Errorf("POST with duration %s = (form returned: %t, %v), want expiry error", tooLong, post != nil, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if exchanges != 3 {
		t.Errorf("STS exchanges = %d, want one initial exchange and one refresh each for the rejected GET and POST", exchanges)
	}
}

func TestS3WebIdentityPresignRefreshesShortCachedSession(t *testing.T) {
	const duration = 50 * time.Minute
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		t.Run(method, func(t *testing.T) {
			now := time.Now()
			start := now.Add(-19*time.Minute - 59*time.Second)
			cacheTime := start
			exchanges := 0
			cache := &webIdentityCredentialsCache{
				now: func() time.Time { return cacheTime },
				provider: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
					exchanges++
					return aws.Credentials{
						AccessKeyID:     fmt.Sprintf("ASIAWEBIDENTITY%d", exchanges),
						SecretAccessKey: "web-identity-test-secret",
						SessionToken:    fmt.Sprintf("web-identity-test-session-%d", exchanges),
						Source:          stscreds.WebIdentityProviderName,
						CanExpire:       true,
						Expires:         cacheTime.Add(time.Hour),
					}, nil
				}),
			}
			ctx := t.Context()
			_, err := cache.Retrieve(ctx)
			assertNoErr(t, err)
			cacheTime = now

			client := s3.New(s3.Options{Region: "us-east-2", Credentials: cache})
			provider := newS3ObjectStoreProvider(client, s3.NewPresignClient(client))
			logger := slogt.New(t)
			var sessionToken string
			if method == http.MethodGet {
				request, err := provider.CreateReadOnlyPresignedURL(ctx, "test-bucket", "result.json", duration, logger)
				assertNoErr(t, err)
				readURL, err := url.Parse(request.URL)
				assertNoErr(t, err)
				sessionToken = readURL.Query().Get("X-Amz-Security-Token")
			} else {
				post, err := provider.CreateWritePresignedPost(ctx, "test-bucket", "uploads/", duration, logger)
				assertNoErr(t, err)
				sessionToken = post.Fields["X-Amz-Security-Token"]
			}
			if exchanges != 2 || sessionToken != "web-identity-test-session-2" {
				t.Fatalf("presign used session %q after %d STS exchanges, want the second session", sessionToken, exchanges)
			}
		})
	}
}

func setWebIdentityTestEnv(t *testing.T) {
	t.Helper()
	configPath := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(configPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_CONFIG_FILE", configPath)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", configPath)
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_DEFAULT_PROFILE", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_ACCESS_KEY_ID", "AMBIENTKEY")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "ambient-test-secret")
	t.Setenv("AWS_SESSION_TOKEN", "ambient-test-session")
}

func writeWebIdentityTestToken(t *testing.T, path, token string) {
	t.Helper()
	if err := os.WriteFile(path+".next", []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".next", path); err != nil {
		t.Fatal(err)
	}
}
