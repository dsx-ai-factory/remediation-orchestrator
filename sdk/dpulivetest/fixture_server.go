// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package dpulivetest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	nicopb "github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

// ServeFixture keeps injection infrastructure outside the deployment being
// disrupted. Startup requires explicit endpoints, credentials and target scope.
func ServeFixture(ctx context.Context, cfg Config) error {
	if err := cfg.Validate(time.Now()); err != nil {
		return err
	}
	if err := cfg.Fixture.validate(); err != nil {
		return err
	}
	if imageDigest(cfg.DeploymentRevision) != cfg.DeploymentRevision {
		return errors.New("built-in fixture requires deployment_revision as the pinned sha256 image digest")
	}
	for _, tc := range cfg.Cases {
		if tc.DataHall != cfg.Fixture.DataHall {
			return errors.New("each fixture serves one approved data hall")
		}
	}
	token := os.Getenv(cfg.Fixture.ControlTokenEnv)
	if len(token) < 32 {
		return errors.New("fixture control token must have at least 32 characters")
	}
	cert, err := tls.LoadX509KeyPair(cfg.Fixture.ServerTLS.Certificate, cfg.Fixture.ServerTLS.Key)
	if err != nil {
		return err
	}
	ca, err := os.ReadFile(cfg.Fixture.ClientCA)
	if err != nil {
		return err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return errors.New("invalid fixture client CA")
	}
	secure := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert}
	secure.VerifyConnection = func(state tls.ConnectionState) error { return verifyFixturePeer(cfg.Fixture, state) }
	ordinary := secure.Clone()
	ordinary.VerifyConnection = nil
	ordinary.ClientAuth = tls.NoClientCert
	core, closeCore, err := dialFixtureCore(cfg)
	if err != nil {
		return err
	}
	defer closeCore()
	f := newFixture(cfg, core)
	if err = f.configureHTTP(); err != nil {
		return err
	}
	if err = f.loadJournal(); err != nil {
		return err
	}
	listeners := []net.Listener{}
	defer func() {
		for _, listener := range listeners {
			_ = listener.Close()
		}
	}()
	for _, address := range []string{cfg.Fixture.RESTListen, cfg.Fixture.GRPCListen, cfg.Fixture.MQTTListen, cfg.Fixture.ControlListen} {
		listener, listenErr := net.Listen("tcp", address)
		if listenErr != nil {
			return listenErr
		}
		listeners = append(listeners, listener)
	}
	rest := &http.Server{Handler: http.HandlerFunc(f.serveREST), ReadHeaderTimeout: 10 * time.Second}
	control := &http.Server{Handler: http.HandlerFunc(f.control(token)), ReadHeaderTimeout: 10 * time.Second}
	admin := grpc.NewServer(grpc.Creds(credentials.NewTLS(secure)))
	nicopb.RegisterForgeServer(admin, &fixtureCore{f: f})
	defer rest.Close()
	defer control.Close()
	defer admin.Stop()
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	errs := make(chan error, 4)
	go func() { errs <- rest.Serve(tls.NewListener(listeners[0], ordinary)) }()
	go func() { errs <- admin.Serve(listeners[1]) }()
	go func() { errs <- f.relay.serve(runCtx, tls.NewListener(listeners[2], ordinary)) }()
	go func() { errs <- control.Serve(tls.NewListener(listeners[3], secure)) }()
	select {
	case <-ctx.Done():
		return nil
	case err = <-errs:
		return err
	}
}

func (f *fixture) control(token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/operation" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "fixture control authentication failed", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024*1024)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var request AdapterRequest
		if decoder.Decode(&request) != nil {
			http.Error(w, "invalid fixture request", http.StatusBadRequest)
			return
		}
		var extra any
		if decoder.Decode(&extra) != io.EOF {
			http.Error(w, "trailing fixture request", http.StatusBadRequest)
			return
		}
		snapshot, err := f.operation(r.Context(), request)
		if err != nil {
			slog.ErrorContext(r.Context(), "fixture operation failed", "operation", request.Operation, "error", err)
			http.Error(w, "fixture operation failed; inspect private operator diagnostics", http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(snapshot)
	}
}

// SiteAdapter uses the built-in control service, so environment owners configure
// approved interfaces rather than supplying an unwritten executable.
func SiteAdapter(ctx context.Context, cfg Config, input io.Reader, output io.Writer) error {
	if err := cfg.Fixture.validate(); err != nil {
		return err
	}
	decoder := json.NewDecoder(io.LimitReader(input, 1024*1024))
	decoder.DisallowUnknownFields()
	var request AdapterRequest
	if err := decoder.Decode(&request); err != nil {
		return errors.New("invalid adapter request")
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return errors.New("trailing adapter request")
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return err
	}
	tlsConfig, err := loadTLS(cfg.Fixture.ControlTLS)
	if err != nil {
		return err
	}
	if tlsConfig == nil || len(tlsConfig.Certificates) == 0 {
		return errors.New("fixture adapter requires control mTLS")
	}
	token := os.Getenv(cfg.Fixture.ControlTokenEnv)
	if len(token) < 32 {
		return errors.New("fixture control token unavailable")
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsConfig}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(cfg.Fixture.ControlURL, "/")+"/operation", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	response, err := client.Do(r)
	if err != nil {
		return errors.New("fixture control connection failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return errors.New("fixture control operation failed")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 1024*1024+1))
	if err != nil || len(body) > 1024*1024 {
		return errors.New("invalid fixture control response")
	}
	if _, err = output.Write(body); err != nil {
		return err
	}
	return nil
}

// CleanupFixture restores journaled test infrastructure after interruption; it
// does not retry hardware actions or remove the durable recovery reservation.
func CleanupFixture(ctx context.Context, cfg Config, tc Case, output io.Writer) error {
	raw, err := json.Marshal(AdapterRequest{Operation: "cleanup", Case: tc})
	if err != nil {
		return err
	}
	cleanupCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	return SiteAdapter(cleanupCtx, cfg, bytes.NewReader(raw), output)
}

func verifyFixturePeer(cfg FixtureConfig, state tls.ConnectionState) error {
	if len(state.PeerCertificates) == 0 {
		return errors.New("fixture requires an approved client certificate")
	}
	fingerprint := sha256.Sum256(state.PeerCertificates[0].Raw)
	for _, allowed := range cfg.ClientCertificateSHA256 {
		raw, err := hex.DecodeString(allowed)
		if err == nil && subtle.ConstantTimeCompare(raw, fingerprint[:]) == 1 {
			return nil
		}
	}
	return errors.New("fixture client certificate is outside the approved test deployment")
}
