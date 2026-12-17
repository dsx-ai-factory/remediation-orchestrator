// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Command agent keeps NICo credentials and data-hall connectivity out of the
// CSC Remediation Orchestrator process.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	otelprometheus "go.opentelemetry.io/otel/exporters/prometheus"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/exemplar"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/agentrelay"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/agentrelay/callhome"
	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/sdk/agentrelay/callhome/v1"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/ssaauth"
)

type config struct {
	listeners listenerConfig
	nicoREST  nicoRESTConfig
	nicoGRPC  nicoGRPCConfig
	tunnel    tunnelConfig
	callHome  callHomeConfig
}

type callHomeConfig struct {
	address         string
	authority       string
	siteID          string
	agentInstanceID string
	clientCertPath  string
	clientKeyPath   string
	rootCAPath      string
	initialBackoff  time.Duration
	maxBackoff      time.Duration
}

func (c callHomeConfig) Validate() error {
	if c.address == "" {
		return nil
	}
	switch {
	case c.siteID == "":
		return errors.New("site ID is required when call-home is enabled")
	case c.agentInstanceID == "":
		return errors.New("Agent instance ID is required when call-home is enabled")
	case c.clientCertPath == "":
		return errors.New("Maestro client certificate path is required when call-home is enabled")
	case c.clientKeyPath == "":
		return errors.New("Maestro client private key path is required when call-home is enabled")
	case c.rootCAPath == "":
		return errors.New("Maestro root CA path is required when call-home is enabled")
	case c.initialBackoff <= 0:
		return errors.New("initial Maestro reconnect backoff must be positive")
	case c.maxBackoff < c.initialBackoff:
		return errors.New("maximum Maestro reconnect backoff must not be less than the initial backoff")
	default:
		return nil
	}
}

type tunnelConfig struct {
	allowedCIDRs  string
	allowedPorts  string
	maxConcurrent int
}

type listenerConfig struct {
	restAddress    string
	grpcAddress    string
	metricsAddress string
	healthAddress  string
	serverTLS      serverTLSFiles
}

type serverTLSFiles struct {
	certPath     string
	keyPath      string
	clientCAPath string
}

type nicoRESTConfig struct {
	baseURL string
	ssa     ssaConfig
}

type ssaConfig struct {
	tokenURL         string
	clientID         string
	clientSecretPath string
	scope            string
}

type nicoGRPCConfig struct {
	address        string
	authority      string
	clientCertPath string
	clientKeyPath  string
	rootCAPath     string
}

type restServerErrorWriter struct {
	logger  *slog.Logger
	metrics *agentrelay.Metrics
}

func (w *restServerErrorWriter) Write(message []byte) (int, error) {
	text := strings.TrimSpace(string(message))
	if strings.Contains(text, "TLS handshake error") {
		w.metrics.RecordMTLSHandshakeFailure("rest")
	}
	w.logger.Warn("agent REST server error", slog.String("message", text))
	return len(message), nil
}

type observedTransportCredentials struct {
	credentials.TransportCredentials
	metrics *agentrelay.Metrics
}

func (c observedTransportCredentials) ServerHandshake(connection net.Conn) (net.Conn, credentials.AuthInfo, error) {
	secured, authInfo, err := c.TransportCredentials.ServerHandshake(connection)
	if err != nil {
		c.metrics.RecordMTLSHandshakeFailure("grpc")
	}
	return secured, authInfo, err
}

func (c observedTransportCredentials) Clone() credentials.TransportCredentials {
	return observedTransportCredentials{
		TransportCredentials: c.TransportCredentials.Clone(),
		metrics:              c.metrics,
	}
}

func main() {
	cfg := config{}
	flags := flag.NewFlagSet("agent", flag.ExitOnError)
	flags.StringVar(&cfg.listeners.restAddress, "listen-address", ":8443", "TLS listen address")
	flags.StringVar(&cfg.listeners.grpcAddress, "grpc-listen-address", ":9443", "gRPC TLS listen address")
	flags.StringVar(&cfg.listeners.metricsAddress, "metrics-listen-address", ":9090", "Prometheus metrics listen address")
	flags.StringVar(&cfg.listeners.healthAddress, "health-listen-address", ":8080", "Health listen address")
	flags.StringVar(&cfg.nicoREST.baseURL, "nico-rest-base-url", "", "Local NICo REST base URL")
	flags.StringVar(&cfg.nicoGRPC.address, "nico-grpc-address", "", "Local NICo gRPC address")
	flags.StringVar(&cfg.nicoGRPC.authority, "nico-grpc-authority", "", "TLS server name for local NICo gRPC")
	flags.StringVar(&cfg.nicoGRPC.clientCertPath, "nico-grpc-client-cert-path", "", "Path to the Agent's NICo gRPC client certificate")
	flags.StringVar(&cfg.nicoGRPC.clientKeyPath, "nico-grpc-client-key-path", "", "Path to the Agent's NICo gRPC client private key")
	flags.StringVar(&cfg.nicoGRPC.rootCAPath, "nico-grpc-root-ca-path", "", "CA bundle used to verify local NICo gRPC")
	flags.StringVar(&cfg.nicoREST.ssa.tokenURL, "ssa-token-url", "", "OAuth client-credentials token URL for local NICo")
	flags.StringVar(&cfg.nicoREST.ssa.clientID, "ssa-client-id", "", "OAuth client ID for local NICo")
	flags.StringVar(&cfg.nicoREST.ssa.clientSecretPath, "ssa-client-secret-path", "", "Path to the OAuth client secret for local NICo")
	flags.StringVar(&cfg.nicoREST.ssa.scope, "ssa-scope", "carbide", "OAuth scope for local NICo")
	flags.StringVar(&cfg.listeners.serverTLS.certPath, "tls-cert-path", "", "TLS server certificate path")
	flags.StringVar(&cfg.listeners.serverTLS.keyPath, "tls-key-path", "", "TLS server private key path")
	flags.StringVar(&cfg.listeners.serverTLS.clientCAPath, "client-ca-path", "", "CA bundle used to verify relay clients")
	flags.StringVar(&cfg.tunnel.allowedCIDRs, "ssh-tunnel-allowed-cidrs", "", "Comma-separated CIDRs the SSH tunnel may dial; empty disables the tunnel")
	flags.StringVar(&cfg.tunnel.allowedPorts, "ssh-tunnel-allowed-ports", "22", "Comma-separated ports the SSH tunnel may dial")
	flags.IntVar(&cfg.tunnel.maxConcurrent, "ssh-tunnel-max-concurrent", 64, "Maximum number of concurrent SSH tunnels")
	flags.StringVar(&cfg.callHome.address, "maestro-address", "", "Remediation Orchestrator gRPC address; empty disables call-home")
	flags.StringVar(&cfg.callHome.authority, "maestro-authority", "", "TLS server name for the Remediation Orchestrator gRPC endpoint")
	flags.StringVar(&cfg.callHome.siteID, "site-id", "", "Stable site identity registered with Remediation Orchestrator")
	flags.StringVar(&cfg.callHome.agentInstanceID, "agent-instance-id", "", "Unique identity for this Agent instance")
	flags.StringVar(&cfg.callHome.clientCertPath, "maestro-client-cert-path", "", "Path to the Agent's Remediation Orchestrator client certificate")
	flags.StringVar(&cfg.callHome.clientKeyPath, "maestro-client-key-path", "", "Path to the Agent's Remediation Orchestrator client private key")
	flags.StringVar(&cfg.callHome.rootCAPath, "maestro-root-ca-path", "", "CA bundle used to verify the Remediation Orchestrator gRPC server")
	flags.DurationVar(&cfg.callHome.initialBackoff, "maestro-reconnect-initial-backoff", time.Second, "Initial Remediation Orchestrator reconnect backoff")
	flags.DurationVar(&cfg.callHome.maxBackoff, "maestro-reconnect-max-backoff", 30*time.Second, "Maximum Remediation Orchestrator reconnect backoff")
	flags.Parse(os.Args[1:])

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(context.Background(), cfg, logger); err != nil {
		logger.Error("agent stopped", slog.Any("error", err))
		os.Exit(1)
	}
}

func run(ctx context.Context, cfg config, logger *slog.Logger) (runErr error) {
	metricsRegistry := prometheus.NewRegistry()
	metricsExporter, err := otelprometheus.New(otelprometheus.WithRegisterer(metricsRegistry))
	if err != nil {
		return fmt.Errorf("create Prometheus exporter: %w", err)
	}
	// Disable metric exemplars: OTel's default TraceBasedFilter allocates a
	// per-series reservoir sized to GOMAXPROCS even when no traces are configured.
	meterProvider := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(metricsExporter),
		sdkmetric.WithExemplarFilter(exemplar.AlwaysOffFilter),
	)
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if shutdownErr := meterProvider.Shutdown(shutdownCtx); shutdownErr != nil {
			runErr = errors.Join(runErr, fmt.Errorf("shut down meter provider: %w", shutdownErr))
		}
	}()
	relayMetrics, err := agentrelay.NewMetrics(meterProvider)
	if err != nil {
		return fmt.Errorf("create relay metrics: %w", err)
	}
	tokens, err := ssaauth.NewTokenSource(ssaauth.Config{
		TokenURL:         cfg.nicoREST.ssa.tokenURL,
		ClientID:         cfg.nicoREST.ssa.clientID,
		ClientSecretPath: cfg.nicoREST.ssa.clientSecretPath,
		Scope:            cfg.nicoREST.ssa.scope,
	})
	if err != nil {
		return fmt.Errorf("create local nico token source: %w", err)
	}
	restExecutor, err := agentrelay.NewRESTExecutor(agentrelay.RESTConfig{
		NICoBaseURL: cfg.nicoREST.baseURL,
		Tokens:      tokens,
		Metrics:     relayMetrics,
	})
	if err != nil {
		return fmt.Errorf("create nico REST executor: %w", err)
	}
	handler, err := agentrelay.NewRESTHandler(restExecutor, logger, relayMetrics)
	if err != nil {
		return fmt.Errorf("create nico REST relay: %w", err)
	}
	tlsConfig, err := serverTLSConfig(
		cfg.listeners.serverTLS.certPath,
		cfg.listeners.serverTLS.keyPath,
		cfg.listeners.serverTLS.clientCAPath,
	)
	if err != nil {
		return err
	}

	restServer := &http.Server{
		Addr:              cfg.listeners.restAddress,
		Handler:           handler,
		TLSConfig:         tlsConfig,
		ErrorLog:          log.New(&restServerErrorWriter{logger: logger, metrics: relayMetrics}, "", 0),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
	}
	metricsMux := http.NewServeMux()
	metricsMux.Handle("GET /metrics", promhttp.HandlerFor(metricsRegistry, promhttp.HandlerOpts{}))
	metricsServer := &http.Server{
		Addr:              cfg.listeners.metricsAddress,
		Handler:           metricsMux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
	}
	var ready atomic.Bool
	healthMux := http.NewServeMux()
	registerHealthChecks(healthMux, &ready)
	healthServer := &http.Server{
		Addr:              cfg.listeners.healthAddress,
		Handler:           healthMux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
	}

	nicoConnection, err := agentrelay.DialNICoGRPC(agentrelay.NICoGRPCConfig{
		Address:        cfg.nicoGRPC.address,
		TLSServerName:  cfg.nicoGRPC.authority,
		ClientCertPath: cfg.nicoGRPC.clientCertPath,
		ClientKeyPath:  cfg.nicoGRPC.clientKeyPath,
		RootCAPath:     cfg.nicoGRPC.rootCAPath,
	})
	if err != nil {
		return fmt.Errorf("create local nico gRPC connection: %w", err)
	}
	defer nicoConnection.Close()
	grpcExecutor, err := agentrelay.NewGRPCExecutor(nicoConnection, relayMetrics)
	if err != nil {
		return fmt.Errorf("create nico gRPC executor: %w", err)
	}
	relay, err := agentrelay.NewGRPCRelay(grpcExecutor, logger, relayMetrics)
	if err != nil {
		return fmt.Errorf("create nico gRPC relay: %w", err)
	}
	serverOptions := append(
		relay.ServerOptions(),
		grpc.Creds(observedTransportCredentials{
			TransportCredentials: credentials.NewTLS(tlsConfig.Clone()),
			metrics:              relayMetrics,
		}),
		// Idle SSH sessions carry no traffic, so pings keep intermediaries from
		// dropping them; the enforcement policy admits tunnel clients' 30s pings.
		grpc.KeepaliveParams(keepalive.ServerParameters{Time: 30 * time.Second, Timeout: 10 * time.Second}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 20 * time.Second, PermitWithoutStream: true}),
	)
	grpcServer := grpc.NewServer(serverOptions...)
	tunnel, err := registerTunnel(grpcServer, cfg.tunnel, logger)
	if err != nil {
		return err
	}
	callHomeClient, callHomeConnection, err := newCallHomeClient(cfg.callHome, restExecutor, grpcExecutor, tunnel, logger)
	if err != nil {
		return err
	}
	if callHomeConnection != nil {
		defer callHomeConnection.Close()
	}
	grpcListener, err := net.Listen("tcp", cfg.listeners.grpcAddress)
	if err != nil {
		return fmt.Errorf("listen for agent gRPC at %s: %w", cfg.listeners.grpcAddress, err)
	}
	defer grpcListener.Close()
	restListener, err := net.Listen("tcp", cfg.listeners.restAddress)
	if err != nil {
		return fmt.Errorf("listen for agent REST at %s: %w", cfg.listeners.restAddress, err)
	}
	defer restListener.Close()
	metricsListener, err := net.Listen("tcp", cfg.listeners.metricsAddress)
	if err != nil {
		return fmt.Errorf("listen for agent metrics at %s: %w", cfg.listeners.metricsAddress, err)
	}
	defer metricsListener.Close()
	healthListener, err := net.Listen("tcp", cfg.listeners.healthAddress)
	if err != nil {
		return fmt.Errorf("listen for agent health at %s: %w", cfg.listeners.healthAddress, err)
	}
	defer healthListener.Close()

	stopSignals := make(chan os.Signal, 1)
	signal.Notify(stopSignals, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(stopSignals)
	serveErrors := make(chan error, 5)
	callHomeCtx, stopCallHome := context.WithCancel(ctx)
	defer stopCallHome()
	go func() {
		serveErrors <- restServer.ServeTLS(restListener, "", "")
	}()
	go func() {
		serveErrors <- grpcServer.Serve(grpcListener)
	}()
	go func() {
		serveErrors <- metricsServer.Serve(metricsListener)
	}()
	ready.Store(true)
	go func() {
		serveErrors <- healthServer.Serve(healthListener)
	}()
	if callHomeClient != nil {
		go func() {
			serveErrors <- callHomeClient.Run(callHomeCtx)
		}()
	}

	logger.Info("agent REST relay listening", slog.String("address", cfg.listeners.restAddress))
	logger.Info("agent gRPC relay listening", slog.String("address", cfg.listeners.grpcAddress))
	logger.Info("agent metrics listening", slog.String("address", cfg.listeners.metricsAddress))
	logger.Info("agent health listener ready", slog.String("address", cfg.listeners.healthAddress))
	if tunnel != nil {
		logger.Info("agent SSH tunnel enabled",
			slog.String("allowed_cidrs", cfg.tunnel.allowedCIDRs),
			slog.String("allowed_ports", cfg.tunnel.allowedPorts),
			slog.Int("max_concurrent", cfg.tunnel.maxConcurrent))
	}
	if callHomeClient != nil {
		logger.Info("agent call-home enabled", slog.String("site_id", cfg.callHome.siteID))
	}

	var serveErr error
	select {
	case <-ctx.Done():
	case <-stopSignals:
	case serveErr = <-serveErrors:
		if errors.Is(serveErr, http.ErrServerClosed) || errors.Is(serveErr, grpc.ErrServerStopped) {
			serveErr = nil
		}
	}
	ready.Store(false)
	stopCallHome()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	shutdownErr := restServer.Shutdown(shutdownCtx)
	shutdownErr = errors.Join(shutdownErr, metricsServer.Shutdown(shutdownCtx))
	gracefulStopGRPC(shutdownCtx, grpcServer)
	shutdownErr = errors.Join(shutdownErr, healthServer.Shutdown(shutdownCtx))
	if serveErr != nil {
		return fmt.Errorf("serve agent: %w", serveErr)
	}
	if shutdownErr != nil {
		return fmt.Errorf("shut down agent HTTP servers: %w", shutdownErr)
	}
	return nil
}

func registerHealthChecks(mux *http.ServeMux, ready *atomic.Bool) {
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !ready.Load() {
			http.Error(w, "agent is not ready", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
}

func gracefulStopGRPC(ctx context.Context, server *grpc.Server) {
	stopped := make(chan struct{})
	go func() {
		server.GracefulStop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-ctx.Done():
		server.Stop()
	}
}

// registerTunnel keeps the tunnel off unless an operator opts in with an
// allowlist, since it lets relay clients open TCP connections from the Agent.
func registerTunnel(registrar grpc.ServiceRegistrar, cfg tunnelConfig, logger *slog.Logger) (*agentrelay.TunnelServer, error) {
	if cfg.allowedCIDRs == "" {
		return nil, nil
	}
	policy, err := agentrelay.ParseTunnelPolicy(cfg.allowedCIDRs, cfg.allowedPorts)
	if err != nil {
		return nil, fmt.Errorf("configure SSH tunnel: %w", err)
	}
	tunnel, err := agentrelay.NewTunnelServer(policy, cfg.maxConcurrent, logger)
	if err != nil {
		return nil, fmt.Errorf("configure SSH tunnel: %w", err)
	}
	tunnel.Register(registrar)
	return tunnel, nil
}

func newCallHomeClient(
	cfg callHomeConfig,
	rest *agentrelay.RESTExecutor,
	grpcExecutor *agentrelay.GRPCExecutor,
	tunnel *agentrelay.TunnelServer,
	logger *slog.Logger,
) (*callhome.Client, *grpc.ClientConn, error) {
	if err := cfg.Validate(); err != nil {
		return nil, nil, fmt.Errorf("validate Maestro call-home configuration: %w", err)
	}
	if cfg.address == "" {
		return nil, nil, nil
	}
	tlsConfig, err := clientTLSConfig(cfg.clientCertPath, cfg.clientKeyPath, cfg.rootCAPath, cfg.authority)
	if err != nil {
		return nil, nil, fmt.Errorf("configure Maestro call-home TLS: %w", err)
	}
	connection, err := grpc.NewClient(
		cfg.address,
		grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{Time: 30 * time.Second, Timeout: 10 * time.Second, PermitWithoutStream: true}),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("create Maestro call-home connection: %w", err)
	}
	clientConfig := buildCallHomeClientConfig(cfg, callhomev1.NewAgentCallHomeClient(connection), rest, grpcExecutor, tunnel, logger)
	client, err := callhome.NewClient(clientConfig)
	if err != nil {
		connection.Close()
		return nil, nil, fmt.Errorf("configure Maestro call-home client: %w", err)
	}
	return client, connection, nil
}

func buildCallHomeClientConfig(
	cfg callHomeConfig,
	api callhomev1.AgentCallHomeClient,
	rest *agentrelay.RESTExecutor,
	grpcExecutor *agentrelay.GRPCExecutor,
	tunnel *agentrelay.TunnelServer,
	logger *slog.Logger,
) callhome.ClientConfig {
	clientConfig := callhome.ClientConfig{
		API:             api,
		SiteID:          cfg.siteID,
		AgentInstanceID: cfg.agentInstanceID,
		REST:            rest,
		GRPC:            grpcExecutor,
		InitialBackoff:  cfg.initialBackoff,
		MaxBackoff:      cfg.maxBackoff,
		Logger:          logger,
	}
	// A typed nil pointer stored in an interface is non-nil and would make the
	// Agent advertise SSH even when the tunnel service is disabled.
	if tunnel != nil {
		clientConfig.Tunnel = tunnel
	}
	return clientConfig
}

func clientTLSConfig(certPath, keyPath, rootCAPath, serverName string) (*tls.Config, error) {
	certificate, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, fmt.Errorf("load client certificate: %w", err)
	}
	rootCAPEM, err := os.ReadFile(rootCAPath)
	if err != nil {
		return nil, fmt.Errorf("read root CA: %w", err)
	}
	rootCAs := x509.NewCertPool()
	if !rootCAs.AppendCertsFromPEM(rootCAPEM) {
		return nil, fmt.Errorf("parse root CA at %s", rootCAPath)
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{certificate},
		RootCAs:      rootCAs,
		ServerName:   serverName,
	}, nil
}

func serverTLSConfig(certPath, keyPath, clientCAPath string) (*tls.Config, error) {
	certificate, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, fmt.Errorf("load server certificate: %w", err)
	}
	clientCAPEM, err := os.ReadFile(clientCAPath)
	if err != nil {
		return nil, fmt.Errorf("read client CA: %w", err)
	}
	clientCAs := x509.NewCertPool()
	if !clientCAs.AppendCertsFromPEM(clientCAPEM) {
		return nil, fmt.Errorf("parse client CA at %s", clientCAPath)
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{certificate},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    clientCAs,
	}, nil
}
