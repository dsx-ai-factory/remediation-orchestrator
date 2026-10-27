// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

func gpuResetScript(expectedGPUCount int, serviceCandidates []string) string {
	quotedServices := make([]string, 0, len(serviceCandidates))
	for _, service := range serviceCandidates {
		quotedServices = append(quotedServices, command.ShellQuote(service))
	}
	return fmt.Sprintf(`set -uo pipefail

expected_gpu_count=%d
gpu_reset_timeout_seconds=%d
gpu_reset_kill_after_seconds=%d
service_stop_wait_attempts=%d
service_restore_wait_attempts=%d
service_state_poll_seconds=%d
cleanup_command_attempts=%d
# Canonical units retain this dependency-safe candidate order. Shutdown walks
# the managed units in reverse so aliases cannot cause duplicate operations.
service_candidates=(
%s
)
# Bash 3.2 treats an initialized-but-empty array as unbound under set -u.
# Retain an empty sentinel so cleanup is also safe on early preflight exits.
managed_services=("")
active_services=("")
mask_attempted_services=("")
modules_to_restore=("")
cleanup_done=0
cleanup_ok=1
reset_attempted=0

was_active() {
  local wanted=$1 service
  for service in "${active_services[@]}"; do
    if [[ "$service" == "$wanted" ]]; then
      return 0
    fi
  done
  return 1
}

is_managed() {
  local wanted=$1 service
  for service in "${managed_services[@]}"; do
    if [[ "$service" == "$wanted" ]]; then
      return 0
    fi
  done
  return 1
}

should_restore_module() {
  local wanted=$1 module
  for module in "${modules_to_restore[@]}"; do
    if [[ "$module" == "$wanted" ]]; then
      return 0
    fi
  done
  return 1
}

retry_cleanup_command() {
  local attempt
  for ((attempt = 1; attempt <= cleanup_command_attempts; attempt++)); do
    if "$@"; then
      return 0
    fi
    if (( attempt < cleanup_command_attempts )); then
      sleep "$service_state_poll_seconds"
    fi
  done
  return 1
}

wait_for_services_inactive() {
  local attempt service state
  for ((attempt = 1; attempt <= service_stop_wait_attempts; attempt++)); do
    pending_services=("")
    pending_count=0
    for service in "${managed_services[@]}"; do
      [[ -n "$service" ]] || continue
      state=$(systemctl is-active "$service" 2>/dev/null || true)
      if [[ "$state" != "inactive" ]]; then
        pending_services+=("$service:$state")
        ((pending_count++))
      fi
    done
    if (( pending_count == 0 )); then
      return 0
    fi
    if (( attempt < service_stop_wait_attempts )); then
      sleep "$service_state_poll_seconds"
    fi
  done
  echo "ABORT: services did not become inactive: ${pending_services[*]}" >&2
  return 1
}

wait_for_services_active() {
  local attempt service state
  for ((attempt = 1; attempt <= service_restore_wait_attempts; attempt++)); do
    pending_services=("")
    pending_count=0
    for service in "${active_services[@]}"; do
      [[ -n "$service" ]] || continue
      state=$(systemctl is-active "$service" 2>/dev/null || true)
      if [[ "$state" != "active" ]]; then
        pending_services+=("$service:$state")
        ((pending_count++))
      fi
    done
    if (( pending_count == 0 )); then
      return 0
    fi
    if (( attempt < service_restore_wait_attempts )); then
      sleep "$service_state_poll_seconds"
    fi
  done
  echo "FAILED to restore active services: ${pending_services[*]}" >&2
  return 1
}

cleanup() {
  local module service
  if (( cleanup_done == 1 )); then
    return
  fi
  cleanup_done=1
  echo "=== cleanup: reload modules ==="
  for module in nvidia_modeset nvidia_drm nvidia_uvm gdrdrv; do
    if should_restore_module "$module"; then
      if retry_cleanup_command modprobe "$module"; then
        echo "reloaded $module"
      else
        echo "FAILED to reload $module" >&2
        cleanup_ok=0
      fi
    fi
  done

  if (( ${#modules_to_restore[@]} > 1 )); then
    restored_lsmod_output=$(lsmod 2>&1)
    restored_lsmod_rc=$?
    if (( restored_lsmod_rc != 0 )); then
      echo "FAILED to inspect reloaded modules: $restored_lsmod_output" >&2
      cleanup_ok=0
    else
      for module in nvidia_modeset nvidia_drm nvidia_uvm gdrdrv; do
        if should_restore_module "$module" && ! grep -q "^${module} " <<<"$restored_lsmod_output"; then
          echo "FAILED to verify reloaded module $module" >&2
          cleanup_ok=0
        fi
      done
    fi
  fi

  echo "=== cleanup: remove runtime service masks ==="
  for service in "${mask_attempted_services[@]}"; do
    [[ -n "$service" ]] || continue
    if retry_cleanup_command systemctl unmask --runtime "$service"; then
      echo "unmasked $service"
    else
      echo "FAILED to unmask $service" >&2
      cleanup_ok=0
    fi
  done

  echo "=== cleanup: restart originally active services ==="
  for service in "${managed_services[@]}"; do
    [[ -n "$service" ]] || continue
    if was_active "$service"; then
      if retry_cleanup_command systemctl start --no-block "$service"; then
        echo "queued start for $service"
      else
        echo "FAILED to queue start for $service" >&2
        cleanup_ok=0
      fi
    fi
  done

  if ! wait_for_services_active; then
    cleanup_ok=0
  fi
}

on_exit() {
  local original_rc=$1
  # Cancellation targets the whole process group. Ignore further termination
  # signals before spawning restoration commands so they inherit that policy
  # and the cancellation grace period can be used to finish cleanup.
  trap '' HUP INT TERM
  trap - EXIT
  cleanup

  if (( cleanup_ok != 1 )); then
    echo "RESULT: FAILURE: service or module restoration failed" >&2
    exit 10
  fi

  # Preserve the original reset failure. Verification is meaningful only after
  # the reset itself succeeded; cleanup failures above still take precedence.
  if (( original_rc == 0 && reset_attempted == 1 )); then
    echo "=== final verification ==="
    verify_gpu_output=$(nvidia-smi -L 2>&1)
    verify_gpu_rc=$?
    echo "$verify_gpu_output"
    if (( verify_gpu_rc != 0 )); then
      echo "RESULT: FAILURE: nvidia-smi failed after reset" >&2
      exit 11
    fi
    verify_gpu_count=$(grep -c '^GPU [0-9]' <<<"$verify_gpu_output" || true)
    if (( verify_gpu_count != expected_gpu_count )); then
      echo "RESULT: FAILURE: expected $expected_gpu_count GPUs after reset, found $verify_gpu_count" >&2
      exit 11
    fi
  fi

  if (( original_rc == 0 )); then
    echo "RESULT: SUCCESS"
  fi

  exit "$original_rc"
}

trap 'on_exit $?' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT TERM

if ! command -v timeout >/dev/null 2>&1; then
  echo "ABORT: timeout command is required for GPU reset" >&2
  exit 2
fi
if ! timeout --foreground --signal=TERM --kill-after=1s 1s true >/dev/null 2>&1; then
  echo "ABORT: timeout command does not support the required options" >&2
  exit 2
fi

echo "=== preflight: GPU count ==="
gpu_list_output=$(nvidia-smi -L 2>&1)
gpu_list_rc=$?
echo "$gpu_list_output"
if (( gpu_list_rc != 0 )); then
  echo "ABORT: failed to list GPUs" >&2
  exit 2
fi
gpu_count=$(grep -c '^GPU [0-9]' <<<"$gpu_list_output" || true)
if (( gpu_count != expected_gpu_count )); then
  echo "ABORT: expected $expected_gpu_count GPUs, found $gpu_count" >&2
  exit 2
fi

echo "=== preflight: compute applications ==="
compute_apps=$(nvidia-smi --query-compute-apps=pid,process_name,gpu_bus_id --format=csv,noheader 2>&1)
compute_apps_rc=$?
if (( compute_apps_rc != 0 )); then
  echo "ABORT: failed to query compute applications: $compute_apps" >&2
  exit 2
fi
if [[ -n "$compute_apps" ]]; then
  echo "$compute_apps"
  echo "ABORT: compute applications are active" >&2
  exit 3
fi
echo "none"

# Capture every service before stopping any. Stopping one unit can indirectly
# stop a dependent unit, but both must still be restored after the reset.
echo "=== capture service state ==="
for service in "${service_candidates[@]}"; do
  load_state=$(systemctl show "$service" -p LoadState --value)
  load_state_rc=$?
  if (( load_state_rc != 0 )); then
    echo "ABORT: failed to inspect $service: $load_state" >&2
    exit 2
  fi
  if [[ -z "$load_state" || "$load_state" == "not-found" ]]; then
    echo "not installed: $service"
  else
    unit_id=$(systemctl show "$service" -p Id --value)
    unit_id_rc=$?
    if (( unit_id_rc != 0 )) || [[ -z "$unit_id" ]]; then
      echo "ABORT: failed to resolve canonical unit for $service: $unit_id" >&2
      exit 2
    fi
    canonical_service=${unit_id%%.service}
    if is_managed "$canonical_service"; then
      echo "alias: $service -> $canonical_service"
      continue
    fi
    active_state=$(systemctl show "$canonical_service" -p ActiveState --value)
    active_state_rc=$?
    if (( active_state_rc != 0 )); then
      echo "ABORT: failed to inspect active state for $canonical_service: $active_state" >&2
      exit 2
    fi
    if [[ "$load_state" == "masked" ]]; then
      if [[ "$active_state" == "active" ]]; then
        echo "ABORT: $canonical_service is active but already masked; original state cannot be restored safely" >&2
        exit 2
      elif [[ "$active_state" != "inactive" && "$active_state" != "failed" ]]; then
        echo "ABORT: masked service $canonical_service is in transitional or unknown state: $active_state" >&2
        exit 2
      fi
      echo "already masked: $canonical_service ($active_state)"
    elif [[ "$active_state" == "active" ]]; then
      managed_services+=("$canonical_service")
      active_services+=("$canonical_service")
      echo "active: $canonical_service"
    elif [[ "$active_state" == "inactive" ]]; then
      managed_services+=("$canonical_service")
      echo "already inactive: $canonical_service"
    elif [[ "$active_state" == "failed" ]]; then
      echo "already failed: $canonical_service"
    else
      echo "ABORT: $canonical_service is in transitional or unknown state: $active_state" >&2
      exit 2
    fi
  fi
done

echo "=== runtime-mask managed services ==="
for service in "${managed_services[@]}"; do
  [[ -n "$service" ]] || continue
  # Record the attempt first because cancellation can arrive after systemd
  # creates the mask but before this shell observes the command result.
  mask_attempted_services+=("$service")
  if systemctl mask --runtime "$service"; then
    echo "masked $service"
  else
    echo "ABORT: failed to mask $service" >&2
    exit 4
  fi
done

echo "=== stop managed services ==="
for ((service_index = ${#managed_services[@]} - 1; service_index >= 0; service_index--)); do
  service=${managed_services[$service_index]}
  [[ -n "$service" ]] || continue
  if systemctl stop --no-block "$service"; then
    echo "queued stop for $service"
  else
    echo "ABORT: failed to queue stop for $service" >&2
    exit 4
  fi
done

if ! wait_for_services_inactive; then
  exit 5
fi

echo "=== lsof GPU holders ==="
lsof_output=$(lsof -t -w -nP /dev/nvidia* 2>&1)
lsof_rc=$?
if (( lsof_rc == 0 )); then
  echo "$lsof_output"
  echo "ABORT: GPU device holders remain" >&2
  exit 6
fi
if (( lsof_rc != 1 )) || [[ -n "$lsof_output" ]]; then
  echo "ABORT: lsof GPU holder check failed: $lsof_output" >&2
  exit 2
fi
echo "none"

echo "=== fuser GPU holders ==="
fuser_output=$(fuser /dev/nvidia* 2>&1)
fuser_rc=$?
if (( fuser_rc == 0 )); then
  echo "$fuser_output"
  echo "ABORT: GPU device holders remain" >&2
  exit 7
fi
if (( fuser_rc != 1 )) || [[ -n "$fuser_output" ]]; then
  echo "ABORT: fuser GPU holder check failed: $fuser_output" >&2
  exit 2
fi
echo "none"

echo "=== unload auxiliary modules ==="
lsmod_output=$(lsmod 2>&1)
lsmod_rc=$?
if (( lsmod_rc != 0 )); then
  echo "ABORT: failed to inspect loaded modules: $lsmod_output" >&2
  exit 2
fi
for module in gdrdrv nvidia_uvm nvidia_drm nvidia_modeset; do
  if grep -q "^${module} " <<<"$lsmod_output"; then
    modules_to_restore+=("$module")
  fi
done
for module in gdrdrv nvidia_uvm nvidia_drm nvidia_modeset; do
  if should_restore_module "$module"; then
    if modprobe -r "$module"; then
      echo "unloaded $module"
    else
      echo "ABORT: failed to unload $module" >&2
      exit 8
    fi
  else
    echo "already unloaded: $module"
  fi
done

echo "=== ensure base NVIDIA module ==="
base_module_output=$(lsmod 2>&1)
base_module_rc=$?
if (( base_module_rc != 0 )); then
  echo "ABORT: failed to inspect base NVIDIA module: $base_module_output" >&2
  exit 2
fi
if ! grep -q '^nvidia ' <<<"$base_module_output"; then
  if modprobe nvidia; then
    echo "loaded nvidia"
  else
    echo "ABORT: failed to load base NVIDIA module" >&2
    exit 8
  fi
fi

echo "=== GPU reset ==="
reset_attempted=1
reset_output=$(timeout --foreground --signal=TERM --kill-after="${gpu_reset_kill_after_seconds}s" "${gpu_reset_timeout_seconds}s" nvidia-smi --gpu-reset 2>&1)
reset_rc=$?
echo "$reset_output"
success_count=$(grep -c "was successfully reset\." <<<"$reset_output" || true)
echo "reset exit code: $reset_rc"
echo "successful GPU count: $success_count"
if (( reset_rc == 124 || reset_rc == 137 )); then
  echo "RESULT: FAILURE: nvidia-smi GPU reset timed out after ${gpu_reset_timeout_seconds} seconds" >&2
  exit 12
fi
if (( reset_rc != 0 || success_count != expected_gpu_count )); then
  echo "RESULT: FAILURE: nvidia-smi GPU reset did not succeed for every GPU" >&2
  exit 9
fi

exit 0
`, expectedGPUCount, int(gpuResetCommandTimeout/time.Second), int(gpuResetCommandKillAfter/time.Second), gpuResetServiceStopWaitAttempts, gpuResetServiceRestoreWaitAttempts, gpuResetServiceStatePollSeconds, gpuResetCleanupCommandAttempts, "  "+strings.Join(quotedServices, "\n  "))
}
