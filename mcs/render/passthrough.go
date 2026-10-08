// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package render

import (
	"fmt"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
)

// BMCRoute is the BMC network route in the control node's route table.
const BMCRoute = "198.51.100.0/24"

// uptimeWithoutPowerCycle is the uptime of a node that has not been power
// cycled, matching the "up 7 days" the uptime renders report.
const uptimeWithoutPowerCycle = 7 * 24 * time.Hour

func passthrough(ctx mcs.RenderContext) (mcs.CommandResponse, bool, error) {
	lower := strings.ToLower(ctx.Event.Command)
	switch {
	// Slurm discovery and liveness.
	case strings.Contains(lower, "which scontrol"):
		return mcs.CommandResponse{Stdout: "/usr/bin/scontrol\n"}, true, nil
	case strings.Contains(lower, "scontrol ping"):
		return mcs.CommandResponse{Stdout: "Slurmctld(primary) at localhost is UP\n"}, true, nil
	case strings.Contains(lower, "scancel"):
		return mcs.CommandResponse{}, true, nil
	case strings.Contains(lower, "sbatch"):
		return mcs.CommandResponse{Stdout: "Submitted batch job 12345\n"}, true, nil
	case strings.Contains(lower, "squeue") || strings.Contains(lower, "sacct"):
		return mcs.CommandResponse{}, true, nil
	case strings.Contains(lower, "sacctmgr"):
		return mcs.CommandResponse{}, true, nil
	case strings.Contains(lower, "printenv cluster_name"):
		return mcs.CommandResponse{Stdout: ctx.ClusterID + "\n"}, true, nil
	case strings.Contains(lower, "mcs-list-nodes"):
		stdout, err := renderNodeRegistryJSON(ctx)
		if err != nil {
			return mcs.CommandResponse{}, true, err
		}
		return mcs.CommandResponse{Stdout: stdout + "\n"}, true, nil

	// Basic system identity and hardware probes.
	case strings.Contains(lower, "uname -a") && strings.Contains(lower, "uptime"):
		return mcs.CommandResponse{Stdout: fmt.Sprintf("Linux %s 6.8.0-sim #1 SMP x86_64 GNU/Linux\n 00:00:00 up 7 days, 0 users, load average: 0.01, 0.02, 0.03\n", ctx.Node.ID)}, true, nil
	case strings.Contains(lower, "free -h") && strings.Contains(lower, "df -h /") && strings.Contains(lower, "uptime"):
		return mcs.CommandResponse{Stdout: "               total        used        free\nMem:           1.0Ti        8Gi       900Gi\nFilesystem      Size  Used Avail Use% Mounted on\n/dev/root       100G   20G   80G  20% /\n 00:00:00 up 7 days, 0 users, load average: 0.01, 0.02, 0.03\n"}, true, nil
	case strings.TrimSpace(lower) == "hostname":
		return mcs.CommandResponse{Stdout: ctx.Node.ID + "\n"}, true, nil
	case strings.Contains(lower, "uname"):
		return mcs.CommandResponse{Stdout: fmt.Sprintf("Linux %s 6.8.0-sim #1 SMP x86_64 GNU/Linux\n", ctx.Node.ID)}, true, nil
	case strings.Contains(lower, "cat /proc/uptime"):
		uptime := uptimeWithoutPowerCycle
		if !ctx.Node.BootedAt.IsZero() {
			uptime = ctx.Now.Sub(ctx.Node.BootedAt)
		}
		return mcs.CommandResponse{Stdout: fmt.Sprintf("%.2f %.2f\n", uptime.Seconds(), uptime.Seconds())}, true, nil
	case strings.Contains(lower, "uptime"):
		return mcs.CommandResponse{Stdout: " 00:00:00 up 7 days, 0 users, load average: 0.01, 0.02, 0.03\n"}, true, nil
	case strings.Contains(lower, "dmidecode -s system-serial-number"):
		return mcs.CommandResponse{Stdout: "SIM-" + ctx.Node.ID + "\n"}, true, nil
	case strings.Contains(lower, "lscpu"):
		return mcs.CommandResponse{Stdout: "Architecture: x86_64\nCPU(s): 128\nModel name: AMD EPYC simulated CPU\n"}, true, nil
	case strings.Contains(lower, "ibstat"):
		return mcs.CommandResponse{Stdout: "CA 'mlx5_0'\n\tState: Active\n\tPhysical state: LinkUp\n\tRate: 400\n"}, true, nil
	case strings.TrimSpace(lower) == "echo test":
		return mcs.CommandResponse{Stdout: "test\n"}, true, nil
	case strings.Contains(lower, "echo 'testing ssh connection'"):
		return mcs.CommandResponse{Stdout: "Testing SSH connection\n"}, true, nil
	case strings.Contains(lower, "echo $slurm_conf"):
		return mcs.CommandResponse{Stdout: "/etc/slurm/slurm.conf\n"}, true, nil

	// GPU and host hardware triage commands.
	case strings.Contains(lower, "lshw -c display"):
		return mcs.CommandResponse{Stdout: "  *-display\n       product: NVIDIA simulated GPU\n       configuration: driver=nvidia\n"}, true, nil
	case strings.Contains(lower, "modinfo nvidia"):
		return mcs.CommandResponse{Stdout: "filename: /lib/modules/sim/nvidia.ko\nversion: 555.00.00\n"}, true, nil
	case strings.Contains(lower, "lstopo"):
		return mcs.CommandResponse{Stdout: "Machine (1024GB)\n  Package L#0\n  PCI 0000:00:00.0\n"}, true, nil
	case strings.Contains(lower, "sudo mst status"):
		return mcs.CommandResponse{Stdout: "MST modules loaded\n/dev/mst/mt4129_pciconf0\n"}, true, nil
	case strings.Contains(lower, "sudo nvme list"):
		return mcs.CommandResponse{Stdout: "Node                  Model               Serial\n/dev/nvme0n1          SIM NVMe            SIMNVME0\n"}, true, nil
	case strings.Contains(lower, "dmesg | grep nvrm"):
		return mcs.CommandResponse{}, true, nil
	case strings.Contains(lower, "dmesg | grep -i ipmi"):
		return mcs.CommandResponse{}, true, nil
	case strings.Contains(lower, "lsmod | grep ipmi"):
		return mcs.CommandResponse{Stdout: "ipmi_si 65536 0\nipmi_devintf 20480 0\n"}, true, nil
	case strings.Contains(lower, "sudo ipmitool sensor list"):
		return mcs.CommandResponse{Stdout: "Pwr Consumption | 500 Watts | ok\nTemp | 35 degrees C | ok\n"}, true, nil
	case strings.Contains(lower, "sudo ipmitool fru print"):
		return mcs.CommandResponse{Stdout: "FRU Device Description : Builtin FRU Device\nProduct Name : Simulated Node\n"}, true, nil
	case strings.Contains(lower, "sudo ipmitool lan print"):
		return mcs.CommandResponse{Stdout: "IP Address Source : Static Address\nIP Address : 192.0.2.10\n"}, true, nil
	case strings.Contains(lower, "ipmitool -l operator user list"):
		return mcs.CommandResponse{Stdout: "2\n"}, true, nil
	case strings.Contains(lower, "ipmitool") && strings.Contains(lower, "chassis bootparam get 5"):
		return mcs.CommandResponse{Stdout: "Boot parameter version: 1\nBoot Flags : valid\n"}, true, nil
	case strings.Contains(lower, "lsblk -d -o name,type") && strings.Contains(lower, "grep -c disk"):
		return mcs.CommandResponse{Stdout: "4\n"}, true, nil
	case strings.Contains(lower, "ls -la /dev/tpm"):
		return mcs.CommandResponse{Stdout: "NO_TPM\n"}, true, nil

	// Network and resource checks.
	case strings.Contains(lower, "ip --json route"):
		return mcs.CommandResponse{Stdout: `[{"dst":"default","gateway":"192.0.2.1","dev":"eth0","flags":[]},{"dst":"` + BMCRoute + `","gateway":"192.0.2.1","dev":"eth0","flags":[]}]` + "\n"}, true, nil
	case strings.Contains(lower, "ping -c 3 8.8.8.8") && strings.Contains(lower, "nvcr.io"):
		return mcs.CommandResponse{Stdout: "3 packets transmitted, 3 received, 0% packet loss\n3 packets transmitted, 3 received, 0% packet loss\n"}, true, nil
	case strings.Contains(lower, "curl -i") || strings.Contains(lower, "curl -l") || strings.Contains(lower, "curl "):
		if strings.Contains(lower, "-i") {
			return mcs.CommandResponse{Stdout: "HTTP/1.1 200 OK\n\n"}, true, nil
		}
		return mcs.CommandResponse{Stdout: "{}\n"}, true, nil
	case strings.Contains(lower, "df -h"):
		return mcs.CommandResponse{Stdout: "Filesystem      Size  Used Avail Use% Mounted on\n/dev/root       100G   20G   80G  20% /\n"}, true, nil
	case strings.Contains(lower, "free -h"):
		return mcs.CommandResponse{Stdout: "               total        used        free\nMem:           1.0Ti        8Gi       900Gi\n"}, true, nil
	case strings.Contains(lower, "ip link show") && strings.Contains(lower, "state up"):
		return mcs.CommandResponse{Stdout: "4\n"}, true, nil

	// Wfrun runner setup.
	case strings.Contains(lower, "wfrun version"):
		return mcs.CommandResponse{Stdout: `{"version":"v5.0.0+unknown"}` + "\n"}, true, nil
	case strings.Contains(lower, "wfrun setup"):
		return mcs.CommandResponse{Stdout: "setup complete\n"}, true, nil
	case strings.Contains(lower, "wfrun exec"):
		return mcs.CommandResponse{Stdout: `{"status":"PASS","test":"simulated"}` + "\n"}, true, nil
	case strings.Contains(lower, "nvcloudhealth") || strings.Contains(lower, "multiperf") || strings.Contains(lower, "multinccl"):
		return mcs.CommandResponse{Stdout: `{"status":"PASS"}` + "\n"}, true, nil

	// Filesystem and setup commands that are safe to acknowledge.
	case strings.Contains(lower, "test -d"):
		return mcs.CommandResponse{}, true, nil
	case strings.Contains(lower, "ls /automation"):
		return mcs.CommandResponse{}, true, nil
	case strings.Contains(lower, "ls /cm/shared"):
		return mcs.CommandResponse{Stdout: "hobbits\n"}, true, nil
	case strings.Contains(lower, "cat $(ls -t") && strings.Contains(lower, "specializediag"):
		return mcs.CommandResponse{Stdout: "No summary log found\n"}, true, nil
	case strings.HasPrefix(strings.TrimSpace(lower), "cat "):
		return mcs.CommandResponse{Stdout: "{}\n"}, true, nil
	case strings.Contains(lower, "kill -sigterm"):
		return mcs.CommandResponse{}, true, nil
	case strings.Contains(lower, "bash ") && strings.Contains(lower, "poll"):
		return mcs.CommandResponse{Stdout: `{"status":"COMPLETED","job_id":"12345"}` + "\n"}, true, nil
	case strings.Contains(lower, "mkdir -p") || strings.Contains(lower, "install -d") ||
		strings.Contains(lower, "chmod") || strings.Contains(lower, "sudo mv") ||
		strings.Contains(lower, "sudo rm") || strings.Contains(lower, " rm ") ||
		strings.Contains(lower, "touch ") || strings.Contains(lower, "tee ") ||
		strings.Contains(lower, "printf ") || strings.Contains(lower, "echo "):
		return mcs.CommandResponse{}, true, nil

	// Kernel/container environment probes.
	case strings.Contains(lower, "modprobe") ||
		strings.Contains(lower, "enroot") || strings.Contains(lower, "systemd-cat"):
		return mcs.CommandResponse{}, true, nil
	case strings.Contains(lower, "grep") && strings.Contains(lower, "/proc/modules"):
		return mcs.CommandResponse{Stdout: "nvidia_uvm\n"}, true, nil
	case strings.Contains(lower, "timedatectl"):
		return mcs.CommandResponse{Stdout: "Timezone=UTC\n"}, true, nil
	case strings.Contains(lower, "tsh status"):
		return mcs.CommandResponse{Stdout: "Logged in as simulated-user\n"}, true, nil
	case strings.Contains(lower, "tsh version"):
		return mcs.CommandResponse{Stdout: "Teleport v16.0.0\n"}, true, nil
	case strings.Contains(lower, "imex-check") || strings.Contains(lower, "prolog") || strings.Contains(lower, "epilog"):
		return mcs.CommandResponse{}, true, nil
	}
	return mcs.CommandResponse{}, false, nil
}
