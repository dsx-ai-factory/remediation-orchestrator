// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nautobot

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// NautobotMockServer encapsulates the mock Nautobot API server for testing.
type NautobotMockServer struct {
	t                *testing.T
	testTags         []Tag
	testStatuses     []Status
	testDcimDevice   DcimDevice
	testNvlinkDomain NvlinkDomain
	server           *httptest.Server

	mu                    sync.Mutex
	topologyInterfaces    []TopologyInterface
	topologyInterfacesRaw string
	topologyDomains       []NvlinkDomain
	registryDevices       []RegistryDevice
	interfacesQueryCount  int
	domainsQueryCount     int
}

// SetRegistryFixtures makes the server answer the registry devices-by-VLAN
// query with the given devices, one cabled interface per device.
func (m *NautobotMockServer) SetRegistryFixtures(devices []RegistryDevice) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.registryDevices = devices
}

func (m *NautobotMockServer) serveRegistryDevices(w http.ResponseWriter) {
	m.mu.Lock()
	devices := m.registryDevices
	m.mu.Unlock()

	interfaces := make([]map[string]interface{}, 0, len(devices))
	for _, device := range devices {
		interfaces = append(interfaces, map[string]interface{}{
			"connected_interface": map[string]interface{}{"device": device},
		})
	}
	m.writeJSON(w, map[string]interface{}{
		"data": map[string]interface{}{"interfaces": interfaces},
	})
}

// SetRawInterfacesResponse serves the given body verbatim for the scope query.
// Struct-built fixtures round-trip through the declared shape and cannot catch
// a field typed against the wrong JSON; a captured response can.
func (m *NautobotMockServer) SetRawInterfacesResponse(body string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.topologyInterfacesRaw = body
}

// SetTopologyFixtures makes the server answer the topology queries from the
// given data instead of the single canned domain.
func (m *NautobotMockServer) SetTopologyFixtures(interfaces []TopologyInterface, domains []NvlinkDomain) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.topologyInterfaces = interfaces
	m.topologyDomains = domains
}

// InterfacesQueryCount reports how many times the scope query has been served.
func (m *NautobotMockServer) InterfacesQueryCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.interfacesQueryCount
}

// DomainsQueryCount reports how many times the membership query has been served.
func (m *NautobotMockServer) DomainsQueryCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.domainsQueryCount
}

func (m *NautobotMockServer) serveInterfaces(w http.ResponseWriter) {
	m.mu.Lock()
	m.interfacesQueryCount++
	interfaces := m.topologyInterfaces
	raw := m.topologyInterfacesRaw
	m.mu.Unlock()

	if raw != "" {
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, raw); err != nil {
			m.t.Logf("failed to write raw interfaces response: %v", err)
		}
		return
	}

	m.writeJSON(w, map[string]interface{}{
		"data": map[string]interface{}{"interfaces": interfaces},
	})
}

// serveDomainsById returns only the requested domains, so tests can tell
// scoped fetches from unscoped ones. Reports false when no topology fixtures
// are set, leaving the canned single-domain response to the caller.
func (m *NautobotMockServer) serveDomainsById(w http.ResponseWriter, variables map[string]interface{}) bool {
	m.mu.Lock()
	m.domainsQueryCount++
	domains := m.topologyDomains
	m.mu.Unlock()

	if domains == nil {
		return false
	}

	wanted := make(map[string]bool)
	if raw, ok := variables["ids"].([]interface{}); ok {
		for _, id := range raw {
			if s, ok := id.(string); ok {
				wanted[s] = true
			}
		}
	}

	matched := make([]NvlinkDomain, 0, len(domains))
	for _, d := range domains {
		if wanted[d.Id] {
			matched = append(matched, d)
		}
	}
	m.writeJSON(w, map[string]interface{}{
		"data": map[string]interface{}{"nvlink_domains": matched},
	})
	return true
}

// Helper constructors for mock data
func (m *NautobotMockServer) newDcimDevice(depth int, nesting int) DcimDevice {
	// Subtract nesting level before passing depth
	testDcimDevice := &m.testDcimDevice
	var tags []Tag
	var status Status
	var role Role
	actualDepth := depth - nesting + 1
	if actualDepth < 0 {
		actualDepth = 0
	}
	switch actualDepth {
	case 0:
		return DcimDevice{Id: testDcimDevice.Id}
	case 1:
		for _, tag := range testDcimDevice.Tags {
			tags = append(tags, Tag{Id: tag.Id})
		}
		status = Status{Id: testDcimDevice.Status.Id}
		role = Role{Id: testDcimDevice.Role.Id}
	default:
		for _, tag := range testDcimDevice.Tags {
			tags = append(tags, Tag{Id: tag.Id, Name: tag.Name})
		}
		status = Status{Id: testDcimDevice.Status.Id, Name: testDcimDevice.Status.Name}
		role = Role{Id: testDcimDevice.Role.Id, Name: testDcimDevice.Role.Name}
	}
	return DcimDevice{
		Id:           testDcimDevice.Id,
		Name:         testDcimDevice.Name,
		ObjectType:   testDcimDevice.ObjectType,
		Status:       status,
		Tags:         tags,
		Role:         role,
		CustomFields: testDcimDevice.CustomFields,
	}
}

func (m *NautobotMockServer) newNvlinkDomain(depth int) NvlinkDomain {
	testNvlinkDomain := &m.testNvlinkDomain
	var members []DcimDevice
	var tags []Tag
	var status Status
	var role Role
	switch depth {
	case 0:
		members = []DcimDevice{m.newDcimDevice(depth, 1)}
		for _, tag := range testNvlinkDomain.Tags {
			tags = append(tags, Tag{Id: tag.Id})
		}
		status = Status{Id: testNvlinkDomain.Status.Id}
		return NvlinkDomain{
			Id:         testNvlinkDomain.Id,
			ObjectType: testNvlinkDomain.ObjectType,
			Name:       testNvlinkDomain.Name,
			Members:    members,
			Status:     status,
			Role:       role,
			Tags:       tags,
		}
	default:
		members = []DcimDevice{m.newDcimDevice(depth, 1)}
		for _, tag := range testNvlinkDomain.Tags {
			tags = append(tags, Tag{Id: tag.Id, Name: tag.Name})
		}
		status = Status{Id: testNvlinkDomain.Status.Id, Name: testNvlinkDomain.Status.Name}
	}

	return NvlinkDomain{
		Id:         testNvlinkDomain.Id,
		ObjectType: testNvlinkDomain.ObjectType,
		Name:       testNvlinkDomain.Name,
		Members:    members,
		Status:     status,
		Role:       role,
		Tags:       tags,
	}
}

func (m *NautobotMockServer) writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		m.t.Logf("failed to encode response: %v", err)
	}
}

func (m *NautobotMockServer) getDepth(r *http.Request) int {
	if d := r.URL.Query().Get("depth"); d != "" {
		if v, ok := parseDepth(d); ok {
			return v
		}
	}
	return 0
}

func NewNautobotMockServer(t *testing.T) *NautobotMockServer {
	testTags := []Tag{{Id: "tag1", Name: "test-tag"}, {Id: "tag2", Name: "new-tag"}}
	testStatuses := []Status{{Id: "active", Name: "Active"}, {Id: "offline", Name: "Offline"}}
	testDcimDevice := DcimDevice{
		Id:           "device-1",
		ObjectType:   "DeviceType",
		CustomFields: CustomFields{ResourceInfo: ResourceInfo{Id: "instance-1"}},
		Name:         "test-device-1",
		Role:         Role{Id: "role-1", Name: "test-role"},
		Status:       testStatuses[0],
		Tags:         []Tag{testTags[0]},
	}
	testNvlinkDomain := NvlinkDomain{
		Id:         "domain-1",
		ObjectType: "NVLinkDomainType",
		Name:       "test-domain",
		Members:    []DcimDevice{testDcimDevice},
		Role:       Role{Id: "role-1", Name: "test-role"},
		Status:     testStatuses[0],
		Tags:       []Tag{testTags[0]},
	}
	return &NautobotMockServer{
		t:                t,
		testTags:         testTags,
		testStatuses:     testStatuses,
		testDcimDevice:   testDcimDevice,
		testNvlinkDomain: testNvlinkDomain,
	}
}

func (m *NautobotMockServer) Start() *httptest.Server {
	m.server = httptest.NewServer(m.GetHandler())
	return m.server
}

func (m *NautobotMockServer) Close() {
	if m.server != nil {
		m.server.Close()
	}
}

// Add device-specific patch handler
func (m *NautobotMockServer) readAndApplyPatchBodyDevice(r *http.Request) error {
	return m.readAndApplyPatchBodyGeneric(r, &m.testDcimDevice.Status, &m.testDcimDevice.Tags)
}

// Add domain-specific patch handler
func (m *NautobotMockServer) readAndApplyPatchBodyDomain(r *http.Request) error {
	return m.readAndApplyPatchBodyGeneric(r, &m.testNvlinkDomain.Status, &m.testNvlinkDomain.Tags)
}

// Internal generic patch handler
func (m *NautobotMockServer) readAndApplyPatchBodyGeneric(r *http.Request, currentStatus *Status, currentTags *[]Tag) error {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return fmt.Errorf("failed to read patch body: %v", err)
	}
	patch := struct {
		Status *Status `json:"status,omitempty"`
		Tags   *[]Tag  `json:"tags,omitempty"`
	}{}
	if err := json.Unmarshal(body, &patch); err != nil {
		return fmt.Errorf("failed to decode patch body: %s %v", body, err)
	}
	if patch.Status != nil {
		for _, s := range m.testStatuses {
			if s.Id == patch.Status.Id {
				*currentStatus = s
				break
			}
		}
	}
	if patch.Tags != nil {
		var newTags []Tag
		for _, t := range *patch.Tags {
			for _, testTag := range m.testTags {
				if t.Id == testTag.Id {
					newTags = append(newTags, testTag)
				}
			}
		}
		*currentTags = newTags
	}
	return nil
}

func (m *NautobotMockServer) GetHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Token testtoken0123456789012345678901234567890" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/redirect":
			w.WriteHeader(http.StatusMovedPermanently)
			w.Header().Set("Location", "/api/redirect/")
			return
		case "/api" + dcimDevicesPath:
			depth := m.getDepth(r)
			m.writeJSON(w, dcimSearchResult{
				Devices: []DcimDevice{m.newDcimDevice(depth, 0)},
			})
			return
		case "/api" + dcimDevicesPath + "device-1/":
			switch r.Method {
			case http.MethodGet:
				depth := m.getDepth(r)
				d := m.newDcimDevice(depth, 0)
				m.writeJSON(w, &d)
				return
			case http.MethodPatch:
				if err := m.readAndApplyPatchBodyDevice(r); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					m.t.Logf("%v", err)
					return
				}
				m.writeJSON(w, &m.testDcimDevice)
				return
			}
		case "/api" + statusesPath:
			m.writeJSON(w, getStatusesResult{
				Data: struct {
					Statuses []Status `json:"statuses"`
				}{
					Statuses: m.testStatuses,
				},
			})
			return
		case "/api" + tagsPath:
			m.writeJSON(w, getTagsResult{
				Data: struct {
					Tags []Tag `json:"tags"`
				}{
					Tags: m.testTags,
				},
			})
			return
		case "/api" + nvlinkDomainsPath:
			depth := m.getDepth(r)
			m.writeJSON(w, GetNvlinkDomainsResult{
				Data: struct {
					NvlinkDomains []NvlinkDomain `json:"nvlink_domains"`
				}{
					NvlinkDomains: []NvlinkDomain{m.newNvlinkDomain(depth)},
				},
			})
			return
		case "/api" + nvlinkDomainsPath + "domain-1/":
			switch r.Method {
			case http.MethodGet:
				depth := m.getDepth(r)
				d := m.newNvlinkDomain(depth)
				m.writeJSON(w, &d)
				return
			case http.MethodPatch:
				if err := m.readAndApplyPatchBodyDomain(r); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					m.t.Logf("%v", err)
					return
				}
				m.writeJSON(w, &m.testNvlinkDomain)
				return
			}
		case "/api/graphql/":
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			var req struct {
				Query     string                 `json:"query"`
				Variables map[string]interface{} `json:"variables"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				m.t.Logf("failed to decode graphql body: %v", err)
				return
			}

			// Mock responses for supported queries
			if req.Query != "" {
				// registry devices by vlan; checked before the topology scope
				// query because both select interfaces(untagged_vlan) — only
				// the registry one asks for asset_tag
				if strings.Contains(req.Query, "interfaces(") && strings.Contains(req.Query, "asset_tag") {
					m.serveRegistryDevices(w)
					return
				}
				// interfaces by vlan; checked first because the query body also
				// mentions device and nvlink_domain
				if strings.Contains(req.Query, "interfaces(") {
					m.serveInterfaces(w)
					return
				}
				// nvlink_domains
				if strings.Contains(req.Query, "nvlink_domains") {
					if m.serveDomainsById(w, req.Variables) {
						return
					}
					m.writeJSON(w, map[string]interface{}{
						"data": map[string]interface{}{
							"nvlink_domains": []NvlinkDomain{m.testNvlinkDomain},
						},
					})
					return
				}
				// devices all
				if strings.Contains(req.Query, "devices") {
					m.writeJSON(w, map[string]interface{}{
						"data": map[string]interface{}{
							"devices": []DcimDevice{m.testDcimDevice},
						},
					})
					return
				}
				// devices get by id
				if strings.Contains(req.Query, "device") {
					m.writeJSON(w, map[string]interface{}{
						"data": map[string]interface{}{
							"device": m.testDcimDevice,
						},
					})
					return
				}
				// statuses
				if strings.Contains(req.Query, "statuses") {
					m.writeJSON(w, map[string]interface{}{
						"data": map[string]interface{}{
							"statuses": m.testStatuses,
						},
					})
					return
				}
				// tags
				if strings.Contains(req.Query, "tags") {
					m.writeJSON(w, map[string]interface{}{
						"data": map[string]interface{}{
							"tags": m.testTags,
						},
					})
					return
				}
			}
		}
		w.WriteHeader(http.StatusNotFound)
	})
}

// Helper for parsing depth query param
func parseDepth(s string) (int, bool) {
	if s == "" {
		return 1, true
	}
	var v int
	_, err := fmt.Sscanf(s, "%d", &v)
	return v, err == nil
}
