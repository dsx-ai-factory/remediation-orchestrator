// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package bcmsim

import (
	"encoding/json"
	"fmt"
	"log/slog"
	mrand "math/rand"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/bcm"
)

const (
	BcmNodeStatusClosed = "CLOSED"
	BcmNodeStatusDown   = "DOWN"
)

// CloseCall records requests so integration tests can verify Remediation Orchestrator's RPC mapping.
type CloseCall struct {
	DeviceUUIDs   []string
	UserMessage   string
	UpdateMessage bool
}

// BCMSimulator serves an in-memory subset of the BCM JSON-RPC API.
type BCMSimulator struct {
	mux  *http.ServeMux
	name string

	certFilePath string
	keyFilePath  string

	mu                sync.RWMutex
	nodes             map[string]cloudNode
	nodeStatuses      map[string]bcm.GuiNodeStatus
	gpuMemoryClusters map[string]bcm.OCIGPUMemoryCluster
	categories        []bcm.Category
	closeCalls        []CloseCall

	// availableServices tracks which services are explicitly unavailable (false)
	// Services not in this map are available by default (return true)
	// Set via SetServiceAvailable
	availableServices map[string]bool
}

// New creates a BCM simulator populated with example nodes.
func New() *BCMSimulator {
	s := &BCMSimulator{
		mux:               http.NewServeMux(),
		nodes:             make(map[string]cloudNode),
		nodeStatuses:      make(map[string]bcm.GuiNodeStatus),
		gpuMemoryClusters: make(map[string]bcm.OCIGPUMemoryCluster),
		availableServices: make(map[string]bool),
	}
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		slog.Info("health check called")
		w.WriteHeader(http.StatusOK)
	})
	s.mux.HandleFunc("POST /json", s.handleJson)

	s.fakeCategories()
	s.fakeData(10)
	s.fakeMiniSlurmData(4)

	return s
}

func (s *BCMSimulator) fakeMiniSlurmData(num int) {
	for i := 1; i <= num; i++ {
		nodeName := fmt.Sprintf("worker-%d", i)
		nodeUUID := uuid.NewString()
		s.nodes[nodeName] = cloudNode{
			Node: bcm.Node{
				Hostname:     nodeName,
				UUID:         nodeUUID,
				ChildType:    "ComputeNode",
				CategoryUUID: s.categories[0].UUID,
				Interfaces: []bcm.Interface{
					{IP: fmt.Sprintf("192.0.2.%d", i)},
				},
			},
			CloudSettings: bcm.OCISettings{
				InstanceID: fmt.Sprintf("local-worker-%d", i),
				Provider:   "local",
			},
		}
		s.nodeStatuses[nodeUUID] = bcm.GuiNodeStatus{
			UUID:   uuid.NewString(),
			NodeID: nodeUUID,
			Status: bcm.DeviceStatus{
				UUID:                    uuid.NewString(),
				Status:                  BcmNodeStatusDown,
				ReportedStatus:          BcmNodeStatusDown,
				ReportedStatusTimestamp: uint64(time.Now().Unix()),
			},
		}
	}
}

// ServeHTTP handles BCM simulator requests.
func (s *BCMSimulator) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

// UpdateNodeStatusArgs describes node status fields to change.
type UpdateNodeStatusArgs struct {
	Status string
	Uptime *uint64
}

// UpdateNodeStatus changes the status or uptime of an example node.
func (s *BCMSimulator) UpdateNodeStatus(node string, args UpdateNodeStatusArgs) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	n, ok := s.nodes[node]
	if !ok {
		return fmt.Errorf("node not found: %s", node)
	}

	nodeUUID := n.UUID
	ns, ok := s.nodeStatuses[nodeUUID]
	if !ok {
		return fmt.Errorf("node status not found: %s", nodeUUID)
	}

	if args.Status != "" {
		ns.Status.Status = args.Status
		ns.Status.ReportedStatus = args.Status
	}
	if args.Uptime != nil {
		ns.Uptime = *args.Uptime
	}

	s.nodeStatuses[nodeUUID] = ns
	return nil
}

// GetInstanceID returns the example cloud instance ID for a node.
func (s *BCMSimulator) GetInstanceID(node string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	n, ok := s.nodes[node]
	if !ok {
		return "", fmt.Errorf("node not found: %s", node)
	}

	return n.CloudSettings.InstanceID, nil
}

// UpdateInstanceID changes the example cloud instance ID for a node.
func (s *BCMSimulator) UpdateInstanceID(node, instanceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	n, ok := s.nodes[node]
	if !ok {
		return fmt.Errorf("node not found: %s", node)
	}

	n.CloudSettings.InstanceID = instanceID
	s.nodes[node] = n
	return nil
}

func (s *BCMSimulator) ClearCompartmentID(node string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	n, ok := s.nodes[node]
	if !ok {
		return fmt.Errorf("node not found: %s", node)
	}

	n.CloudSettings.CompartmentID = ""
	s.nodes[node] = n
	return nil
}

// GetCategories returns a snapshot of the simulator's BCM categories.
func (s *BCMSimulator) GetCategories() []bcm.Category {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]bcm.Category, len(s.categories))
	copy(result, s.categories)
	return result
}

// GetNode returns an example node by hostname.
func (s *BCMSimulator) GetNode(node string) (*bcm.Node, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	n, ok := s.nodes[node]
	if !ok {
		return nil, fmt.Errorf("node not found: %s", node)
	}

	return &n.Node, nil
}

// GetNodeStatus returns the BCM status for an example node.
func (s *BCMSimulator) GetNodeStatus(node string) (*bcm.GuiNodeStatus, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	n, ok := s.nodes[node]
	if !ok {
		return nil, fmt.Errorf("node not found: %s", node)
	}

	nodeUUID := n.UUID
	ns, ok := s.nodeStatuses[nodeUUID]
	if !ok {
		return nil, fmt.Errorf("node status not found: %s", nodeUUID)
	}

	return &ns, nil
}

// GetCloseCalls returns snapshots so integration tests cannot mutate simulator state.
func (s *BCMSimulator) GetCloseCalls() []CloseCall {
	s.mu.RLock()
	defer s.mu.RUnlock()

	calls := make([]CloseCall, len(s.closeCalls))
	for i, call := range s.closeCalls {
		calls[i] = call
		calls[i].DeviceUUIDs = append([]string(nil), call.DeviceUUIDs...)
	}
	return calls
}

type cloudNode struct {
	bcm.Node
	CloudSettings bcm.OCISettings `json:"cloudSettings"`
}

func (s *BCMSimulator) fakeData(num int) {
	for i := 0; i < num; i++ {
		nodeName := fmt.Sprintf("node%04d", i)
		nodeUUID := uuid.New().String()
		gpuMemoryClusterName := uuid.NewString()
		s.nodes[nodeName] = cloudNode{
			Node: bcm.Node{
				Hostname:     nodeName,
				UUID:         nodeUUID,
				ChildType:    "ComputeNode",
				CategoryUUID: s.categories[0].UUID,
				Interfaces: []bcm.Interface{
					{
						IP: fmt.Sprintf("10.0.0.%04d", i),
					},
				},
			},
			CloudSettings: bcm.OCISettings{
				CompartmentID:    uuid.New().String(),
				InstanceID:       fmt.Sprintf("instance-%d", i),
				GpuMemoryCluster: gpuMemoryClusterName,
				Provider:         "oci",
			},
		}

		s.gpuMemoryClusters[gpuMemoryClusterName] = bcm.OCIGPUMemoryCluster{
			GpuMemoryClusterName: gpuMemoryClusterName,
			GpuMemoryClusterID:   uuid.New().String(),
			GpuMemoryFabricID:    uuid.New().String(),
		}

		s.nodeStatuses[nodeUUID] = bcm.GuiNodeStatus{
			UUID:   uuid.NewString(),
			NodeID: nodeUUID,
			Status: bcm.DeviceStatus{
				UUID:                    uuid.New().String(),
				Status:                  bcm.BcmNodeStatusUp,
				ReportedStatus:          bcm.BcmNodeStatusUp,
				ReportedStatusTimestamp: uint64(time.Now().Unix()),
			},
			Uptime: uint64(mrand.Intn(24*60+1)+60) * 60, // 60 mins and 1 day
		}
	}

	// add node that hasn't been powered on yet
	newNode := cloudNode{
		Node: bcm.Node{
			Hostname:     "new-node-01",
			UUID:         uuid.NewString(),
			ChildType:    "ComputeNode",
			CategoryUUID: s.categories[0].UUID,
			Interfaces: []bcm.Interface{
				{
					IP: "0.0.0.0",
				},
			},
		},
		CloudSettings: bcm.OCISettings{
			CompartmentID:    uuid.NewString(),
			InstanceID:       fmt.Sprintf("instance-%d", len(s.nodes)),
			GpuMemoryCluster: s.nodes["node0000"].CloudSettings.GpuMemoryCluster,
			Provider:         "oci",
		},
	}
	newNodeStatus := bcm.GuiNodeStatus{
		UUID:   uuid.NewString(),
		NodeID: newNode.UUID,
		Status: bcm.DeviceStatus{
			UUID:                    uuid.NewString(),
			Status:                  bcm.BcmNodeStatusUp,
			ReportedStatus:          bcm.BcmNodeStatusUp,
			ReportedStatusTimestamp: uint64(time.Now().Unix()),
		},
		Uptime: uint64(mrand.Intn(24*60+1)+60) * 60, // 60 mins and 1 day
	}
	s.nodes[newNode.Hostname] = newNode
	s.nodeStatuses[newNode.UUID] = newNodeStatus

	// add a non-GPU "service" node
	mgmtNode := cloudNode{
		Node: bcm.Node{
			Hostname:  "mgmt-01",
			UUID:      uuid.NewString(),
			ChildType: "HeadNode",
		},
		CloudSettings: bcm.OCISettings{
			CompartmentID:    uuid.NewString(),
			InstanceID:       fmt.Sprintf("instance-%d", len(s.nodes)),
			GpuMemoryCluster: uuid.Nil.String(),
			Provider:         "oci",
		},
	}
	mgtmNodeStatus := bcm.GuiNodeStatus{
		UUID:   uuid.NewString(),
		NodeID: mgmtNode.UUID,
		Status: bcm.DeviceStatus{
			UUID:                    uuid.NewString(),
			Status:                  bcm.BcmNodeStatusUp,
			ReportedStatus:          bcm.BcmNodeStatusUp,
			ReportedStatusTimestamp: uint64(time.Now().Unix()),
		},
		Uptime: uint64(mrand.Intn(24*60+1)+60) * 60, // 60 mins and 1 day
	}
	s.nodes[mgmtNode.Hostname] = mgmtNode
	s.nodeStatuses[mgmtNode.UUID] = mgtmNodeStatus
}

func (s *BCMSimulator) fakeCategories() {
	s.categories = []bcm.Category{
		{UUID: uuid.NewString(), Name: "gpu-compute"},
		{UUID: uuid.NewString(), Name: "login"},
		{UUID: uuid.NewString(), Name: "fact"},
	}
}

type rpcRequest struct {
	Service string          `json:"service"`
	Call    string          `json:"call"`
	Args    json.RawMessage `json:"args"`
}

func (s *BCMSimulator) handleJson(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()

	var rpc rpcRequest
	if err := json.NewDecoder(r.Body).Decode(&rpc); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Handle "available" call - can be called on any service
	if strings.EqualFold(rpc.Call, bcm.BcmAvailableCall) {
		s.available(w, r, &rpc)
		return
	}

	switch strings.ToLower(rpc.Service) {
	case bcm.BcmCloudService:
		switch strings.ToLower(rpc.Call) {
		case strings.ToLower(bcm.BcmCloudServiceTerminateCall):
			s.terminateNode(w, r, &rpc)
			return

		case strings.ToLower(bcm.BcmCloudServiceGetOCIGpuMemoryClusterCall):
			s.getOCIGpuMemoryCluster(w, r, &rpc)
			return
		}
	case bcm.BcmDeviceService:
		switch strings.ToLower(rpc.Call) {
		case strings.ToLower(bcm.BcmDeviceServiceGetCategoriesCall):
			s.getCategories(w, r, &rpc)
			return
		case strings.ToLower(bcm.BcmDeviceServiceGetCloudNodeCall):
			s.getCloudNode(w, r, &rpc)
			return
		case strings.ToLower(bcm.BcmDeviceServiceGetComputeNodesCall):
			s.getComputeNodes(w, r, &rpc)
			return
		case strings.ToLower(bcm.BcmDeviceServiceGetNodeCall):
			s.getNode(w, r, &rpc)
			return
		case strings.ToLower(bcm.BcmDeviceServiceGetNodesCall):
			s.getNodes(w, r, &rpc)
			return
		case strings.ToLower(bcm.BcmDeviceServiceGetSysInfoCollectorsCall):
			s.getSysInfoCollectors(w, r, &rpc)
			return
		case strings.ToLower(bcm.BcmDeviceServicePowerOperationCall), strings.ToLower(bcm.BcmDeviceServicePpoweroperationCall):
			s.powerOperation(w, r, &rpc)
			return
		case strings.ToLower(bcm.BcmDeviceServicePrebootCall):
			s.prebootNode(w, r, &rpc)
			return
		}
	case bcm.BcmGuiService:
		switch strings.ToLower(rpc.Call) {
		case strings.ToLower(bcm.BcmGuiServiceGetNodeStatusCall):
			s.getNodeStatus(w, r, &rpc)
			return
		}
	case bcm.BcmMainService:
		switch strings.ToLower(rpc.Call) {
		case strings.ToLower(bcm.BcmMainServiceGetServerStatusCall):
			s.getServerStatus(w, r, &rpc)
			return
		}
	case bcm.BcmStatusService:
		switch strings.ToLower(rpc.Call) {
		case strings.ToLower(bcm.BcmStatusServiceCloseCall):
			s.closeNode(w, r, &rpc)
			return
		}
	}

	http.Error(w, fmt.Sprintf("unknown service: %s and/or call: %s", rpc.Service, rpc.Call), http.StatusBadRequest)
}

func (s *BCMSimulator) getCategories(w http.ResponseWriter, _ *http.Request, _ *rpcRequest) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	bytes, err := json.Marshal(s.categories)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Write(bytes)
}

func (s *BCMSimulator) getCloudNode(w http.ResponseWriter, r *http.Request, rpc *rpcRequest) {
	var args []string
	if err := json.Unmarshal(rpc.Args, &args); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	slog.Info("getCloudNode", "args", args)

	if len(args) != 1 {
		http.Error(w, fmt.Sprintf("expected 1 argument, got %d", len(args)), http.StatusBadRequest)
		return
	}

	node := args[0]

	s.mu.RLock()
	defer s.mu.RUnlock()

	n, ok := s.nodes[node]
	if !ok {
		http.Error(w, fmt.Sprintf("node not found: %s", node), http.StatusNotFound)
		return
	}

	bytes, err := json.Marshal(n)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Write(bytes)
}

func (s *BCMSimulator) getComputeNodes(w http.ResponseWriter, r *http.Request, rpc *rpcRequest) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	nodes := make([]cloudNode, 0)
	for _, node := range s.nodes {
		nodes = append(nodes, node)
	}

	bytes, err := json.Marshal(nodes)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Write(bytes)
}

func (s *BCMSimulator) getNode(w http.ResponseWriter, r *http.Request, rpc *rpcRequest) {
	slog.Info("getNode", "args", rpc.Args)

	var args []string
	if err := json.Unmarshal(rpc.Args, &args); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(args) != 1 {
		http.Error(w, fmt.Sprintf("expected 1 argument, got %d", len(args)), http.StatusBadRequest)
		return
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	node := args[0]
	nodeInfo, ok := s.nodes[node]
	if !ok {
		http.Error(w, fmt.Sprintf("node not found: %s", node), http.StatusNotFound)
		return
	}

	bytes, err := json.Marshal(nodeInfo)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Write(bytes)
}

func (s *BCMSimulator) getNodeStatus(w http.ResponseWriter, r *http.Request, rpc *rpcRequest) {
	var args [][]string
	if err := json.Unmarshal(rpc.Args, &args); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(args) != 1 {
		http.Error(w, fmt.Sprintf("expected 1 argument, got %d", len(args)), http.StatusBadRequest)
		return
	}

	nodeUUIDs := args[0]

	s.mu.RLock()
	defer s.mu.RUnlock()

	var nodeStatuses []bcm.GuiNodeStatus
	for _, nodeUUID := range nodeUUIDs {
		nodeStatus, ok := s.nodeStatuses[nodeUUID]
		if !ok {
			http.Error(w, fmt.Sprintf("node not found: %s", nodeUUID), http.StatusNotFound)
			return
		}
		nodeStatuses = append(nodeStatuses, nodeStatus)
	}

	bytes, err := json.Marshal(nodeStatuses)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Write(bytes)
}

func (s *BCMSimulator) powerOperation(w http.ResponseWriter, r *http.Request, rpc *rpcRequest) {
	var args []bcm.PowerOperation
	if err := json.Unmarshal(rpc.Args, &args); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(args) != 1 {
		http.Error(w, fmt.Sprintf("expected 1 argument, got %d", len(args)), http.StatusBadRequest)
		return
	}

	slog.Info("powerOperation", "args", args)

	switch strings.ToLower(args[0].Operation) {
	case "on":
		s.powerOnNode(args, w, r, rpc)
	case "off":
		s.powerOffNode(args, w, r, rpc)
	case "reset":
		s.powerCycleNode(args, w, r, rpc)
	default:
		http.Error(w, fmt.Sprintf("unknown operation: %s", args[0].Operation), http.StatusBadRequest)
		return
	}
}

func (s *BCMSimulator) powerOnNode(args []bcm.PowerOperation, w http.ResponseWriter, r *http.Request, rpc *rpcRequest) {
	if len(args) != 1 {
		http.Error(w, fmt.Sprintf("expected 1 argument, got %d", len(args)), http.StatusBadRequest)
		return
	}

	op := args[0]

	s.mu.Lock()
	defer s.mu.Unlock()

	// validating all the nodes exist
	for _, d := range op.Devices {
		nodeStatus, ok := s.nodeStatuses[d]
		if !ok {
			http.Error(w, fmt.Sprintf("node not found: %s", d), http.StatusNotFound)
			return
		}

		nodeStatus.Status.Status = bcm.BcmNodeStatusUp
		nodeStatus.Status.ReportedStatus = bcm.BcmNodeStatusUp
		nodeStatus.Status.ReportedStatusTimestamp = uint64(time.Now().Unix())
		nodeStatus.Uptime = 1
		s.nodeStatuses[d] = nodeStatus
	}

	resp := bcm.PowerOperationResponse{
		Index: 0,
		Count: uint64(len(op.Devices)),
	}

	bytes, err := json.Marshal(resp)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Write(bytes)
}

func (s *BCMSimulator) powerOffNode(args []bcm.PowerOperation, w http.ResponseWriter, r *http.Request, rpc *rpcRequest) {
	if len(args) != 1 {
		http.Error(w, fmt.Sprintf("expected 1 argument, got %d", len(args)), http.StatusBadRequest)
		return
	}

	slog.Info("powerOffNode", "args", args)

	op := args[0]

	s.mu.Lock()
	defer s.mu.Unlock()

	// validating all the nodes exist
	for _, d := range op.Devices {
		n, ok := s.nodeStatuses[d]
		if !ok {
			http.Error(w, fmt.Sprintf("node not found: %s", d), http.StatusNotFound)
			return
		}

		n.Status.Status = BcmNodeStatusDown
		s.nodeStatuses[d] = n

	}

	resp := bcm.PowerOperationResponse{
		Index: 0,
		Count: uint64(len(op.Devices)),
	}

	bytes, err := json.Marshal(resp)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Write(bytes)
}

func (s *BCMSimulator) powerCycleNode(args []bcm.PowerOperation, w http.ResponseWriter, r *http.Request, rpc *rpcRequest) {
	if len(args) != 1 {
		http.Error(w, fmt.Sprintf("expected 1 argument, got %d", len(args)), http.StatusBadRequest)
		return
	}

	slog.Info("powerCycleNode", "args", args)

	op := args[0]

	s.mu.Lock()
	defer s.mu.Unlock()

	// validating all the nodes exist
	for _, d := range op.Devices {
		n, ok := s.nodeStatuses[d]
		if !ok {
			http.Error(w, fmt.Sprintf("node not found: %s", d), http.StatusNotFound)
			return
		}

		n.Status.Status = BcmNodeStatusDown
		n.Uptime = 0
		s.nodeStatuses[d] = n
	}

	resp := bcm.PowerOperationResponse{
		Index: 0,
		Count: uint64(len(op.Devices)),
	}

	bytes, err := json.Marshal(resp)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Write(bytes)
}

func (s *BCMSimulator) prebootNode(w http.ResponseWriter, r *http.Request, rpc *rpcRequest) {
	var args []interface{}
	if err := json.Unmarshal(rpc.Args, &args); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	slog.Info("prebootNode", "args", args)

	if len(args) != 3 {
		http.Error(w, fmt.Sprintf("expected 3 arguments, got %d", len(args)), http.StatusBadRequest)
		return
	}

	// we don't care about the first two arguments
	nodeUUIDs, ok := args[2].([]interface{})
	if !ok {
		slog.Error("failed to parse nodeUUIDs", "nodeUUIDs", args[2])
		http.Error(w, fmt.Sprintf("expected []string, got %T", args[2]), http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// validating all the nodes exist
	for _, v := range nodeUUIDs {
		nodeUUID, ok := v.(string)
		if !ok {
			http.Error(w, fmt.Sprintf("expected string, got %T", v), http.StatusBadRequest)
			return
		}

		if _, ok := s.nodeStatuses[nodeUUID]; !ok {
			http.Error(w, fmt.Sprintf("node not found: %s", nodeUUID), http.StatusNotFound)
			return
		}

		ns := s.nodeStatuses[nodeUUID]
		ns.Status.Status = BcmNodeStatusDown
		ns.Uptime = 0
		s.nodeStatuses[nodeUUID] = ns
	}

	// generating a fake response
	var resp bcm.PRebootResponse
	resp.Success = make([]bool, len(nodeUUIDs))
	resp.Operations = make([]bcm.BlockingOperation, len(nodeUUIDs))
	for i := range nodeUUIDs {
		resp.Success[i] = true
	}

	bytes, err := json.Marshal(resp)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Write(bytes)
}

func (s *BCMSimulator) terminateNode(w http.ResponseWriter, r *http.Request, rpc *rpcRequest) {
	var args [][]string
	if err := json.Unmarshal(rpc.Args, &args); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	slog.Info("terminateNode", "args", args)

	if len(args) != 1 {
		http.Error(w, fmt.Sprintf("expected 1 argument, got %d", len(args)), http.StatusBadRequest)
		return
	}

	nodeUUIDs := args[0]

	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, nodeUUID := range nodeUUIDs {
		if _, ok := s.nodeStatuses[nodeUUID]; !ok {
			http.Error(w, fmt.Sprintf("node not found: %s", nodeUUID), http.StatusNotFound)
			return
		}
	}

	bytes, err := json.Marshal([]string{})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Write(bytes)
}

func (s *BCMSimulator) closeNode(w http.ResponseWriter, _ *http.Request, rpc *rpcRequest) {
	var args []json.RawMessage
	if err := json.Unmarshal(rpc.Args, &args); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(args) != 3 {
		http.Error(w, fmt.Sprintf("expected 3 arguments, got %d", len(args)), http.StatusBadRequest)
		return
	}

	var call CloseCall
	if err := json.Unmarshal(args[0], &call.DeviceUUIDs); err != nil {
		http.Error(w, fmt.Sprintf("invalid devices argument: %v", err), http.StatusBadRequest)
		return
	}
	if err := json.Unmarshal(args[1], &call.UserMessage); err != nil {
		http.Error(w, fmt.Sprintf("invalid userMessage argument: %v", err), http.StatusBadRequest)
		return
	}
	if err := json.Unmarshal(args[2], &call.UpdateMessage); err != nil {
		http.Error(w, fmt.Sprintf("invalid updateMessage argument: %v", err), http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, nodeUUID := range call.DeviceUUIDs {
		if _, ok := s.nodeStatuses[nodeUUID]; !ok {
			http.Error(w, fmt.Sprintf("node not found: %s", nodeUUID), http.StatusNotFound)
			return
		}
	}
	for _, nodeUUID := range call.DeviceUUIDs {
		status := s.nodeStatuses[nodeUUID]
		status.Status.Status = BcmNodeStatusClosed
		s.nodeStatuses[nodeUUID] = status
	}
	s.closeCalls = append(s.closeCalls, call)

	success := make([]bool, len(call.DeviceUUIDs))
	for i := range success {
		success[i] = true
	}
	bytes, err := json.Marshal(success)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Write(bytes)
}

func (s *BCMSimulator) getOCIGpuMemoryCluster(w http.ResponseWriter, r *http.Request, rpc *rpcRequest) {
	var args []string
	if err := json.Unmarshal(rpc.Args, &args); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	slog.Info("getOCIGpuMemoryCluster", "args", args)

	if len(args) != 2 {
		http.Error(w, fmt.Sprintf("expected 2 arguments, got %d", len(args)), http.StatusBadRequest)
		return
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	gmcName := args[1]
	gmc, ok := s.gpuMemoryClusters[gmcName]
	if !ok {
		http.Error(w, fmt.Sprintf("gmc not found: %s", gmcName), http.StatusNotFound)
		return
	}

	bytes, err := json.Marshal(gmc)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Write(bytes)
}

func (s *BCMSimulator) getNodes(w http.ResponseWriter, r *http.Request, rpc *rpcRequest) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	// Return full cloudNode objects (including cloudSettings) so callers that decode
	// the response as []NodeWithCloudSettings can access the InstanceId.
	// Callers that decode as []Node simply ignore the extra fields.
	nodes := make([]cloudNode, 0, len(s.nodes))
	for _, node := range s.nodes {
		nodes = append(nodes, node)
	}

	bytes, err := json.Marshal(nodes)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Write(bytes)
}

func (s *BCMSimulator) getSysInfoCollectors(w http.ResponseWriter, r *http.Request, rpc *rpcRequest) {
	var args [][]string
	if err := json.Unmarshal(rpc.Args, &args); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(args) != 1 {
		http.Error(w, fmt.Sprintf("expected 1 argument, got %d", len(args)), http.StatusBadRequest)
		return
	}

	nodeUUIDs := args[0]

	s.mu.RLock()
	defer s.mu.RUnlock()

	var sysInfoCollectors []bcm.SysInfoCollector
	for _, nodeUUID := range nodeUUIDs {
		for _, node := range s.nodes {
			if node.UUID == nodeUUID {
				sysInfoCollectors = append(sysInfoCollectors, bcm.SysInfoCollector{
					UUID:      nodeUUID,
					VendorTag: fmt.Sprintf("vendor-tag-%s", node.Hostname),
				})
				break
			}
		}
	}

	bytes, err := json.Marshal(sysInfoCollectors)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Write(bytes)
}

func (s *BCMSimulator) available(w http.ResponseWriter, r *http.Request, rpc *rpcRequest) {
	slog.Info("available", "service", rpc.Service, "args", rpc.Args)

	// available takes no arguments, but we'll verify args is empty array
	var args []interface{}
	if err := json.Unmarshal(rpc.Args, &args); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Check if this service is explicitly marked as unavailable
	// Services not in the map are available by default (return true)
	s.mu.RLock()
	available, exists := s.availableServices[rpc.Service]
	s.mu.RUnlock()
	isAvailable := !exists || available

	// Return plain boolean (BCM returns just true/false, not {"good": true})
	bytes, err := json.Marshal(isAvailable)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Write(bytes)
}

// SetServiceAvailable marks a service as available (true) or explicitly unavailable (false) for available calls.
// By default, all services are available (return true) unless explicitly set to false.
// This is useful for testing the case where is_available returns true or false.
func (s *BCMSimulator) SetServiceAvailable(service string, available bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if available {
		// Remove from map to use default (available)
		delete(s.availableServices, service)
	} else {
		// Explicitly mark as unavailable
		s.availableServices[service] = false
	}
}

func (s *BCMSimulator) getServerStatus(w http.ResponseWriter, r *http.Request, rpc *rpcRequest) {
	slog.Info("getServerStatus", "args", rpc.Args)

	// getServerStatus takes no arguments, but we'll verify args is empty array
	var args []interface{}
	if err := json.Unmarshal(rpc.Args, &args); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Create a mock CMDaemonStatus response
	now := time.Now()
	startTime := now.Add(-2 * time.Hour) // Simulate 2 hours uptime

	// BCM getServerStatus returns flat fields (no outer "status" wrapper).
	status := bcm.CMDaemonStatus{
		BaseType:               "CMDaemonStatus",
		ChildType:              "",
		Version:                "9.2-1",
		State:                  "running",
		MyTime:                 now.Unix(),
		StartTime:              startTime.Unix(),
		Uptime:                 uint64(2 * 3600), // 2 hours in seconds
		Utime:                  120.5,
		Stime:                  45.2,
		Memused:                524288000, // ~500 MB
		SessionCount:           100,
		ActiveSessionCount:     25,
		HttpdNumWorkers:        10,
		HttpdNumFreeWorkers:    7,
		HttpdConnectionCounter: 50000,
		HttpdRequestCounter:    125000,
		HttpdBytesRead:         1024000000, // ~1 GB
		HttpdBytesWritten:      2048000000, // ~2 GB
	}

	bytes, err := json.Marshal(status)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Write(bytes)
}

func uint64Ptr(v uint64) *uint64 {
	return &v
}
