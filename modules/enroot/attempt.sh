# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

# Step 1: Resolve stable host paths once so retries address the same attempt state.
attempt_started=$SECONDS
log_directory="$MAESTRO_CONTAINER_LOG_DIRECTORY"
container_log_directory="$log_directory/container"
squash_path="$MAESTRO_CONTAINER_SQUASH_PATH"
squash_directory="$(dirname "$squash_path")"
partial_squash_path="${squash_path}.partial"
container_name="$MAESTRO_CONTAINER_NAME"
cleanup_log="$log_directory/cleanup.log"
enroot_config_path="$squash_directory/.maestro-enroot"
enroot_credentials_path="$enroot_config_path/.credentials"
environment_directory=""
mkdir -p "$log_directory" "$squash_directory"

# Step 2: Use privilege only for the runtime lifecycle; image import retains the
# invoking user's cache and credential boundary.
enroot_runtime=(enroot)
case "${MAESTRO_CONTAINER_RUN_AS_ROOT:-false}" in
true)
	export ENROOT_ALLOW_SUPERUSER=y
	enroot_runtime=(sudo --non-interactive --preserve-env=ENROOT_ALLOW_SUPERUSER enroot)
	;;
false) ;;
*) exit 64 ;;
esac

# Step 3: Erase registry material before Enroot hooks can observe the host environment.
clear_registry_credentials() {
	if [[ -f "$enroot_credentials_path" ]]; then
		if ! rm -f -- "$enroot_credentials_path"; then
			[[ ! -L "$enroot_credentials_path" ]] || return 1
			: >"$enroot_credentials_path" || return 1
		fi
	fi
	unset MAESTRO_CONTAINER_REGISTRY_PASSWORD
	unset MAESTRO_CONTAINER_REGISTRY_USER
	unset MAESTRO_CONTAINER_REGISTRY_HOST
	unset ENROOT_CONFIG_PATH
	return 0
}

# Step 4: Bound cleanup so a hung runtime cannot replace the primary outcome.
remove_container() {
	timeout --signal=TERM --kill-after="${MAESTRO_CONTAINER_CLEANUP_KILL_AFTER_SECONDS}s" \
		"${MAESTRO_CONTAINER_CLEANUP_TIMEOUT_SECONDS}s" \
		bash -c '
cleanup_log="$1"
container_name="$2"
shift 2
unset MAESTRO_CONTAINER_REGISTRY_PASSWORD
unset MAESTRO_CONTAINER_REGISTRY_USER
unset MAESTRO_CONTAINER_REGISTRY_HOST
unset ENROOT_CONFIG_PATH
exec >>"$cleanup_log" 2>&1
exec "$@" remove -f "$container_name" </dev/null
' maestro-container-cleanup "$cleanup_log" "$container_name" "${enroot_runtime[@]}" || true
	return 0
}
cleanup() {
	clear_registry_credentials || true
	if [[ -n "$environment_directory" ]]; then
		rm -f -- "$environment_directory/environ.sh" || true
		rmdir -- "$environment_directory" || true
	fi
	remove_container
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

# Step 5: Rotate container-writable state without traversing untrusted contents
# because a command activity retry reuses the deterministic attempt name.
remove_container
if [[ -e "$container_log_directory" || -L "$container_log_directory" ]]; then
	quarantine_directory="$(mktemp -d "$squash_directory/.maestro-container-quarantine.XXXXXXXXXX")"
	mv -T -- "$container_log_directory" "$quarantine_directory/container"
fi
mkdir -p "$container_log_directory"

# Step 6: Emit bounded, no-follow result markers for deterministic Go parsing.
emit_status() {
	phase="$1"
	reason="$2"
	exit_code="$3"
	printf 'MAESTRO_CONTAINER_RUN_STATUS:%s:%s:%s\n' "$phase" "$reason" "$exit_code"
	results_path="$container_log_directory/results.json"
	result_reader=(dd)
	if [[ "${MAESTRO_CONTAINER_RUN_AS_ROOT:-false}" == "true" ]]; then
		if ! sudo --non-interactive test -e "$results_path" &&
			! sudo --non-interactive test -L "$results_path"; then
			return
		fi
		result_is_regular=false
		if sudo --non-interactive test -f "$results_path"; then
			result_is_regular=true
		fi
		result_reader=(sudo --non-interactive dd)
	else
		if [[ ! -e "$results_path" && ! -L "$results_path" ]]; then
			return
		fi
		result_is_regular=false
		if [[ -f "$results_path" ]]; then
			result_is_regular=true
		fi
	fi
	if [[ "$result_is_regular" == "true" ]] &&
		encoded_results="$("${result_reader[@]}" iflag=nofollow,count_bytes if="$results_path" count=1048577 status=none 2>/dev/null | base64 | tr -d '\n')"; then
		encoded_length=${#encoded_results}
		padding=0
		if [[ "$encoded_results" == *== ]]; then
			padding=2
		elif [[ "$encoded_results" == *= ]]; then
			padding=1
		fi
		results_length=$((encoded_length / 4 * 3 - padding))
		if ((results_length <= 1048576)); then
			printf 'MAESTRO_CONTAINER_RUN_RESULTS:%s\n' "$encoded_results"
		else
			printf 'MAESTRO_CONTAINER_RUN_RESULTS_ERROR:too_large\n'
		fi
	else
		printf 'MAESTRO_CONTAINER_RUN_RESULTS:\n'
	fi
}

# Step 7: Publish only a complete squash image within the shared preparation budget.
preparation_started=$SECONDS
if [[ ! -f "$squash_path" ]]; then
	if [[ -n "${MAESTRO_CONTAINER_REGISTRY_USER:-}" || -n "${MAESTRO_CONTAINER_REGISTRY_PASSWORD:-}" ]]; then
		if [[ -z "${MAESTRO_CONTAINER_REGISTRY_HOST:-}" ||
			-z "${MAESTRO_CONTAINER_REGISTRY_USER:-}" ||
			-z "${MAESTRO_CONTAINER_REGISTRY_PASSWORD:-}" ||
			"$MAESTRO_CONTAINER_REGISTRY_HOST" == *[$' \t\r\n']* ||
			"$MAESTRO_CONTAINER_REGISTRY_USER" == *[$' \t\r\n']* ||
			"$MAESTRO_CONTAINER_REGISTRY_PASSWORD" == *[$' \t\r\n']* ]]; then
			emit_status import failed 65
			exit 0
		fi
		mkdir -p -m 700 "$enroot_config_path"
		chmod 700 "$enroot_config_path"
		printf 'machine %s login %s password %s\n' \
			"$MAESTRO_CONTAINER_REGISTRY_HOST" \
			"$MAESTRO_CONTAINER_REGISTRY_USER" \
			"$MAESTRO_CONTAINER_REGISTRY_PASSWORD" \
			>"$enroot_credentials_path"
		chmod 600 "$enroot_credentials_path"
		export ENROOT_CONFIG_PATH="$enroot_config_path"
	fi
	rm -f -- "$partial_squash_path"
	import_delay="$MAESTRO_IMPORT_INITIAL_BACKOFF_SECONDS"
	current_import_stderr="$log_directory/import.stderr.current.log"
	while true; do
		import_elapsed=$((SECONDS - preparation_started))
		import_remaining=$((MAESTRO_IMPORT_MAX_DURATION_SECONDS - import_elapsed))
		attempt_elapsed=$((SECONDS - attempt_started))
		attempt_remaining=$((MAESTRO_CONTAINER_ATTEMPT_TIMEOUT_SECONDS - attempt_elapsed))
		if ((import_remaining > attempt_remaining)); then
			import_remaining=$attempt_remaining
		fi
		import_kill_after=10
		if ((import_remaining <= import_kill_after)); then
			emit_status import timeout 124
			exit 0
		fi
		import_timeout="$MAESTRO_IMPORT_TIMEOUT_SECONDS"
		import_execution_remaining=$((import_remaining - import_kill_after))
		if ((import_timeout > import_execution_remaining)); then
			import_timeout="$import_execution_remaining"
		fi
		printf 'starting enroot import at second %s\n' "$SECONDS" >>"$log_directory/import.stdout.log"
		: >"$current_import_stderr"
		set +e
		ENROOT_CONNECT_TIMEOUT=30 \
			ENROOT_TRANSFER_RETRIES=0 \
			ENROOT_TRANSFER_TIMEOUT="$import_timeout" \
			timeout --signal=TERM --kill-after="${import_kill_after}s" \
			"${import_timeout}s" \
			enroot import --output "$partial_squash_path" "$MAESTRO_CONTAINER_IMAGE" \
			</dev/null \
			>>"$log_directory/import.stdout.log" \
			2>"$current_import_stderr"
		import_exit=$?
		set -e
		cat "$current_import_stderr" >>"$log_directory/import.stderr.log"
		if ((import_exit == 0)); then
			mv -f -- "$partial_squash_path" "$squash_path"
			rm -f -- "$current_import_stderr"
			break
		fi

		rm -f -- "$partial_squash_path"
		if ((import_exit == 124)); then
			rm -f -- "$current_import_stderr"
			emit_status import timeout "$import_exit"
			exit 0
		fi
		if grep -Eq '(^|[^0-9])404([^0-9]|$)' "$current_import_stderr"; then
			rm -f -- "$current_import_stderr"
			emit_status import not_found "$import_exit"
			exit 0
		fi
		if ((import_exit == 137 || import_exit == 143)) ||
			grep -Eqi 'signal: killed|(^|[^[:alpha:]])killed([^[:alpha:]]|$)' "$current_import_stderr"; then
			rm -f -- "$current_import_stderr"
			emit_status import killed "$import_exit"
			exit 0
		fi
		rm -f -- "$current_import_stderr"

		import_elapsed=$((SECONDS - preparation_started))
		attempt_elapsed=$((SECONDS - attempt_started))
		if ((attempt_elapsed + import_delay >= MAESTRO_CONTAINER_ATTEMPT_TIMEOUT_SECONDS)); then
			emit_status import timeout "$import_exit"
			exit 0
		fi
		if ((import_elapsed + import_delay >= MAESTRO_IMPORT_MAX_DURATION_SECONDS)); then
			emit_status import failed "$import_exit"
			exit 0
		fi
		sleep "$import_delay"
		import_delay=$(((import_delay * 3 + 1) / 2))
	done
fi
if ! clear_registry_credentials; then
	emit_status import failed 65
	exit 0
fi

# Step 8: Reserve termination grace while creating within the remaining budget.
set +e
preparation_elapsed=$((SECONDS - preparation_started))
preparation_remaining=$((MAESTRO_IMPORT_MAX_DURATION_SECONDS - preparation_elapsed))
attempt_elapsed=$((SECONDS - attempt_started))
attempt_remaining=$((MAESTRO_CONTAINER_ATTEMPT_TIMEOUT_SECONDS - attempt_elapsed))
if ((preparation_remaining > attempt_remaining)); then
	preparation_remaining=$attempt_remaining
fi
create_kill_after=10
if ((preparation_remaining <= create_kill_after)); then
	emit_status create timeout 124
	exit 0
fi
create_timeout=$((preparation_remaining - create_kill_after))
timeout --signal=TERM --kill-after="${create_kill_after}s" \
	"${create_timeout}s" \
	"${enroot_runtime[@]}" create --name "$container_name" "$squash_path" \
	</dev/null \
	>>"$log_directory/create.stdout.log" \
	2>>"$log_directory/create.stderr.log"
create_exit=$?
set -e
if ((create_exit == 124)); then
	emit_status create timeout "$create_exit"
	exit 0
fi
if ((create_exit == 137 || create_exit == 143)); then
	emit_status create killed "$create_exit"
	exit 0
fi
if ((create_exit != 0)); then
	emit_status create failed "$create_exit"
	exit 0
fi

# Step 9: Typed secret values must stay out of argv and generated callback config.
# Caller names remain container targets, so PATH/BASH_ENV/LD_PRELOAD cannot
# configure the host. Since sudo resets the environment, forward only generated
# slots across the privilege boundary for the callback to read.
start_args=(start --rw)
for ((i = 0; i < MAESTRO_CONTAINER_MOUNT_COUNT; i++)); do
	mount_variable="MAESTRO_CONTAINER_MOUNT_${i}"
	start_args+=(-m "${!mount_variable}")
done
start_args+=(-m "$container_log_directory:/logs")
transport_slots=()
has_secrets=false
for ((i = 0; i < MAESTRO_CONTAINER_ENVIRONMENT_COUNT; i++)); do
	name_variable="MAESTRO_CONTAINER_ENVIRONMENT_${i}_NAME"
	value_variable="MAESTRO_CONTAINER_ENVIRONMENT_${i}_VALUE"
	secret_variable="MAESTRO_CONTAINER_ENVIRONMENT_${i}_SECRET"
	if [[ "${!secret_variable:-false}" == "true" ]]; then
		# Enroot's callback is line-based; reject only resolved typed secrets.
		if [[ "${!value_variable}" == *[$'\r\n']* ]]; then
			emit_status start failed 65
			exit 0
		fi
		has_secrets=true
	fi
	transport_slots+=("$name_variable" "$value_variable")
done
enroot_start=("${enroot_runtime[@]}")
if [[ "$has_secrets" == "true" ]]; then
	# Enroot applies callback output before CLI values. Keep the complete sorted
	# stream together so literal multiline assignments retain their precedence.
	environment_lines="$(
		for ((i = 0; i < MAESTRO_CONTAINER_ENVIRONMENT_COUNT; i++)); do
			name_variable="MAESTRO_CONTAINER_ENVIRONMENT_${i}_NAME"
			value_variable="MAESTRO_CONTAINER_ENVIRONMENT_${i}_VALUE"
			printf '%s=%s\n' "${!name_variable}" "${!value_variable}"
		done
	)"
	# Match Enroot's CLI line validation, including its trailing-newline trim.
	while IFS= read -r environment_line; do
		if [[ ! "$environment_line" =~ ^[[:alpha:]_][[:alnum:]_]*(=|$) ]]; then
			emit_status start failed 1
			exit 0
		fi
	done <<<"$environment_lines"
	unset environment_lines environment_line
	# A fresh private directory avoids shared retry paths, symlinks and uploads.
	environment_directory="$(
		umask 077
		mktemp -d /tmp/maestro-enroot-environ.XXXXXXXXXX
	)"
	chmod 700 "$environment_directory"
	(
		umask 077
		exec >"$environment_directory/environ.sh"
		cat <<'MAESTRO_ENVIRON'
environ() {
	(
		local i name_variable value_variable environment_lines
		environment_lines="$(
			for ((i = 0; i < MAESTRO_CONTAINER_ENVIRONMENT_COUNT; i++)); do
				name_variable="MAESTRO_CONTAINER_ENVIRONMENT_${i}_NAME"
				value_variable="MAESTRO_CONTAINER_ENVIRONMENT_${i}_VALUE"
				printf '%s=%s\n' "${!name_variable}" "${!value_variable}"
			done
		)"
		# Literal bare-name lookups must not expose the generated transport slots.
		for ((i = 0; i < MAESTRO_CONTAINER_ENVIRONMENT_COUNT; i++)); do
			unset "MAESTRO_CONTAINER_ENVIRONMENT_${i}_NAME" "MAESTRO_CONTAINER_ENVIRONMENT_${i}_VALUE" "MAESTRO_CONTAINER_ENVIRONMENT_${i}_SECRET"
		done
		unset MAESTRO_CONTAINER_ENVIRONMENT_COUNT
		# Literal continuation lines may request a name from the runtime environment.
		# Values stay on stdin; Enroot still owns quote and reserved-name formatting.
		awk 'index($0, "=") { print; next } { print $0 "=" ENVIRON[$0] }' <<<"$environment_lines"
	)
}
MAESTRO_ENVIRON
	)
	chmod 600 "$environment_directory/environ.sh"
	start_args+=(--conf "$environment_directory/environ.sh")
	if [[ "$MAESTRO_CONTAINER_RUN_AS_ROOT" == "true" ]]; then
		preserve_environment="ENROOT_ALLOW_SUPERUSER,MAESTRO_CONTAINER_ENVIRONMENT_COUNT"
		for slot in "${transport_slots[@]}"; do preserve_environment+=",$slot"; done
		enroot_start=(sudo --non-interactive "--preserve-env=$preserve_environment" enroot)
	fi
else
	for ((i = 0; i < MAESTRO_CONTAINER_ENVIRONMENT_COUNT; i++)); do
		name_variable="MAESTRO_CONTAINER_ENVIRONMENT_${i}_NAME"
		value_variable="MAESTRO_CONTAINER_ENVIRONMENT_${i}_VALUE"
		start_args+=(--env "${!name_variable}=${!value_variable}")
	done
fi

# Step 10: Reconstruct the executable and its arguments as an opaque argv array.
command_args=()
for ((i = 0; i < MAESTRO_CONTAINER_COMMAND_COUNT; i++)); do
	argument_variable="MAESTRO_CONTAINER_COMMAND_${i}"
	command_args+=("${!argument_variable}")
done

# Step 11: Bound workload execution independently from preparation and cleanup.
set +e
attempt_elapsed=$((SECONDS - attempt_started))
attempt_remaining=$((MAESTRO_CONTAINER_ATTEMPT_TIMEOUT_SECONDS - attempt_elapsed))
start_kill_after=10
if ((attempt_remaining <= start_kill_after)); then
	emit_status start timeout 124
	exit 0
fi
start_timeout="$MAESTRO_CONTAINER_TIMEOUT_SECONDS"
start_execution_remaining=$((attempt_remaining - start_kill_after))
if ((start_timeout > start_execution_remaining)); then
	start_timeout=$start_execution_remaining
fi
timeout --signal=TERM --kill-after="${start_kill_after}s" \
	"${start_timeout}s" \
	"${enroot_start[@]}" "${start_args[@]}" "$container_name" "${command_args[@]}" \
	</dev/null \
	>>"$log_directory/container.stdout.log" \
	2>>"$log_directory/container.stderr.log"
start_exit=$?
set -e

# Step 12: Normalize process exits into the protocol consumed by the workflow.
if ((start_exit == 124)); then
	emit_status start timeout "$start_exit"
elif ((start_exit == 0)); then
	emit_status complete ok 0
else
	emit_status start failed "$start_exit"
fi
exit 0
