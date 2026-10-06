// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package bcm

// CMDaemon response schemas can vary by BCM version, so update these types from
// the version-specific API reference at https://<bcm-head-node>:8081/api.

type Node struct {
	Hostname   string      `json:"hostname"`
	UUID       string      `json:"uuid"`
	Interfaces []Interface `json:"interfaces"`
	ChildType  string      `json:"childType"`

	// BCM returns this as "category" but the value is a UUID, not a name. Empty for HeadNodes.
	CategoryUUID string `json:"category"`
}

type NodeWithCloudSettings struct {
	Node
	CloudSettings *CloudSettings `json:"cloudSettings"`
}

type CloudSettings struct {
	CompartmentID         string `json:"compartmentId"`
	InstanceID            string `json:"instanceId"`
	GpuMemoryCluster      string `json:"gpuMemoryCluster"`
	Provider              string `json:"provider"`
	CapacityReservationID string `json:"capacityReservationId"`
}

type Interface struct {
	IP string `json:"ip"`
}

type PRebootResponse struct {
	Success    []bool              `json:"success"`
	Operations []BlockingOperation `json:"operations"`
}

type BlockingOperation struct {
	BaseType    string `json:"baseType"`
	ChildType   string `json:"childType"`
	RefNodeUUID string `json:"ref_node_uuid"`
	Message     string `json:"message"`
	UUID        string `json:"uuid"`
	ToBeRemoved bool   `json:"to_be_removed"`
	Modified    bool   `json:"modified"`
	Revision    string `json:"revision"`
}

type PPowerOperationResponse struct {
	Index []uint64 `json:"index"`
	Count []uint64 `json:"count"`
}

type PowerOperation struct {
	BaseType    string   `json:"baseType"`
	ChildType   string   `json:"childType"`
	Devices     []string `json:"devices"`
	PDUs        []string `json:"pdus"`
	PDUPorts    []string `json:"pdu_ports"`
	Shelves     []string `json:"shelves"`
	ShelfPSUs   []string `json:"shelf_psus"`
	SessionUUID string   `json:"session_uuid"`
	Force       bool     `json:"force"`
	Delay       uint64   `json:"delay"`
	DeviceDelay []uint64 `json:"device_delay"`
	Operation   string   `json:"operation"`
	RetryCount  uint64   `json:"retry_count"`
	RetryDelay  uint64   `json:"retry_delay"`
	Message     string   `json:"message"`
}

type PowerOperationResponse struct {
	Index uint64 `json:"index"`
	Count uint64 `json:"count"`
}

type PStatusResponse struct {
	HealthCheckFailed  bool   `json:"health_check_failed"`
	HealthCheckUnknown bool   `json:"health_check_unknown"`
	Hostname           string `json:"hostname"`
	ProvisioningFailed bool   `json:"provisioning_failed"`
	RestartRequired    bool   `json:"restart_required"`
	Status             string `json:"status"`
}

type OCICloudNode struct {
	Node
	CloudSettings *OCISettings `json:"cloudSettings"`
}

type OCISettings struct {
	CompartmentID    string `json:"compartmentId"`
	InstanceID       string `json:"instanceId"`
	GpuMemoryCluster string `json:"gpuMemoryCluster"` // UUID of the GPU memory cluster
	Provider         string `json:"provider"`         // UUID of the Cloud Provider
}

type OCIGPUMemoryCluster struct {
	GpuMemoryClusterID   string `json:"id"`
	GpuMemoryClusterName string `json:"name"`
	GpuMemoryFabricID    string `json:"gpuMemoryFabricId"`
}

type GuiNodeStatus struct {
	UUID   string       `json:"uuid"`
	NodeID string       `json:"ref_node_uuid"`
	Status DeviceStatus `json:"status"`
	Uptime uint64       `json:"uptime"`
}

type DeviceStatus struct {
	UUID                    string `json:"uuid"`
	Status                  string `json:"status"`
	ReportedStatus          string `json:"reportedStatus"`
	ReportedStatusTimestamp uint64 `json:"reportedStatusTimestamp"`
}

func nodeStatusesByUUID(nodeStatuses []GuiNodeStatus) map[string]string {
	statuses := make(map[string]string, len(nodeStatuses))
	for _, nodeStatus := range nodeStatuses {
		statuses[nodeStatus.NodeID] = nodeStatus.Status.Status
	}
	return statuses
}

type SysInfoCollector struct {
	UUID      string `json:"ref_device_uuid"`
	VendorTag string `json:"vendorTag"`
	GPUs      []GPU  `json:"gpus"`
}

type GPU struct {
	DriverVersion string `json:"driver"`
	BiosVersion   string `json:"vBios"`
	SerialNumber  string `json:"serial"`
}

// WillChange keeps BCM's API name for related-entity changes returned by device-removal operations.
type WillChange struct {
	BaseType      string `json:"baseType"`
	ChildType     string `json:"childType"`
	RefBaseType   string `json:"ref_base_type"`
	RefEntityUUID string `json:"ref_entity_uuid"`
	Parameter     string `json:"parameter"`
	AutoChange    bool   `json:"auto_change"`
	UUID          string `json:"uuid"`
	ToBeRemoved   bool   `json:"to_be_removed"`
	Modified      bool   `json:"modified"`
	Revision      string `json:"revision"`
}

type RemoveDeviceResponse struct {
	Success    bool         `json:"success"`
	TaskUUID   string       `json:"task_uuid"`
	WillChange []WillChange `json:"changes"`
}

// Category represents a BCM category entity returned by cmdevice.getCategories.
// Only the name and UUID fields are used by Remediation Orchestrator.
type Category struct {
	Name string `json:"name"`
	UUID string `json:"uuid"`
}

// CMDaemonStatus represents the status information returned by the cmmain.getServerStatus call.
type CMDaemonStatus struct {
	// BaseType is always "CMDaemonStatus"
	BaseType string `json:"baseType"`
	// ChildType is typically empty
	ChildType string `json:"childType"`
	// Version of the CM daemon
	Version string `json:"version"`
	// State of the daemon (e.g., "running", "stopped")
	State string `json:"state"`
	// MyTime is the current time on the daemon server
	MyTime int64 `json:"myTime"`
	// StartTime is when the daemon was started
	StartTime int64 `json:"startTime"`
	// Uptime is the daemon uptime in seconds
	Uptime uint64 `json:"uptime"`
	// Utime is the user CPU time used by the daemon
	Utime float64 `json:"utime"`
	// Stime is the system CPU time used by the daemon
	Stime float64 `json:"stime"`
	// Memused is the memory used by the daemon in bytes
	Memused uint64 `json:"memused"`
	// SessionCount is the total number of sessions
	SessionCount uint64 `json:"sessionCount"`
	// ActiveSessionCount is the number of active sessions
	ActiveSessionCount uint64 `json:"activeSessionCount"`
	// HttpdNumWorkers is the number of httpd worker threads
	HttpdNumWorkers uint32 `json:"httpdNumWorkers"`
	// HttpdNumFreeWorkers is the number of free httpd worker threads
	HttpdNumFreeWorkers uint32 `json:"httpdNumFreeWorkers"`
	// HttpdConnectionCounter is the total number of httpd connections
	HttpdConnectionCounter uint64 `json:"httpdConnectionCounter"`
	// HttpdRequestCounter is the total number of httpd requests
	HttpdRequestCounter uint64 `json:"httpdRequestCounter"`
	// HttpdBytesRead is the total bytes read by httpd
	HttpdBytesRead uint64 `json:"httpdBytesRead"`
	// HttpdBytesWritten is the total bytes written by httpd
	HttpdBytesWritten uint64 `json:"httpdBytesWritten"`
}
