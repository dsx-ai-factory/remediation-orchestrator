// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcs_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/dsx-ai-factory/remediation-orchestrator/mcs"
)

func TestClassifySSHCommandCoverage(t *testing.T) {
	cases := []struct {
		name        string
		command     string
		wantKind    ActionKind
		wantService string
	}{
		{name: "gpu reset short", command: "nvidia-smi -r", wantKind: ActionGPUReset},
		{name: "gpu reset long", command: "nvidia-smi --gpu-reset", wantKind: ActionGPUReset},
		{name: "nvidia smi observation", command: "nvidia-smi -q", wantKind: ActionNvidiaSMI},
		{name: "healthcheck", command: "sudo /cm/shared/healthcheck/healthcheck.py -v --no-slurm", wantKind: ActionHealthcheck},
		{name: "dcgmi diag", command: "dcgmi diag -r 3", wantKind: ActionDCGMIDiag},
		{name: "sinfo", command: "sinfo --noheader --format='%T %D'", wantKind: ActionSinfo},
		{name: "scontrol ping", command: "scontrol ping", wantKind: ActionScontrolPing},
		{name: "scontrol ping behind a timeout", command: "timeout 180 scontrol --cluster c1 ping >/dev/null", wantKind: ActionScontrolPing},
		{name: "reservation named ping", command: "scontrol update reservation=ping nodes+=node-1", wantKind: ActionSlurmReservation},
		{name: "scontrol show", command: "scontrol show node --json", wantKind: ActionScontrolShow},
		{name: "reservation create", command: "scontrol create ReservationName=maint Nodes=node-1", wantKind: ActionSlurmReservation},
		{name: "reservation update", command: "scontrol update reservation=maint nodes+=node-1", wantKind: ActionSlurmReservation},
		{name: "reservation delete", command: "scontrol delete reservation=maint", wantKind: ActionSlurmReservation},
		{name: "slurm drain", command: `scontrol update NodeName=node-1 state=DRAIN reason="breakfix"`, wantKind: ActionSlurmDrain},
		{name: "slurm down", command: "scontrol update NodeName=node-1 state=DOWN", wantKind: ActionSlurmDrain},
		{name: "slurm allocated", command: "scontrol update NodeName=node-1 state=ALLOCATED", wantKind: ActionSlurmDrain},
		{name: "slurm resume", command: "scontrol update NodeName=node-1 state=RESUME", wantKind: ActionSlurmResume},
		{name: "slurm reason update", command: `scontrol update nodename=node-1 reason="[A] Automation; breakfix"`, wantKind: ActionSlurmReasonUpdate},
		{name: "slurm drain reason naming a check", command: `scontrol update NodeName=node-1 state=DRAIN reason="pre-flight healthcheck failed"`, wantKind: ActionSlurmDrain},
		{name: "slurm reason update naming commands", command: `scontrol update nodename=node-1 reason="nvidia-smi and sinfo show errors"`, wantKind: ActionSlurmReasonUpdate},
		{name: "systemd status", command: "systemctl status nvidia-imex", wantKind: ActionServiceStatus, wantService: "nvidia-imex"},
		{name: "systemd is-active", command: "systemctl is-active sshd", wantKind: ActionServiceStatus, wantService: "sshd"},
		{name: "systemd restart", command: "systemctl restart nvidia-imex", wantKind: ActionServiceRestart, wantService: "nvidia-imex"},
		{name: "fallback observation", command: "hostname", wantKind: ActionObservation},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			event := ClassifySSHCommand("node-1", tc.command)
			if event.Kind != tc.wantKind {
				t.Fatalf("Kind = %q, want %q", event.Kind, tc.wantKind)
			}
			if event.Service != tc.wantService {
				t.Fatalf("Service = %q, want %q", event.Service, tc.wantService)
			}
		})
	}
}

func TestSlurmCommandCoverage(t *testing.T) {
	cluster := newRenderedCluster("node-1", "node-2")

	cases := []struct {
		name       string
		command    string
		wantStdout string
	}{
		{
			name:       "which scontrol",
			command:    "which scontrol",
			wantStdout: "/usr/bin/scontrol",
		},
		{
			name:       "scontrol ping",
			command:    "scontrol ping",
			wantStdout: "Slurmctld(primary)",
		},
		{
			name:       "scontrol show node json",
			command:    "scontrol show node --json --future",
			wantStdout: `"nodes"`,
		},
		{
			name:       "scontrol show reservation json",
			command:    "scontrol show reservation --json",
			wantStdout: `"reservations"`,
		},
		{
			name:       "scontrol show partitions json",
			command:    "scontrol show partitions --json",
			wantStdout: `"partitions"`,
		},
		{
			name:       "scontrol show topology",
			command:    "scontrol show topology",
			wantStdout: "BlockName=sim-block",
		},
		{
			name:       "sinfo state counts",
			command:    "sinfo --noheader --format='%T %D'",
			wantStdout: "idle 2",
		},
		{
			name:       "sacctmgr silent success",
			command:    "sacctmgr show assoc",
			wantStdout: "",
		},
		{
			name:       "squeue silent success",
			command:    "squeue -h",
			wantStdout: "",
		},
		{
			name:       "sacct silent success",
			command:    "sacct -j 12345",
			wantStdout: "",
		},
		{
			name:       "scancel silent success",
			command:    "scancel 12345 2>/dev/null",
			wantStdout: "",
		},
		{
			name:       "sbatch returns job id",
			command:    "sbatch /tmp/canary.sh",
			wantStdout: "Submitted batch job",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			response, err := cluster.ResolveCommand("node-1", tc.command)
			if err != nil {
				t.Fatalf("ResolveCommand failed: %v", err)
			}
			assertResponse(t, response, tc.wantStdout, 0)
		})
	}
}

func TestSlurmMutationCommandCoverage(t *testing.T) {
	cluster := newRenderedCluster("node-1", "node-2")

	if _, err := cluster.ResolveCommand("node-1", `scontrol update NodeName=node-1 state=DRAIN reason="breakfix"`); err != nil {
		t.Fatalf("drain failed: %v", err)
	}
	node, _ := cluster.GetNode("node-1")
	if node.SlurmState != SlurmDrained || !node.SlurmFlags[SlurmFlagDrain] || node.DrainReason != "breakfix" {
		t.Fatalf("node after drain = %+v, want drained with DRAIN flag and reason", node)
	}

	if _, err := cluster.ResolveCommand("node-1", "scontrol update NodeName=node-1 state=RESUME"); err != nil {
		t.Fatalf("resume failed: %v", err)
	}
	node, _ = cluster.GetNode("node-1")
	if node.SlurmState != SlurmIdle || node.SlurmFlags[SlurmFlagDrain] || node.DrainReason != "" {
		t.Fatalf("node after resume = %+v, want idle without DRAIN flag/reason", node)
	}

	if _, err := cluster.ResolveCommand("node-1", "scontrol create reservation=maint nodes=node-1,node-2 flags=MAINT,OVERLAP"); err != nil {
		t.Fatalf("reservation create failed: %v", err)
	}
	reservation, ok := cluster.GetReservation("maint")
	if !ok || !reservation.Nodes["node-2"] || !reservation.Flags[SlurmFlagMaint] || !reservation.Flags[SlurmFlagOverlap] {
		t.Fatalf("reservation after create = %+v, ok=%v", reservation, ok)
	}

	if _, err := cluster.ResolveCommand("node-1", "scontrol update reservation=maint nodes-=node-2"); err != nil {
		t.Fatalf("reservation node remove failed: %v", err)
	}
	node, _ = cluster.GetNode("node-2")
	if node.Reservations["maint"] || node.SlurmFlags[SlurmFlagReserved] {
		t.Fatalf("node-2 after reservation remove = %+v, want no reservation", node)
	}

	if _, err := cluster.ResolveCommand("node-1", "scontrol delete reservation=maint"); err != nil {
		t.Fatalf("reservation delete failed: %v", err)
	}
	if _, ok := cluster.GetReservation("maint"); ok {
		t.Fatal("maint reservation should be deleted")
	}
}

func TestGPUAndDCGMICommandCoverage(t *testing.T) {
	cluster := newRenderedCluster("node-1")
	scenario := imexScenario()
	scenario.NodeState.Faults = append(scenario.NodeState.Faults, Fault{
		ID:        "gpu.xid_149",
		Kind:      "gpu",
		Component: "GPU0",
	})
	scenario.NodeState.FaultedGPUs = []int{0}
	if err := cluster.InjectScenario("node-1", scenario); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	cases := []struct {
		name       string
		command    string
		wantStdout string
		wantExit   int
	}{
		{
			name:       "nvidia smi table",
			command:    "nvidia-smi",
			wantStdout: "NVIDIA-SMI",
		},
		{
			name:       "nvidia smi list",
			command:    "nvidia-smi -L",
			wantStdout: "GPU 0: NVIDIA GB200",
		},
		{
			name:       "nvidia smi list count pipeline",
			command:    "nvidia-smi -L 2>/dev/null | wc -l",
			wantStdout: "4\n",
		},
		{
			name:       "nvidia smi query count",
			command:    "nvidia-smi --query-gpu=count --format=csv,noheader | head -1",
			wantStdout: "4\n",
		},
		{
			name:       "nvidia smi query name",
			command:    "nvidia-smi --query-gpu=name --format=csv,noheader",
			wantStdout: "NVIDIA GB200",
		},
		{
			name:       "nvidia smi query name driver",
			command:    "nvidia-smi --query-gpu=name,driver_version --format=csv,noheader",
			wantStdout: "NVIDIA GB200, 555.00.00",
		},
		{
			name:       "nvidia smi query full",
			command:    "nvidia-smi -q",
			wantStdout: "GPU Recovery Action",
		},
		{
			name:       "nvidia smi nvlink status",
			command:    "nvidia-smi nvlink -s",
			wantStdout: "NVLink",
		},
		{
			name:       "dcgmi diag fails with gpu fault",
			command:    "dcgmi diag -r 3",
			wantStdout: "Fail",
			wantExit:   1,
		},
		{
			name:       "gpu reset output",
			command:    "nvidia-smi --gpu-reset",
			wantStdout: "GPU 0 was successfully reset.\nGPU 1 was successfully reset.\nGPU 2 was successfully reset.\nGPU 3 was successfully reset.\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			response, err := cluster.ResolveCommand("node-1", tc.command)
			if err != nil {
				t.Fatalf("ResolveCommand failed: %v", err)
			}
			assertResponse(t, response, tc.wantStdout, tc.wantExit)
		})
	}
}

func TestDCGMIDiagPassesWithoutGPUFault(t *testing.T) {
	cluster := newRenderedCluster("node-1")

	response, err := cluster.ResolveCommand("node-1", "dcgmi diag -r 3")
	if err != nil {
		t.Fatalf("ResolveCommand failed: %v", err)
	}
	assertResponse(t, response, "Pass", 0)
}

func TestGPUFaultRenderingScopesIndexedFailures(t *testing.T) {
	cluster := newRenderedCluster("node-1")
	scenario := imexScenario()
	scenario.NodeState.Faults = append(scenario.NodeState.Faults, Fault{
		ID:        "gpu.xid_149",
		Kind:      "gpu",
		Component: "GPU3",
	})
	scenario.NodeState.FaultedGPUs = []int{3}
	if err := cluster.InjectScenario("node-1", scenario); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	response, err := cluster.ResolveCommand("node-1", "nvidia-smi")
	if err != nil {
		t.Fatalf("ResolveCommand nvidia-smi failed: %v", err)
	}
	if got := strings.Count(response.Stdout, " ERR "); got != 1 {
		t.Fatalf("nvidia-smi ERR count = %d, want 1:\n%s", got, response.Stdout)
	}
	if !strings.Contains(gpuTableLine(response.Stdout, "GPU 3"), "ERR") {
		t.Fatalf("nvidia-smi stdout = %q, want GPU 3 marked ERR", response.Stdout)
	}
	if strings.Contains(gpuTableLine(response.Stdout, "GPU 0"), "ERR") {
		t.Fatalf("nvidia-smi stdout = %q, want GPU 0 left OK", response.Stdout)
	}

	response, err = cluster.ResolveCommand("node-1", "nvidia-smi nvlink -s")
	if err != nil {
		t.Fatalf("ResolveCommand nvlink failed: %v", err)
	}
	if !strings.Contains(response.Stdout, "GPU 3 NVLink 0: Inactive") {
		t.Fatalf("nvlink stdout = %q, want GPU 3 inactive", response.Stdout)
	}
	if strings.Contains(response.Stdout, "GPU 0 NVLink 0: Inactive") {
		t.Fatalf("nvlink stdout = %q, want GPU 0 active", response.Stdout)
	}

	response, err = cluster.ResolveCommand("node-1", "dcgmi diag -r 3")
	if err != nil {
		t.Fatalf("ResolveCommand dcgmi failed: %v", err)
	}
	assertResponse(t, response, "GPU3", 1)
}

func TestGPUFaultRenderingFindsIndexesFromHealthcheckDetail(t *testing.T) {
	cluster := newRenderedCluster("node-1")
	scenario := imexScenario()
	scenario.NodeState.Faults = nil
	scenario.NodeState.FaultedGPUs = nil
	scenario.NodeState.FailingChecks = []string{"hw_drv_gpu_topology"}
	scenario.NodeState.FailedDetail = []HealthcheckFailure{{
		Name:   "hw_drv_gpu_topology",
		Errors: []string{"Topo incorrect on GPU2"},
	}}
	if err := cluster.InjectScenario("node-1", scenario); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	response, err := cluster.ResolveCommand("node-1", "nvidia-smi")
	if err != nil {
		t.Fatalf("ResolveCommand nvidia-smi failed: %v", err)
	}
	if got := strings.Count(response.Stdout, " ERR "); got != 1 {
		t.Fatalf("nvidia-smi ERR count = %d, want 1:\n%s", got, response.Stdout)
	}
	if !strings.Contains(gpuTableLine(response.Stdout, "GPU 2"), "ERR") {
		t.Fatalf("nvidia-smi stdout = %q, want GPU 2 marked ERR", response.Stdout)
	}
	if strings.Contains(gpuTableLine(response.Stdout, "GPU 0"), "ERR") {
		t.Fatalf("nvidia-smi stdout = %q, want GPU 0 left OK", response.Stdout)
	}

	response, err = cluster.ResolveCommand("node-1", "dcgmi diag -r 3")
	if err != nil {
		t.Fatalf("ResolveCommand dcgmi failed: %v", err)
	}
	assertResponse(t, response, "GPU2", 1)
}

func TestHealthcheckCommandCoverage(t *testing.T) {
	cluster := newRenderedCluster("node-1")
	scenario := imexScenario()
	scenario.TotalChecks = 111
	scenario.NodeState.FailedDetail = []HealthcheckFailure{{
		Name:   "hw_drv_gpu_imex_topo",
		Errors: []string{"imex topology check failed"},
		Action: "RESTART_SERVICE",
	}}
	if err := cluster.InjectScenario("node-1", scenario); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	failingCommands := []string{
		"healthcheck",
		"sudo /cm/shared/healthcheck/healthcheck.py -v --no-slurm",
		"sudo python3 /opt/health-checks/healthcheck.py --json",
		"/opt/bin/wrappers/healthcheck --from-host",
	}
	for _, command := range failingCommands {
		t.Run(command, func(t *testing.T) {
			response, err := cluster.ResolveCommand("node-1", command)
			if err != nil {
				t.Fatalf("ResolveCommand failed: %v", err)
			}
			assertResponse(t, response, "hw_drv_gpu_imex_topo", 0)
			assertHealthcheckSchema(t, response.Stdout, 111, 1, "hw_drv_gpu_imex_topo")
		})
	}

	if _, err := cluster.ResolveCommand("node-1", "sudo systemctl restart nvidia-imex"); err != nil {
		t.Fatalf("repair failed: %v", err)
	}
	response, err := cluster.ResolveCommand("node-1", "healthcheck.py")
	if err != nil {
		t.Fatalf("ResolveCommand after repair failed: %v", err)
	}
	assertResponse(t, response, `"status":"PASS"`, 0)
	assertHealthcheckSchema(t, response.Stdout, 111, 0, "")
}

func TestSystemdCommandCoverage(t *testing.T) {
	cluster := newRenderedCluster("node-1")
	if err := cluster.InjectScenario("node-1", imexScenario()); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	cases := []struct {
		name       string
		command    string
		wantStdout string
		wantExit   int
	}{
		{
			name:       "faulted service status",
			command:    "systemctl status nvidia-imex",
			wantStdout: "inactive",
			wantExit:   3,
		},
		{
			name:       "active service status",
			command:    "systemctl status sshd",
			wantStdout: "active (running)",
		},
		{
			name:       "single is-active",
			command:    "systemctl is-active sshd",
			wantStdout: "active\n",
		},
		{
			name:       "compound is-active",
			command:    "systemctl is-active sshd && systemctl is-active systemd-networkd",
			wantStdout: "active\nactive\n",
		},
		{
			name:    "service stop",
			command: "sudo systemctl stop nvidia-imex",
		},
		{
			name:    "service start",
			command: "sudo systemctl start nvidia-imex",
		},
		{
			name:    "service restart",
			command: "sudo systemctl restart nvidia-imex",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			response, err := cluster.ResolveCommand("node-1", tc.command)
			if err != nil {
				t.Fatalf("ResolveCommand failed: %v", err)
			}
			assertResponse(t, response, tc.wantStdout, tc.wantExit)
		})
	}
}

func TestPassthroughCommandCoverage(t *testing.T) {
	cluster := newRenderedCluster("node-1")

	cases := []struct {
		name       string
		command    string
		wantStdout string
		wantExit   int
	}{
		{name: "print cluster name", command: "printenv CLUSTER_NAME", wantStdout: "simulated-cluster"},
		{name: "uname uptime", command: "uname -a && uptime", wantStdout: "Linux node-1"},
		{name: "hostname", command: "hostname", wantStdout: "node-1\n"},
		{name: "uname", command: "uname -a", wantStdout: "Linux node-1"},
		{name: "uptime", command: "uptime", wantStdout: "up 7 days"},
		{name: "proc uptime", command: "cat /proc/uptime", wantStdout: "604800.00 "},
		{name: "serial", command: "sudo dmidecode -s system-serial-number", wantStdout: "SIM-node-1"},
		{name: "lscpu", command: "lscpu", wantStdout: "AMD EPYC"},
		{name: "ibstat", command: "ibstat", wantStdout: "mlx5_0"},
		{name: "echo test", command: "echo test", wantStdout: "test\n"},
		{name: "ssh test", command: "echo 'Testing SSH connection'", wantStdout: "Testing SSH connection"},
		{name: "slurm conf", command: "echo $SLURM_CONF", wantStdout: "/etc/slurm/slurm.conf"},
		{name: "lshw", command: "lshw -C display", wantStdout: "NVIDIA simulated GPU"},
		{name: "modinfo", command: "modinfo nvidia", wantStdout: "555.00.00"},
		{name: "lstopo", command: "lstopo", wantStdout: "Machine"},
		{name: "mst", command: "sudo mst status -v", wantStdout: "MST modules loaded"},
		{name: "nvme", command: "sudo nvme list", wantStdout: "SIM NVMe"},
		{name: "dmesg nvrm", command: "dmesg | grep NVRM"},
		{name: "dmesg ipmi", command: "dmesg | grep -i ipmi | tail -n 50"},
		{name: "lsmod ipmi", command: "lsmod | grep ipmi", wantStdout: "ipmi_si"},
		{name: "ipmitool sensor", command: "sudo ipmitool sensor list", wantStdout: "Pwr Consumption"},
		{name: "ipmitool fru", command: "sudo ipmitool fru print", wantStdout: "FRU Device"},
		{name: "ipmitool lan", command: "sudo ipmitool lan print", wantStdout: "IP Address"},
		{name: "ipmitool bootparam", command: "ipmitool -H bmc -U user chassis bootparam get 5", wantStdout: "Boot Flags"},
		{name: "ipmitool user list", command: `sudo ipmitool -L OPERATOR user list 1 | awk '{print $1 " " $2}' | grep admin | awk '{print $1}'`, wantStdout: "2\n"},
		{name: "lsblk disk count", command: "lsblk -d -o NAME,TYPE | grep -c disk", wantStdout: "4\n"},
		{name: "tpm missing", command: "ls -la /dev/tpm*", wantStdout: "NO_TPM"},
		{name: "ping external", command: "ping -c 3 8.8.8.8 && ping -c 3 nvcr.io", wantStdout: "0% packet loss"},
		{name: "curl headers", command: "curl -I https://nvcr.io", wantStdout: "HTTP/1.1 200 OK"},
		{name: "curl body", command: "curl https://example.test/artifact", wantStdout: "{}"},
		{name: "resource compound", command: "free -h && df -h / && uptime", wantStdout: "Filesystem"},
		{name: "df", command: "df -h", wantStdout: "Filesystem"},
		{name: "free", command: "free -h", wantStdout: "Mem:"},
		{name: "ip link", command: "ip link show | grep state UP", wantStdout: "4\n"},
		{name: "ip route", command: "ip --json route", wantStdout: `"dst":"198.51.100.0/24"`},
		{name: "wfrun version", command: "wfrun version", wantStdout: "v5.0.0"},
		{name: "wfrun setup", command: "wfrun setup", wantStdout: "setup complete"},
		{name: "wfrun exec", command: "wfrun exec -- screen.py snst", wantStdout: `"status":"PASS"`},
		{name: "nvcloudhealth", command: "/opt/bin/wrappers/nvcloudhealth -config=dcgmi", wantStdout: `"status":"PASS"`},
		{name: "multiperf", command: "multiperf --json", wantStdout: `"status":"PASS"`},
		{name: "multinccl", command: "multinccl --json", wantStdout: `"status":"PASS"`},
		{name: "test dir", command: "test -d /cm/shared"},
		{name: "automation ls", command: "ls /automation"},
		{name: "shared ls", command: "ls /cm/shared", wantStdout: "hobbits"},
		{name: "specializediag cat", command: "cat $(ls -t ~/specializediag_*_summary.log 2>/dev/null | head -1)", wantStdout: "No summary log found"},
		{name: "cat json", command: "cat /tmp/result.json", wantStdout: "{}"},
		{name: "kill", command: "kill -SIGTERM 123"},
		{name: "poll script", command: "bash /tmp/poll.sh", wantStdout: `"status":"COMPLETED"`},
		{name: "mkdir", command: "mkdir -p /tmp/a"},
		{name: "install dir", command: "install -d /tmp/a"},
		{name: "chmod", command: "chmod +x /tmp/a"},
		{name: "move", command: "sudo mv /tmp/a /tmp/b"},
		{name: "remove", command: "sudo rm -f /tmp/a"},
		{name: "touch", command: "touch /tmp/a"},
		{name: "tee", command: "tee /tmp/a"},
		{name: "printf", command: "printf hello"},
		{name: "generic echo", command: "echo hello"},
		{name: "modprobe", command: "modprobe nvidia_uvm"},
		{name: "enroot", command: "enroot version"},
		{name: "systemd-cat", command: "systemd-cat echo hello"},
		{name: "proc modules", command: "grep nvidia_uvm /proc/modules", wantStdout: "nvidia_uvm"},
		{name: "timedatectl", command: "timedatectl show", wantStdout: "Timezone=UTC"},
		{name: "tsh status", command: "tsh status", wantStdout: "Logged in"},
		{name: "tsh version", command: "tsh version", wantStdout: "Teleport"},
		{name: "imex check", command: "imex-check"},
		{name: "prolog", command: "prolog"},
		{name: "epilog", command: "epilog"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			response, err := cluster.ResolveCommand("node-1", tc.command)
			if err != nil {
				t.Fatalf("ResolveCommand failed: %v", err)
			}
			assertResponse(t, response, tc.wantStdout, tc.wantExit)
		})
	}
}

func TestCommandModeCoverage(t *testing.T) {
	t.Run("sample mode", func(t *testing.T) {
		dir := t.TempDir()
		samplePath := filepath.Join(dir, "sample.json")
		if err := os.WriteFile(samplePath, []byte(`{"stdout":"from sample\n","stderr":"sample err\n","exit_code":7}`), 0o600); err != nil {
			t.Fatalf("WriteFile sample failed: %v", err)
		}
		scenario := imexScenario()
		scenario.BaseDir = dir
		scenario.Commands = map[string]CommandMode{
			"nvidia-smi -q": CommandModeSample,
		}
		scenario.Samples = []Sample{{
			Command: "nvidia-smi -q",
			State:   "triage",
			Path:    "sample.json",
		}}
		cluster := newRenderedCluster("node-1")
		if err := cluster.InjectScenario("node-1", scenario); err != nil {
			t.Fatalf("InjectScenario failed: %v", err)
		}
		response, err := cluster.ResolveCommand("node-1", "nvidia-smi -q")
		if err != nil {
			t.Fatalf("ResolveCommand failed: %v", err)
		}
		assertResponse(t, response, "from sample", 7)
		if !strings.Contains(response.Stderr, "sample err") {
			t.Fatalf("Stderr = %q, want sample err", response.Stderr)
		}
	})

	t.Run("silent success mode", func(t *testing.T) {
		scenario := imexScenario()
		scenario.Commands = map[string]CommandMode{
			"custom silent": CommandModeSilentSuccess,
		}
		cluster := newRenderedCluster("node-1")
		if err := cluster.InjectScenario("node-1", scenario); err != nil {
			t.Fatalf("InjectScenario failed: %v", err)
		}
		response, err := cluster.ResolveCommand("node-1", "custom silent command")
		if err != nil {
			t.Fatalf("ResolveCommand failed: %v", err)
		}
		assertResponse(t, response, "", 0)
	})

	t.Run("unmatched warn policy", func(t *testing.T) {
		scenario := imexScenario()
		scenario.UnmatchedCommand = UnmatchedCommandWarn
		cluster := newRenderedCluster("node-1")
		if err := cluster.InjectScenario("node-1", scenario); err != nil {
			t.Fatalf("InjectScenario failed: %v", err)
		}
		response, err := cluster.ResolveCommand("node-1", "definitely-unmatched-command")
		if err != nil {
			t.Fatalf("ResolveCommand failed: %v", err)
		}
		if !strings.Contains(response.Stderr, "warning: unmatched simulator command") {
			t.Fatalf("Stderr = %q, want unmatched warning", response.Stderr)
		}
	})

	t.Run("unmatched fail policy", func(t *testing.T) {
		scenario := imexScenario()
		scenario.UnmatchedCommand = UnmatchedCommandFail
		cluster := newRenderedCluster("node-1")
		if err := cluster.InjectScenario("node-1", scenario); err != nil {
			t.Fatalf("InjectScenario failed: %v", err)
		}
		response, err := cluster.ResolveCommand("node-1", "definitely-unmatched-command")
		if err != nil {
			t.Fatalf("ResolveCommand failed: %v", err)
		}
		assertResponse(t, response, "", 127)
		if !strings.Contains(response.Stderr, "unmatched simulator command") {
			t.Fatalf("Stderr = %q, want unmatched error", response.Stderr)
		}
	})
}
