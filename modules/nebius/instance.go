// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nebius

import (
	"log/slog"
	"net"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	compute "github.com/nebius/gosdk/proto/nebius/compute/v1"
	"google.golang.org/protobuf/encoding/protojson"
)

// MnInstance is a wrapper around pnc_v1.Instance to customize JSON marshaling
// and unmarshaling.  This uses a pointer to the original Instance, because
// Instance contains a mutex.
type MnInstance struct {
	*compute.Instance
}

func (m MnInstance) MarshalJSON() ([]byte, error) {
	return protojson.Marshal(m.Instance)
}

func (m *MnInstance) UnmarshalJSON(data []byte) error {
	// We have to allocate an instance here, set m.Instance to its address,
	// and then unmarshal into it.  This is because the Instance field
	// is a pointer, and we need an instance to unmarshal into.
	var i compute.Instance
	m.Instance = &i
	return protojson.Unmarshal(data, &i)
}

// Wrap a single compute.Instance into an MnInstance.
func WrapInstance(instance *compute.Instance) *MnInstance {
	if instance == nil {
		return nil
	}
	return &MnInstance{Instance: instance}
}

// Wrap a slice of compute.Instance into a slice of MnInstance.
func WrapInstances(instances []*compute.Instance) []*MnInstance {
	wrapped := make([]*MnInstance, len(instances))
	for i, instance := range instances {
		wrapped[i] = WrapInstance(instance)
	}
	return wrapped
}

func UnwrapInstance(mnInstance MnInstance) *compute.Instance {
	return mnInstance.Instance
}

func UnwrapInstances(mnInstances []MnInstance) []*compute.Instance {
	instances := make([]*compute.Instance, len(mnInstances))
	for i, mnInstance := range mnInstances {
		instances[i] = UnwrapInstance(mnInstance)
	}
	return instances
}

// This function returns a StarDict with the attributes of the instance.  This
// makes these attributes available in Starlark scripts.
func (m MnInstance) Attrs() scriptrt.StarDict {
	// Make an array for the IP addresses we'll extract.  Assume that in most
	// cases there will be 1 IP address, so we preallocate the slice with a
	// capacity of 1.  If there are more, the slice will grow as needed.  If
	// there are none, nothing will break.
	ips := make([]string, 0, 1)

	// Check if the underlying instance is nil.
	if m.Instance == nil {
		return scriptrt.StarDict{}
	}

	// Iterate over the network interfaces and extract the IP addresses.  Use
	// net.ParseCIDR because the IP address is in CIDR notation, which includes
	// the subnet mask.  It seems like Nebius always uses /32 for IPv4
	// addresses, so we can ignore the mask part.
	if m.Instance != nil && m.Status != nil && m.Status.NetworkInterfaces != nil {
		for _, nif := range m.Status.NetworkInterfaces {
			addr, _, err := net.ParseCIDR(nif.IpAddress.Address)
			if err != nil {
				slog.Error("Failed to parse IP address", "address", nif.IpAddress.Address)
				continue
			}

			ips = append(ips, addr.String())
		}
	}
	return scriptrt.StarDict{
		"id":        scriptrt.MakeStarValue("The ID of the instance.", m.Instance.GetMetadata().GetId()),
		"parent_id": scriptrt.MakeStarValue("The parent ID of the instance.", m.Instance.GetMetadata().GetParentId()),
		"name":      scriptrt.MakeStarValue("The name of the instance.", m.Instance.GetMetadata().GetName()),
		"labels":    scriptrt.MakeStarValue("The labels of the instance.", m.Instance.GetMetadata().GetLabels()),

		// This is a string representation of the instance's state.  Will match one from InstanceStatus_InstanceState_value.
		"state":                scriptrt.MakeStarValue("The state of the instance.", m.Instance.GetStatus().GetState().String()),
		"maintenance_event_id": scriptrt.MakeStarValue("The ID of the maintenance event.", m.Instance.GetStatus().GetMaintenanceEventId()),
		"created_at":           scriptrt.MakeStarValue("The created time of the instance.", m.Metadata.CreatedAt.AsTime().Format(time.RFC3339)),

		"ip_addresses": scriptrt.MakeStarValue("The IP addresses of the instance.", ips),
	}
}
