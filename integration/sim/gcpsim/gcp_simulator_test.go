// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package gcpsim

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/neilotoole/slogt"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func serve(t *testing.T, handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func fixtureSeed() Seed {
	return Seed{Version: 1, Instances: []InstanceSeed{
		{Project: "compute-project", Zone: "zone-a", Resource: &computepb.Instance{Name: proto.String("worker"), Id: proto.Uint64(11), Status: proto.String("TERMINATED"), MachineType: proto.String("n1-standard-1"), ReservationAffinity: &computepb.ReservationAffinity{Values: []string{"projects/owner-id/reservations/res/reservationBlocks/block/reservationSubBlocks/sub"}}}, Actions: map[string]InstanceTransition{
			"start":              {Statuses: []string{"PROVISIONING", "RUNNING"}},
			"reportHostAsFaulty": {Statuses: []string{"REPAIRING", "RUNNING"}},
		}},
		{Project: "compute-project", Zone: "zone-b", Resource: &computepb.Instance{Name: proto.String("worker"), Id: proto.Uint64(12), Status: proto.String("RUNNING")}},
	}, Reservations: []ReservationSeed{{Project: "owner-project", Zone: "zone-a", Resource: &computepb.Reservation{Name: proto.String("res")}}}, Blocks: []BlockSeed{{Project: "owner-project", Zone: "zone-a", Reservation: "res", Resource: &computepb.ReservationBlock{Name: proto.String("block")}}}, SubBlocks: []SubBlockSeed{{Project: "owner-project", Zone: "zone-a", Reservation: "res", Block: "block", Resource: &computepb.ReservationSubBlock{Name: proto.String("sub"), HealthInfo: &computepb.ReservationSubBlockHealthInfo{HealthyInfraCount: proto.Int32(1)}}}}}
}

const instancePath = "/compute/v1/projects/compute-project/zones/zone-a/instances/worker"

func seededSimulator(t *testing.T) *GCPSimulator {
	t.Helper()
	sim := NewGCPSimulator(slogt.New(t), nil)
	if err := sim.Reset(fixtureSeed()); err != nil {
		t.Fatal(err)
	}
	return sim
}

func instanceStatus(t *testing.T, sim http.Handler, path string) string {
	t.Helper()
	w := serve(t, sim, "GET", path, "")
	var instance computepb.Instance
	if w.Code != 200 {
		t.Fatalf("describe: %d %s", w.Code, w.Body)
	}
	if err := protojson.Unmarshal(w.Body.Bytes(), &instance); err != nil {
		t.Fatal(err)
	}
	return instance.GetStatus()
}

func TestSeededLifecycleAndOperationScope(t *testing.T) {
	sim := seededSimulator(t)
	w := serve(t, sim, "POST", instancePath+"/start", "{}")
	var operation computepb.Operation
	if err := protojson.Unmarshal(w.Body.Bytes(), &operation); err != nil {
		t.Fatal(err)
	}
	if operation.GetStatus() != computepb.Operation_PENDING {
		t.Fatalf("status = %v", operation.GetStatus())
	}
	for range 3 {
		if got := sim.Snapshot().Instances[0].Resource.GetStatus(); got != "PROVISIONING" {
			t.Fatalf("snapshot advanced state: %s", got)
		}
	}
	if got := instanceStatus(t, sim, instancePath); got != "PROVISIONING" {
		t.Fatal(got)
	}
	if got := instanceStatus(t, sim, instancePath); got != "RUNNING" {
		t.Fatal(got)
	}
	opPath := "/compute/v1/projects/compute-project/zones/zone-a/operations/" + operation.GetName()
	for _, want := range []computepb.Operation_Status{computepb.Operation_PENDING, computepb.Operation_DONE} {
		w = serve(t, sim, "GET", opPath, "")
		if err := protojson.Unmarshal(w.Body.Bytes(), &operation); err != nil {
			t.Fatal(err)
		}
		if operation.GetStatus() != want {
			t.Fatalf("operation status = %v, want %v", operation.GetStatus(), want)
		}
	}
	if w = serve(t, sim, "GET", strings.Replace(opPath, "zone-a", "zone-b", 1), ""); w.Code != 404 {
		t.Fatal("wrong-zone operation accepted")
	}
	if err := sim.Reset(fixtureSeed()); err != nil {
		t.Fatal(err)
	}
	if w = serve(t, sim, "GET", opPath, ""); w.Code != 404 {
		t.Fatal("old operation survived reset")
	}
}

func TestResetValidationAndIsolation(t *testing.T) {
	sim := seededSimulator(t)
	seed := fixtureSeed()
	if err := sim.Reset(seed); err != nil {
		t.Fatal(err)
	}
	seed.Instances[0].Resource.Name = proto.String("corrupt")
	snapshot := sim.Snapshot()
	snapshot.Instances[0].Resource.Status = proto.String("corrupt")
	if got := instanceStatus(t, sim, instancePath); got != "TERMINATED" {
		t.Fatal(got)
	}
	for name, change := range map[string]func(*Seed){
		"version":            func(s *Seed) { s.Version = 99 },
		"duplicate instance": func(s *Seed) { s.Instances = append(s.Instances, s.Instances[0]) },
		"missing block":      func(s *Seed) { s.SubBlocks[0].Block = "missing" },
		"empty status":       func(s *Seed) { s.Instances[0].Resource.Status = proto.String("") },
		"invalid transition": func(s *Seed) { s.Instances[0].Actions["start"] = InstanceTransition{Statuses: []string{"INVALID"}} },
	} {
		t.Run(name, func(t *testing.T) {
			bad := fixtureSeed()
			change(&bad)
			if err := sim.Reset(bad); err == nil {
				t.Fatal("invalid seed accepted")
			}
			if got := instanceStatus(t, sim, instancePath); got != "TERMINATED" {
				t.Fatal("failed reset changed state")
			}
		})
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for n := range 20 {
				if n%5 == 0 {
					if err := sim.Reset(fixtureSeed()); err != nil {
						t.Error(err)
					}
				} else {
					if w := serve(t, sim, "POST", instancePath+"/start", "{}"); w.Code != 200 {
						t.Errorf("concurrent start: %d", w.Code)
					}
				}
				sim.Snapshot()
				if w := serve(t, sim, "GET", instancePath, ""); w.Code != 200 {
					t.Errorf("concurrent describe: %d", w.Code)
				}
			}
		})
	}
	wg.Wait()
}

func TestFiltersAndPagination(t *testing.T) {
	sim := seededSimulator(t)
	base := "/compute/v1/projects/compute-project/zones/zone-a/instances"
	for _, tc := range []struct {
		filter string
		count  int
		code   int
	}{
		{`reservationAffinity.values:"projects/owner-id/reservations/res/reservationBlocks/block/reservationSubBlocks/sub"`, 1, 200},
		{`reservationAffinity.values:"projects/other/reservations/res"`, 0, 200},
		{`name eq "work.*"`, 1, 200},
		{`name eq "wor\ker"`, 0, 400},
		{`name eq "\w+"`, 1, 200},
		{`name eq '\w+'`, 1, 200},
		{`name eq "worke\x72"`, 1, 200},
		{`name eq "worker\b"`, 1, 200},
		{`name eq "work\.er"`, 0, 200},
		{`name eq "["`, 0, 400},
		{`unknown = x`, 0, 400},
	} {
		w := serve(t, sim, "GET", base+"?filter="+url.QueryEscape(tc.filter), "")
		if w.Code != tc.code {
			t.Fatalf("filter %s: %d %s", tc.filter, w.Code, w.Body)
		}
		if tc.code != 200 {
			continue
		}
		var list computepb.InstanceList
		if err := protojson.Unmarshal(w.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		if len(list.Items) != tc.count {
			t.Fatalf("filter %s: got %d", tc.filter, len(list.Items))
		}
	}
	seed := fixtureSeed()
	second := seed.Instances[0]
	second.Resource = proto.Clone(second.Resource).(*computepb.Instance)
	second.Resource.Name = proto.String("another")
	second.Resource.Id = proto.Uint64(22)
	seed.Instances = append(seed.Instances, second)
	if err := sim.Reset(seed); err != nil {
		t.Fatal(err)
	}
	w := serve(t, sim, "GET", base+"?maxResults=1", "")
	var list computepb.InstanceList
	if err := protojson.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].GetName() != "another" || list.GetNextPageToken() == "" {
		t.Fatalf("first page: %v", &list)
	}
	w = serve(t, sim, "GET", base+"?maxResults=1&pageToken="+url.QueryEscape(list.GetNextPageToken()), "")
	if err := protojson.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].GetName() != "worker" || list.GetNextPageToken() != "" {
		t.Fatalf("second page: %v", &list)
	}
}

func TestFixtureControlsAndRetry(t *testing.T) {
	sim := seededSimulator(t)
	fixture, err := NewFixture(sim, fixtureSeed(), strings.Repeat("t", 24))
	if err != nil {
		t.Fatal(err)
	}
	control := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+strings.Repeat("t", 24))
		w := httptest.NewRecorder()
		fixture.ServeHTTP(w, r)
		return w
	}
	if w := serve(t, fixture, "POST", "/__fixture/reset", ""); w.Code != 401 {
		t.Fatalf("unauthorized reset: %d", w.Code)
	}
	fault := `{"mode":"response-lost","path":"` + instancePath + `/start"}`
	if w := control("POST", "/__fixture/fault", fault); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	path := instancePath + "/start?requestId=11111111-1111-4111-8111-111111111111"
	if w := serve(t, fixture, "POST", path, "{}"); w.Code != 504 {
		t.Fatalf("response-loss status %d", w.Code)
	}
	if w := serve(t, fixture, "POST", path, "{}"); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	for range 300 {
		serve(t, fixture, "GET", instancePath, "")
	}
	var observation Observation
	if err := json.Unmarshal(control("GET", "/__fixture/state", "").Body.Bytes(), &observation); err != nil {
		t.Fatal(err)
	}
	if observation.TotalRequests != 302 || len(observation.Requests) != 256 || observation.AppliedActions[instancePath+"/start"] != 1 {
		t.Fatalf("receipt/action counts: %+v", observation)
	}
	if w := control("POST", "/__fixture/reset", ""); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if got := instanceStatus(t, fixture, instancePath); got != "TERMINATED" {
		t.Fatal(got)
	}
	if w := control("POST", "/__fixture/fault", `{"mode":"operation-error","path":"`+instancePath+`/start","code":"RESOURCE_OPERATION_RATE_EXCEEDED"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w := serve(t, fixture, "POST", instancePath+"/start", "{}"); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if got := instanceStatus(t, fixture, instancePath); got != "TERMINATED" {
		t.Fatal("failed operation mutated resource")
	}
}

func TestUnknownOperation(t *testing.T) {
	sim := NewGCPSimulator(slogt.New(t), nil)
	w := serve(t, sim, "GET", "/compute/v1/projects/test-project/zones/test-zone/operations/missing", "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown operation: status %d, want 404", w.Code)
	}
}

func TestMutationValidationAndIdempotency(t *testing.T) {
	sim := seededSimulator(t)
	for _, tc := range []struct{ path, body string }{
		{instancePath + "/start?requestId=00000000-0000-0000-0000-000000000000", `{}`},
		{instancePath + "/start", `{"unexpected":true}`},
		{"/compute/v1/projects/owner-project/zones/zone-a/reservations/res/reservationBlocks/block/reservationSubBlocks/sub/reportFaulty", `{"failureComponent":"INVALID","faultReasons":[{"behavior":"SWITCH_FAILURE","description":"test"}]}`},
	} {
		if w := serve(t, sim, "POST", tc.path, tc.body); w.Code != 400 {
			t.Errorf("invalid mutation %s: %d", tc.path, w.Code)
		}
	}
	path := instancePath + "/reportHostAsFaulty?requestId=22222222-2222-4222-8222-222222222222"
	first := serve(t, sim, "POST", path, `{"faultReasons":[{"behavior":"PERFORMANCE","description":"test"}]}`)
	if first.Code != 200 {
		t.Fatal(first.Body.String())
	}
	second := serve(t, sim, "POST", path, `{"faultReasons":[{"description":"test","behavior":"PERFORMANCE"}]}`)
	if second.Code != 200 || second.Body.String() != first.Body.String() {
		t.Fatal("equivalent retry changed operation")
	}
	if w := serve(t, sim, "POST", path, `{"faultReasons":[{"behavior":"PERFORMANCE","description":"different"}]}`); w.Code != 409 {
		t.Fatalf("conflicting retry: %d", w.Code)
	}
}

func TestMalformedAndEmptyFilters(t *testing.T) {
	sim := seededSimulator(t)
	for _, filter := range []string{"()", `name = worker OR `, `name = worker AND ()`} {
		w := serve(t, sim, "GET", "/compute/v1/projects/compute-project/zones/zone-a/instances?filter="+url.QueryEscape(filter), "")
		if w.Code != 400 {
			t.Errorf("malformed filter %q: %d", filter, w.Code)
		}
	}
}

func TestStartInstance(t *testing.T) {
	sim := NewGCPSimulator(slogt.New(t), nil)
	w := serve(t, sim, "POST", "/compute/v1/projects/test-project/zones/test-zone/instances/test-instance/start", "{}")
	if w.Code != http.StatusOK {
		t.Fatalf("start: status %d, body %s", w.Code, w.Body)
	}
}

func TestLegacyInstancesAreIndependent(t *testing.T) {
	instance := NewGCPSimulatorInstance("shared", "n1-standard-1", []computepb.Instance_Status{computepb.Instance_RUNNING, computepb.Instance_REPAIRING}, nil)
	one := NewGCPSimulator(slogt.New(t), []*GCPSimulatorInstance{instance})
	two := NewGCPSimulator(slogt.New(t), []*GCPSimulatorInstance{instance})
	path := "/compute/v1/projects/test-project/zones/test-zone/instances/shared"
	if got := instanceStatus(t, one, path); got != "RUNNING" {
		t.Fatal(got)
	}
	if got := instanceStatus(t, two, path); got != "RUNNING" {
		t.Fatalf("another simulator consumed legacy history: %s", got)
	}
}

func TestListScopeValidation(t *testing.T) {
	sim := seededSimulator(t)
	for _, path := range []string{
		"/compute/v1/projects/missing/zones/zone-a/instances",
		"/compute/v1/projects/owner-project/zones/zone-a/reservations/missing/reservationBlocks",
		"/compute/v1/projects/owner-project/zones/zone-a/reservations/res/reservationBlocks/missing/reservationSubBlocks",
	} {
		if w := serve(t, sim, "GET", path, ""); w.Code != 404 {
			t.Errorf("unknown scope %s: %d", path, w.Code)
		}
	}
}

func TestFixtureFaultIsolation(t *testing.T) {
	seed := fixtureSeed()
	one, err := NewFixture(seededSimulator(t), seed, strings.Repeat("a", 24))
	if err != nil {
		t.Fatal(err)
	}
	two, err := NewFixture(seededSimulator(t), seed, strings.Repeat("b", 24))
	if err != nil {
		t.Fatal(err)
	}
	control := func(handler http.Handler, token, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if w := control(two, strings.Repeat("a", 24), "POST", "/__fixture/reset", ""); w.Code != 401 {
		t.Fatal("another fixture token authorized reset")
	}
	for _, body := range []string{`{"mode":"bad"}`, `{"mode":"service-error","path":"/__fixture/reset"}`, `{"mode":"service-error","path":"/missing"}`, `{"mode":"service-error","unknown":1}`} {
		if w := control(one, strings.Repeat("a", 24), "POST", "/__fixture/fault", body); w.Code != 400 {
			t.Fatalf("invalid fault accepted: %s", body)
		}
	}
	if w := control(one, strings.Repeat("a", 24), "POST", "/__fixture/fault", `{"mode":"service-error","path":"`+instancePath+`/start"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	serve(t, one, "GET", instancePath, "")
	if w := serve(t, one, "POST", instancePath+"/start", "{}"); w.Code != 503 {
		t.Fatalf("service fault status %d", w.Code)
	}
	if got := instanceStatus(t, one, instancePath); got != "TERMINATED" {
		t.Fatal("service fault mutated resource")
	}
	if w := serve(t, one, "POST", instancePath+"/start", "{}"); w.Code != 200 {
		t.Fatal("one-shot fault persisted")
	}
	if got := instanceStatus(t, two, instancePath); got != "TERMINATED" {
		t.Fatal("fixtures share state")
	}
}

func TestInvalidFilter(t *testing.T) {
	sim := NewGCPSimulator(slogt.New(t), nil)
	w := serve(t, sim, "GET", "/compute/v1/projects/test-project/zones/test-zone/instances?filter=unknown%3Dvalue", "")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unknown filter: status %d, want 400", w.Code)
	}
}

type blockedBody struct {
	io.Reader
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockedBody) Read(p []byte) (int, error) {
	b.once.Do(func() { close(b.entered); <-b.release })
	return b.Reader.Read(p)
}

type blockedResponse struct {
	*httptest.ResponseRecorder
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (w *blockedResponse) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.entered); <-w.release })
	return w.ResponseRecorder.Write(p)
}

func TestClientIODoesNotBlockRequests(t *testing.T) {
	for _, mode := range []string{"simulator", "fixture", "fixture-control"} {
		for _, direction := range []string{"read", "write"} {
			t.Run(mode+"/"+direction, func(t *testing.T) {
				var handler http.Handler = seededSimulator(t)
				token := strings.Repeat("t", 24)
				if mode != "simulator" {
					fixture, err := NewFixture(handler.(*GCPSimulator), fixtureSeed(), token)
					if err != nil {
						t.Fatal(err)
					}
					handler = fixture
				}
				path, body := instancePath+"/start", "{}"
				if mode == "fixture-control" {
					path, body = "/__fixture/fault", `{"mode":""}`
				}
				request := httptest.NewRequest("POST", path, strings.NewReader(body))
				request.Header.Set("Authorization", "Bearer "+token)
				entered, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
				var probeFinished chan struct{}
				defer func() {
					close(release)
					<-finished
					if probeFinished != nil {
						<-probeFinished
					}
				}()
				var writer http.ResponseWriter = httptest.NewRecorder()
				if direction == "read" {
					request.Body = io.NopCloser(&blockedBody{Reader: strings.NewReader(body), entered: entered, release: release})
				} else {
					writer = &blockedResponse{ResponseRecorder: httptest.NewRecorder(), entered: entered, release: release}
				}
				go func() { defer close(finished); handler.ServeHTTP(writer, request) }()
				select {
				case <-entered:
				case <-time.After(5 * time.Second):
					t.Fatal("request never reached client I/O")
				}
				probe := httptest.NewRequest("GET", instancePath, nil)
				if mode != "simulator" {
					probe = httptest.NewRequest("GET", "/__fixture/state", nil)
					probe.Header.Set("Authorization", "Bearer "+token)
				}
				result := make(chan int, 1)
				probeFinished = make(chan struct{})
				go func() {
					defer close(probeFinished)
					w := httptest.NewRecorder()
					handler.ServeHTTP(w, probe)
					result <- w.Code
				}()
				select {
				case status := <-result:
					if status != 200 {
						t.Fatalf("concurrent request: %d", status)
					}
				case <-time.After(time.Second):
					t.Fatal("client I/O blocked another request")
				}
			})
		}
	}
}

func TestReceiptBodiesAreBounded(t *testing.T) {
	sim := seededSimulator(t)
	fixture, err := NewFixture(sim, fixtureSeed(), strings.Repeat("t", 24))
	if err != nil {
		t.Fatal(err)
	}
	body := `{"faultReasons":[{"behavior":"PERFORMANCE","description":"` + strings.Repeat("x", 64<<10) + `"}]}`
	for range 260 {
		if w := serve(t, fixture, "POST", instancePath+"/reportHostAsFaulty", body); w.Code != 200 {
			t.Fatalf("report status %d", w.Code)
		}
	}
	w := serve(t, fixture, "GET", instancePath+"?ignored="+strings.Repeat("q", 64<<10), "")
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	r := httptest.NewRequest("GET", "/__fixture/state", nil)
	r.Header.Set("Authorization", "Bearer "+strings.Repeat("t", 24))
	w = httptest.NewRecorder()
	fixture.ServeHTTP(w, r)
	if w.Body.Len() > 4<<20 {
		t.Fatalf("receipt observation retained %d bytes", w.Body.Len())
	}
	var state struct {
		Accepted uint64 `json:"accepted_operations"`
		Total    uint64 `json:"total_requests"`
		Dropped  uint64 `json:"dropped_requests"`
		Requests []struct {
			Body      json.RawMessage `json:"body"`
			Preview   string          `json:"body_preview"`
			Digest    string          `json:"body_sha256"`
			Bytes     int             `json:"body_bytes"`
			Truncated bool            `json:"body_truncated"`
			Query     string          `json:"query"`
		} `json:"requests"`
	}
	if err = json.Unmarshal(w.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if state.Accepted != 260 || state.Total != 261 || state.Dropped != 5 || len(state.Requests) != 256 {
		t.Fatalf("receipt counts: %d %d %d %d", state.Accepted, state.Total, state.Dropped, len(state.Requests))
	}
	first := state.Requests[0]
	if len(first.Body) != 0 || !first.Truncated || first.Bytes != len(body) || first.Digest != fmt.Sprintf("%x", sha256.Sum256([]byte(body))) || len(first.Preview) > 4096 || !strings.HasPrefix(body, first.Preview) || first.Preview == "" {
		t.Fatalf("large body evidence: %+v", first)
	}
	if len(state.Requests[255].Query) > 4096 {
		t.Fatal("unbounded request query")
	}
}
