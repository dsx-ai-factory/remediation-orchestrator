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
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
	"github.com/jackc/pgx/v5"
	"go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"google.golang.org/protobuf/proto"
)

// Live connects to existing services; it never creates a test database or
// replaces deployed NICo transports with simulator implementations.
type Live struct {
	cfg       Config
	temporal  client.Client
	database  *pgx.Conn
	publisher paho.Client
}

// Connect enforces encrypted remote connections and read-only PostgreSQL access
// before a live runner can publish an event or invoke an injection adapter.
func Connect(ctx context.Context, cfg Config) (*Live, error) {
	if err := cfg.Validate(time.Now()); err != nil {
		return nil, err
	}
	l := &Live{cfg: cfg}
	success := false
	defer func() {
		if !success {
			l.Close()
		}
	}()
	temporalTLS, err := loadTLS(cfg.TemporalTLS)
	if err != nil {
		return nil, err
	}
	if temporalTLS == nil && !loopbackAddress(cfg.TemporalAddress) {
		temporalTLS = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	l.temporal, err = client.DialContext(ctx, client.Options{HostPort: cfg.TemporalAddress, Namespace: cfg.TemporalNamespace, ConnectionOptions: client.ConnectionOptions{TLS: temporalTLS}})
	if err != nil {
		return nil, fmt.Errorf("connect Temporal: %w", err)
	}
	dsn := os.Getenv(cfg.DatabaseEnv)
	if dsn == "" {
		return nil, errors.New("database credential environment variable is empty")
	}
	dbConfig, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid database connection configuration")
	}
	if err = validateDatabaseTLS(dbConfig); err != nil {
		return nil, err
	}
	dbConfig.RuntimeParams["default_transaction_read_only"] = "on"
	dbConfig.RuntimeParams["statement_timeout"] = "10000"
	l.database, err = pgx.ConnectConfig(ctx, dbConfig)
	if err != nil {
		return nil, errors.New("connect read-only claim database failed")
	}
	broker, err := url.Parse(cfg.MQTTBroker)
	if err != nil {
		return nil, err
	}
	if broker.Scheme != "ssl" && broker.Scheme != "tls" && broker.Scheme != "wss" && !loopbackHost(broker.Hostname()) {
		return nil, errors.New("remote MQTT broker requires TLS")
	}
	mqttTLS, err := loadTLS(cfg.MQTTTLS)
	if err != nil {
		return nil, err
	}
	if mqttTLS == nil {
		mqttTLS = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	opts := paho.NewClientOptions().AddBroker(cfg.MQTTBroker).SetClientID(fmt.Sprintf("dpu-acceptance-%d", time.Now().UnixNano())).SetCleanSession(true).SetAutoReconnect(false).SetTLSConfig(mqttTLS).SetConnectTimeout(10 * time.Second)
	if cfg.MQTTUsernameEnv != "" {
		opts.SetUsername(os.Getenv(cfg.MQTTUsernameEnv))
	}
	if cfg.MQTTPasswordEnv != "" {
		password := os.Getenv(cfg.MQTTPasswordEnv)
		if password == "" {
			return nil, errors.New("MQTT password environment variable is empty")
		}
		opts.SetPassword(password)
	}
	l.publisher = paho.NewClient(opts)
	if err = waitToken(ctx, l.publisher.Connect()); err != nil {
		return nil, errors.New("connect MQTT publisher failed")
	}
	success = true
	return l, nil
}

// Close avoids leaving a publisher or credential-bearing connection alive
// after the selected acceptance cases finish.
func (l *Live) Close() {
	if l.publisher != nil {
		l.publisher.Disconnect(250)
	}
	if l.database != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = l.database.Close(ctx)
	}
	if l.temporal != nil {
		l.temporal.Close()
	}
}

func (l *Live) Publish(ctx context.Context, topic string, payload []byte, retained bool) error {
	if err := waitToken(ctx, l.publisher.Publish(topic, 1, retained, payload)); err != nil {
		return errors.New("MQTT publish did not receive acknowledgement")
	}
	return nil
}

func waitToken(ctx context.Context, token paho.Token) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-token.Done():
		return token.Error()
	}
}

func (l *Live) Inspect(ctx context.Context, tc Case, id string) (History, error) {
	described, err := l.temporal.DescribeWorkflowExecution(ctx, id, "")
	var missing *serviceerror.NotFound
	if errors.As(err, &missing) {
		return History{}, nil
	}
	if err != nil {
		return History{}, fmt.Errorf("describe workflow: %w", err)
	}
	runID := described.GetWorkflowExecutionInfo().GetExecution().GetRunId()
	events, err := l.readHistory(ctx, id, runID)
	if err != nil {
		return History{}, err
	}
	// The parent owns the action and claim; read-only recovery observations
	// may span child runs. Follow only children started by this parent.
	combined := slices.Clone(events)
	for _, event := range events {
		child := event.GetChildWorkflowExecutionStartedEventAttributes()
		if child == nil || child.GetWorkflowType().GetName() != "nico/dpu-recovery-observer" {
			continue
		}
		childID, nextRun := child.GetWorkflowExecution().GetWorkflowId(), child.GetWorkflowExecution().GetRunId()
		seen := map[string]bool{}
		for nextRun != "" {
			if seen[nextRun] || len(seen) >= 100 {
				return History{}, errors.New("recovery continuation chain exceeds acceptance limit")
			}
			seen[nextRun] = true
			childEvents, historyErr := l.readHistory(ctx, childID, nextRun)
			if historyErr != nil {
				return History{}, historyErr
			}
			if len(childEvents) == 0 {
				return History{}, errors.New("recovery child history is empty")
			}
			started := childEvents[0].GetWorkflowExecutionStartedEventAttributes()
			if started.GetParentWorkflowExecution().GetWorkflowId() != id || started.GetParentWorkflowExecution().GetRunId() != runID {
				return History{}, errors.New("recovery child belongs to another claim owner")
			}
			combined, historyErr = appendRecoveryActivities(tc, combined, childEvents)
			if historyErr != nil {
				return History{}, historyErr
			}
			nextRun = ""
			for _, childEvent := range childEvents {
				if continued := childEvent.GetWorkflowExecutionContinuedAsNewEventAttributes(); continued != nil {
					nextRun = continued.GetNewExecutionRunId()
				}
			}
		}
	}
	slices.SortStableFunc(combined, func(a, b *historypb.HistoryEvent) int {
		return a.GetEventTime().AsTime().Compare(b.GetEventTime().AsTime())
	})
	return parseHistory(tc, id, runID, combined)
}

func (l *Live) readHistory(ctx context.Context, id, runID string) ([]*historypb.HistoryEvent, error) {
	iter := l.temporal.GetWorkflowHistory(ctx, id, runID, false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	var events []*historypb.HistoryEvent
	for iter.HasNext() {
		e, err := iter.Next()
		if err != nil {
			return nil, err
		}
		events = append(events, e)
		if len(events) > 100000 {
			return nil, errors.New("workflow history exceeds acceptance limit")
		}
	}
	return events, nil
}

// Event IDs are local to each run. Remap activity references before combining
// observations so equal IDs cannot associate a read with the parent's action.
// Child terminal events must not change the parent claim's completion status.
func appendRecoveryActivities(tc Case, combined, events []*historypb.HistoryEvent) ([]*historypb.HistoryEvent, error) {
	var nextID int64
	for _, event := range combined {
		nextID = max(nextID, event.GetEventId())
	}
	scheduled := map[int64]int64{}
	setup := map[int64]bool{}
	for _, original := range events {
		event := proto.Clone(original).(*historypb.HistoryEvent)
		var reference *int64
		switch {
		case event.GetActivityTaskScheduledEventAttributes() != nil:
			name := event.GetActivityTaskScheduledEventAttributes().GetActivityType().GetName()
			// DynamicWorkflowDefinition fetches configuration before invoking the
			// observer. Exclude its payloads, which may contain credentials.
			if name == "__maestro__/get_dynamic_config" {
				setup[event.GetEventId()] = true
				continue
			}
			if name != tc.NICoModule+"/read_dpu_recovery" {
				return nil, errors.New("recovery child scheduled an unexpected activity")
			}
			scheduled[event.GetEventId()] = nextID + 1
		case event.GetActivityTaskStartedEventAttributes() != nil:
			reference = &event.GetActivityTaskStartedEventAttributes().ScheduledEventId
		case event.GetActivityTaskCompletedEventAttributes() != nil:
			reference = &event.GetActivityTaskCompletedEventAttributes().ScheduledEventId
		case event.GetActivityTaskFailedEventAttributes() != nil:
			reference = &event.GetActivityTaskFailedEventAttributes().ScheduledEventId
		default:
			continue
		}
		if reference != nil {
			if setup[*reference] {
				continue
			}
			mapped, found := scheduled[*reference]
			if !found {
				return nil, errors.New("recovery activity has no schedule in its run")
			}
			*reference = mapped
		}
		nextID++
		event.EventId = nextID
		combined = append(combined, event)
		if len(combined) > 100000 {
			return nil, errors.New("combined recovery history exceeds acceptance limit")
		}
	}
	return combined, nil
}

func (l *Live) Claim(ctx context.Context, tc Case) (ClaimState, error) {
	var c ClaimState
	err := l.database.QueryRow(ctx, `SELECT workflow_id, run_id, incident_key, identity, last_completed_workflow_id, last_completed_run_id, last_completed_incident_key, attempts, cooldown_until FROM durable_claims WHERE pool_name = @pool`, pgx.NamedArgs{"pool": "nico-host/" + tc.HostID}).Scan(&c.WorkflowID, &c.RunID, &c.Incident, &c.Identity, &c.CompletedWorkflowID, &c.CompletedRunID, &c.CompletedIncident, &c.Attempts, &c.CooldownUntil)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, nil
	}
	if err != nil {
		return c, errors.New("read durable claim failed")
	}
	c.Found = true
	if c.Identity != tc.DataHall+"/"+tc.SiteID {
		return c, errors.New("claim pool belongs to another site/data hall")
	}
	return c, nil
}

func loadTLS(c TLS) (*tls.Config, error) {
	if c.CA == "" && c.Certificate == "" && c.Key == "" && c.ServerName == "" {
		return nil, nil
	}
	t := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: c.ServerName}
	if c.CA != "" {
		pem, err := os.ReadFile(c.CA)
		if err != nil {
			return nil, err
		}
		roots, err := x509.SystemCertPool()
		if err != nil {
			return nil, err
		}
		if !roots.AppendCertsFromPEM(pem) {
			return nil, errors.New("invalid CA bundle")
		}
		t.RootCAs = roots
	}
	if c.Certificate != "" || c.Key != "" {
		cert, err := tls.LoadX509KeyPair(c.Certificate, c.Key)
		if err != nil {
			return nil, err
		}
		t.Certificates = []tls.Certificate{cert}
	}
	return t, nil
}

func loopbackHost(h string) bool {
	ip := net.ParseIP(h)
	return h == "localhost" || (ip != nil && ip.IsLoopback())
}

func loopbackAddress(a string) bool {
	h, _, err := net.SplitHostPort(a)
	return err == nil && loopbackHost(h)
}

// Validate every candidate because pgx may switch hosts when the primary fails.
func validateDatabaseTLS(cfg *pgx.ConnConfig) error {
	if cfg.TLSConfig == nil && !loopbackHost(cfg.Host) {
		return errors.New("remote database requires TLS")
	}
	for _, fallback := range cfg.Fallbacks {
		if fallback.TLSConfig == nil && !loopbackHost(fallback.Host) {
			return errors.New("remote database fallback requires TLS")
		}
	}
	return nil
}
