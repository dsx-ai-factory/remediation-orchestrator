# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

set -euo pipefail

decode_into() {
	local variable_name="$1"
	local encoded_value="$2"
	IFS= read -r -d '' "$variable_name" < <(
		printf '%s' "$encoded_value" | base64 -d
		printf '\0'
	)
}

decode_into source_file "$MAESTRO_SOURCE_FILE_B64"
decode_into required_content "$MAESTRO_REQUIRED_CONTENT_B64"
decode_into upload_url "$MAESTRO_UPLOAD_URL_B64"
decode_into upload_method "$MAESTRO_UPLOAD_METHOD_B64"

if [[ ! -f "$source_file" || -L "$source_file" ]]; then
	exit 2
fi

file_size="$(stat --format='%s' -- "$source_file")"
if ((file_size <= 0 || file_size > MAESTRO_MAX_SIZE_BYTES)); then
	exit 3
fi

gzip -t -- "$source_file"
if [[ -n "$required_content" ]] && ! (
	# gzip integrity was checked above. Disable pipefail here so grep finding an
	# early match does not turn gzip's expected SIGPIPE into a false failure.
	set +o pipefail
	gzip -cd -- "$source_file" | grep --fixed-strings -- "$required_content" >/dev/null
); then
	exit 4
fi

sha256="$(sha256sum -- "$source_file" | awk '{print $1}')"
curl_args=(--fail --silent --show-error --output /dev/null --write-out '%{http_code}' --request "$upload_method" --upload-file "$source_file")
for ((i = 0; i < MAESTRO_UPLOAD_HEADER_COUNT; i++)); do
	header_name_variable="MAESTRO_UPLOAD_HEADER_${i}_NAME_B64"
	header_value_variable="MAESTRO_UPLOAD_HEADER_${i}_VALUE_B64"
	decode_into header_name "${!header_name_variable}"
	decode_into header_value "${!header_value_variable}"
	curl_args+=(--header "${header_name}: ${header_value}")
done

for attempt in 0 1 2 3; do
	upload_status=""
	if upload_status="$(curl "${curl_args[@]}" "$upload_url")"; then
		printf '%s\t%s\n' "$sha256" "$file_size"
		exit 0
	else
		curl_exit=$?
	fi
	# A previous create-only attempt can commit even when its response is lost.
	# Let the caller verify the existing object's exact size and digest.
	if [[ "$upload_status" == "412" ]]; then
		printf '%s\t%s\n' "$sha256" "$file_size"
		exit 0
	fi
	if ((attempt == 3)); then
		break
	fi
	case "$curl_exit" in
	7 | 18 | 28 | 52 | 55 | 56)
		sleep 1
		;;
	*)
		break
		;;
	esac
done
exit 5
