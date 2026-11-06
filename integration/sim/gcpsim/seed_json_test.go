// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package gcpsim

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/neilotoole/slogt"
	"google.golang.org/protobuf/proto"
)

func TestSeedComputeJSON(t *testing.T) {
	input := `{"version":1,"instances":[{"project":"compute","zone":"zone","resource":{"name":"worker","id":"18446744073709551615","status":"RUNNING","machineType":"n1-standard-1","networkInterfaces":[{"networkIP":"192.0.2.1"}],"reservationAffinity":{"values":["reservation"]}},"initial":{"maintenance":[{"maintenanceStatus":"PENDING"},null]},"actions":{"start":{"statuses":["RUNNING"],"maintenance":[{"windowStartTime":"2026-01-01T00:00:00Z"}]}}}],"reservations":[{"project":"owner","zone":"zone","resource":{"name":"res","specificReservationRequired":true}}],"blocks":[{"project":"owner","zone":"zone","reservation":"res","resource":{"name":"block","count":"2"}}],"subblocks":[{"project":"owner","zone":"zone","reservation":"res","block":"block","resource":{"name":"sub","healthInfo":{"healthyInfraCount":2}},"actions":{"reportFaulty":[{"health":{"healthyInfraCount":1},"maintenance":{"upcomingGroupMaintenance":{"maintenanceStatus":"ONGOING"}}}]}}]}`
	var seed Seed
	if err := json.Unmarshal([]byte(input), &seed); err != nil {
		t.Fatal(err)
	}
	resource := seed.Instances[0].Resource
	if resource.GetId() != ^uint64(0) || resource.GetNetworkInterfaces()[0].GetNetworkIP() != "192.0.2.1" || resource.GetMachineType() != "n1-standard-1" {
		t.Fatal("Compute resource fields were lost")
	}
	if seed.Instances[0].Initial.Maintenance[1] != nil {
		t.Fatal("null maintenance was not preserved")
	}
	encoded, err := json.Marshal(seed)
	if err != nil {
		t.Fatal(err)
	}
	var roundTrip Seed
	if err = json.Unmarshal(encoded, &roundTrip); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(resource, roundTrip.Instances[0].Resource) || !proto.Equal(seed.Reservations[0].Resource, roundTrip.Reservations[0].Resource) || !proto.Equal(seed.Blocks[0].Resource, roundTrip.Blocks[0].Resource) || !proto.Equal(seed.SubBlocks[0].Resource, roundTrip.SubBlocks[0].Resource) {
		t.Fatal("resource round trip changed protobuf state")
	}
	var wire struct {
		Instances []struct {
			Resource struct {
				ID          string `json:"id"`
				MachineType string `json:"machineType"`
			} `json:"resource"`
		} `json:"instances"`
	}
	if err = json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	if wire.Instances[0].Resource.ID != "18446744073709551615" || wire.Instances[0].Resource.MachineType != "n1-standard-1" {
		t.Fatal("seed did not emit Compute JSON")
	}
	sim := NewGCPSimulator(slogt.New(t), nil)
	if err = sim.Reset(seed); err != nil {
		t.Fatal(err)
	}
	seed.Instances[0].Actions["start"].Maintenance[0].WindowStartTime = proto.String("changed")
	seed.SubBlocks[0].Actions["reportFaulty"][0].Health.HealthyInfraCount = proto.Int32(99)
	if sim.seed.Instances[0].Actions["start"].Maintenance[0].GetWindowStartTime() != "2026-01-01T00:00:00Z" || sim.seed.SubBlocks[0].Actions["reportFaulty"][0].Health.GetHealthyInfraCount() != 1 {
		t.Fatal("reset retained caller-owned transitions")
	}
}

func TestSeedJSONRejectsUnknownFields(t *testing.T) {
	for name, input := range map[string]string{
		"seed":           `{"version":1,"typo":true}`,
		"instance":       `{"version":1,"instances":[{"typo":true}]}`,
		"resource":       `{"version":1,"instances":[{"resource":{"typo":true}}]}`,
		"transition":     `{"version":1,"instances":[{"initial":{"typo":true}}]}`,
		"maintenance":    `{"version":1,"instances":[{"initial":{"maintenance":[{"typo":true}]}}]}`,
		"subblock_state": `{"version":1,"subblocks":[{"actions":{"reportFaulty":[{"typo":true}]}}]}`,
		"health":         `{"version":1,"subblocks":[{"actions":{"reportFaulty":[{"health":{"typo":true}}]}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			var seed Seed
			if err := json.Unmarshal([]byte(input), &seed); err == nil {
				t.Fatal("unknown seed field accepted")
			}
		})
	}
}

func TestObservationComputeJSONAndDigest(t *testing.T) {
	seed := Seed{Version: 1, Instances: []InstanceSeed{{Project: "compute", Zone: "zone", Resource: &computepb.Instance{Name: proto.String("worker"), Status: proto.String("RUNNING"), Labels: map[string]string{"b": "two", "a": "one"}}}}}
	var digest string
	for range 8 {
		fixture, err := NewFixture(NewGCPSimulator(slogt.New(t), nil), seed, strings.Repeat("s", 24))
		if err != nil {
			t.Fatal(err)
		}
		response := httptest.NewRecorder()
		fixture.ServeHTTP(response, httptest.NewRequest("POST", "/compute/v1/projects/compute/zones/zone/instances/worker/start", strings.NewReader("{}")))
		if response.Code != 200 {
			t.Fatal(response.Body.String())
		}
		request := httptest.NewRequest("GET", "/__fixture/state", nil)
		request.Header.Set("Authorization", "Bearer "+strings.Repeat("s", 24))
		response = httptest.NewRecorder()
		fixture.ServeHTTP(response, request)
		var wire struct {
			Operations []struct {
				Status string `json:"status"`
			} `json:"operations"`
		}
		if err = json.Unmarshal(response.Body.Bytes(), &wire); err != nil {
			t.Fatal(err)
		}
		if len(wire.Operations) != 1 || wire.Operations[0].Status != "PENDING" {
			t.Fatalf("operation JSON: %s", response.Body)
		}
		var observation Observation
		if err = json.Unmarshal(response.Body.Bytes(), &observation); err != nil {
			t.Fatal(err)
		}
		if observation.Operations[0].GetStatus() != computepb.Operation_PENDING {
			t.Fatal("observation operation did not round trip")
		}
		if digest != "" && digest != observation.SeedDigest {
			t.Fatal("identical seeds have different digests")
		}
		digest = observation.SeedDigest
	}
}
