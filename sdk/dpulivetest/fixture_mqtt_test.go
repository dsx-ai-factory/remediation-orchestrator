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
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"
)

func TestFixtureMQTTDisconnectRetainedDeliveryAndRestore(t *testing.T) {
	// Use the broker directly because integration helpers are excluded from the
	// open-source projection of this package.
	broker := mqtt.New(nil)
	if err := broker.AddHook(new(auth.AllowHook), nil); err != nil {
		t.Fatal(err)
	}
	tcp := listeners.NewTCP(listeners.Config{ID: "fixture", Address: "127.0.0.1:0"})
	if err := broker.AddListener(tcp); err != nil {
		t.Fatal(err)
	}
	if err := broker.Serve(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := broker.Close(); err != nil {
			t.Errorf("broker shutdown: %v", err)
		}
	})
	address := "tcp://" + tcp.Address()
	cfg := fixtureConfig()
	cfg.MQTTBroker = address
	tc := fixtureCase("restart", "mqtt_reconnect")
	original := []byte("original-retained-payload")
	baseline := filepath.Join(t.TempDir(), "baseline.json")
	raw, _ := json.Marshal(retainedBaseline{Topic: "NICO/v1/machine/host-1/state", Payload: original})
	if err := os.WriteFile(baseline, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Fixture.RetainedBaselines = map[string]string{tc.HostID: baseline}
	relay := newRelay(cfg)
	if err := relay.baselineFor(tc); err != nil {
		t.Fatal(err)
	}
	certificate := httptest.NewTLSServer(nil)
	defer certificate.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- relay.serve(ctx, tls.NewListener(listener, certificate.TLS)) }()
	defer func() {
		cancel()
		if relayErr := <-done; relayErr != nil {
			t.Errorf("relay shutdown: %v", relayErr)
		}
	}()
	clientTLS := certificate.Client().Transport.(*http.Transport).TLSClientConfig
	publisher := paho.NewClient(paho.NewClientOptions().AddBroker(address).SetClientID("fixture-publisher").SetAutoReconnect(false))
	if err = waitToken(ctx, publisher.Connect()); err != nil {
		t.Fatal(err)
	}
	defer publisher.Disconnect(0)
	topic := "NICO/v1/machine/" + tc.HostID + "/state"
	if err = waitToken(ctx, publisher.Publish(topic, 1, true, original)); err != nil {
		t.Fatal(err)
	}
	received := make(chan paho.Message, 10)
	connect := func(id string) paho.Client {
		t.Helper()
		options := paho.NewClientOptions().AddBroker("ssl://" + listener.Addr().String()).SetClientID(id).SetTLSConfig(clientTLS).SetAutoReconnect(false)
		c := paho.NewClient(options)
		if tokenErr := waitToken(ctx, c.Connect()); tokenErr != nil {
			t.Fatal(tokenErr)
		}
		if tokenErr := waitToken(ctx, c.Subscribe(topic, 1, func(_ paho.Client, m paho.Message) { received <- m })); tokenErr != nil {
			t.Fatal(tokenErr)
		}
		return c
	}
	message := func(want string) {
		t.Helper()
		select {
		case m := <-received:
			if string(m.Payload()) != want {
				t.Fatalf("got %q want %q", m.Payload(), want)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	first := connect("fixture-consumer-1")
	defer first.Disconnect(0)
	message(string(original))
	before, err := relay.block()
	if err != nil {
		t.Fatal(err)
	}
	if err = waitToken(ctx, publisher.Publish(topic, 1, true, []byte("duplicate-incident"))); err != nil {
		t.Fatal(err)
	}
	relay.unblock()
	second := connect("fixture-consumer-2")
	defer second.Disconnect(0)
	message("duplicate-incident")
	after, err := relay.waitConnected(ctx, before)
	if err != nil || after == before {
		t.Fatal("reconnect identity was not changed")
	}
	if err = relay.restoreRetained(ctx, tc.HostID); err != nil {
		t.Fatal(err)
	}
	message(string(original))
	third := connect("fixture-consumer-3")
	defer third.Disconnect(0)
	message(string(original))
}
