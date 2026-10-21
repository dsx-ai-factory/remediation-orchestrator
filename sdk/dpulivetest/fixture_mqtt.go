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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
	"github.com/google/uuid"
)

type mqttRelay struct {
	cfg       Config
	mu        sync.Mutex
	blocked   bool
	serial    int
	blockedAt int
	conns     map[int][]net.Conn
	notice    chan struct{}
	baseline  *retainedBaseline
}
type retainedBaseline struct {
	Topic      string `json:"topic"`
	Payload    []byte `json:"payload"`
	KnownEmpty bool   `json:"known_empty"`
}

func newRelay(cfg Config) *mqttRelay {
	return &mqttRelay{cfg: cfg, conns: map[int][]net.Conn{}, notice: make(chan struct{}, 1)}
}

func (m *mqttRelay) signal() {
	select {
	case m.notice <- struct{}{}:
	default:
	}
}

func (m *mqttRelay) idsLocked() string {
	ids := []string{}
	for id := range m.conns {
		ids = append(ids, fmt.Sprintf("connection-%d", id))
	}
	slices.Sort(ids)
	return strings.Join(ids, ",")
}

func (m *mqttRelay) block() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	before := m.idsLocked()
	if before == "" {
		return "", errors.New("no test MQTT consumer connection to disrupt")
	}
	m.blocked = true
	m.blockedAt = m.serial
	for _, pair := range m.conns {
		for _, conn := range pair {
			_ = conn.Close()
		}
	}
	m.signal()
	return before, nil
}
func (m *mqttRelay) unblock() { m.mu.Lock(); m.blocked = false; m.mu.Unlock(); m.signal() }
func (m *mqttRelay) waitConnected(ctx context.Context, before string) (string, error) {
	for {
		m.mu.Lock()
		newIDs := []string{}
		for serial := range m.conns {
			if serial > m.blockedAt {
				newIDs = append(newIDs, fmt.Sprintf("connection-%d", serial))
			}
		}
		slices.Sort(newIDs)
		id := strings.Join(newIDs, ",")
		blocked := m.blocked
		m.mu.Unlock()
		if id != "" && id != before && !blocked {
			return id, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-m.notice:
		}
	}
}

func (m *mqttRelay) serve(ctx context.Context, listener net.Listener) error {
	go func() {
		<-ctx.Done()
		_ = listener.Close()
		m.mu.Lock()
		defer m.mu.Unlock()
		for _, pair := range m.conns {
			for _, conn := range pair {
				_ = conn.Close()
			}
		}
	}()
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go m.pipe(ctx, conn)
	}
}

func (m *mqttRelay) pipe(ctx context.Context, in net.Conn) {
	defer in.Close()
	m.mu.Lock()
	blocked := m.blocked
	m.mu.Unlock()
	if blocked {
		return
	}
	u, err := url.Parse(m.cfg.MQTTBroker)
	if err != nil {
		return
	}
	dialer := net.Dialer{Timeout: 10 * time.Second}
	var out net.Conn
	if u.Scheme == "ssl" || u.Scheme == "tls" {
		t, tlsErr := loadTLS(m.cfg.MQTTTLS)
		if tlsErr != nil {
			return
		}
		if t == nil {
			t = &tls.Config{MinVersion: tls.VersionTLS12}
		}
		out, err = (&tls.Dialer{NetDialer: &dialer, Config: t}).DialContext(ctx, "tcp", u.Host)
	} else if loopbackHost(u.Hostname()) && u.Scheme == "tcp" {
		out, err = dialer.DialContext(ctx, "tcp", u.Host)
	} else {
		return
	}
	if err != nil {
		return
	}
	defer out.Close()
	m.mu.Lock()
	if m.blocked {
		m.mu.Unlock()
		return
	}
	m.serial++
	id := m.serial
	m.conns[id] = []net.Conn{in, out}
	m.mu.Unlock()
	m.signal()
	defer func() { m.mu.Lock(); delete(m.conns, id); m.mu.Unlock(); m.signal() }()
	finished := make(chan struct{})
	go func() { _, _ = io.Copy(out, in); _ = out.Close(); close(finished) }()
	_, _ = io.Copy(in, out)
	_ = in.Close()
	<-finished
}

func (m *mqttRelay) baselineFor(tc Case) error {
	path := m.cfg.Fixture.RetainedBaselines[tc.HostID]
	if path == "" {
		return errors.New("owner-reviewed retained baseline file is missing")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var baseline retainedBaseline
	if err = json.Unmarshal(raw, &baseline); err != nil {
		return err
	}
	if baseline.Topic != "NICO/v1/machine/"+tc.HostID+"/state" || (baseline.KnownEmpty && len(baseline.Payload) > 0) || (!baseline.KnownEmpty && len(baseline.Payload) == 0) {
		return errors.New("retained baseline must name the exact topic and explicitly record its previous payload or known-empty state")
	}
	m.baseline = &baseline
	return nil
}

func (m *mqttRelay) restoreRetained(ctx context.Context, host string) error {
	if m.baseline == nil {
		return nil
	}
	if m.baseline.Topic != "NICO/v1/machine/"+host+"/state" {
		return errors.New("retained restoration scope mismatch")
	}
	t, err := loadTLS(m.cfg.MQTTTLS)
	if err != nil {
		return err
	}
	opts := paho.NewClientOptions().AddBroker(m.cfg.MQTTBroker).SetClientID("dpu-fixture-cleanup-" + uuid.NewString()).SetAutoReconnect(false).SetConnectTimeout(10 * time.Second)
	opts.SetUsername(os.Getenv(m.cfg.MQTTUsernameEnv))
	opts.SetPassword(os.Getenv(m.cfg.MQTTPasswordEnv))
	if t != nil {
		opts.SetTLSConfig(t)
	}
	c := paho.NewClient(opts)
	if err = waitToken(ctx, c.Connect()); err != nil {
		return err
	}
	defer c.Disconnect(0)
	if err = waitToken(ctx, c.Publish(m.baseline.Topic, 1, true, m.baseline.Payload)); err != nil {
		return err
	}
	m.baseline = nil
	return nil
}
