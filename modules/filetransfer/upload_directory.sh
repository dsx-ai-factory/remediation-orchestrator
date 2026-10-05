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

decode_into upload_directory "$MAESTRO_UPLOAD_DIRECTORY_B64"
decode_into upload_prefix "$MAESTRO_UPLOAD_PREFIX_B64"
decode_into upload_url "$MAESTRO_UPLOAD_URL_B64"

if [[ ! -d "$upload_directory" || -L "$upload_directory" ]]; then
	exit 2
fi

curl_args=(--fail --silent --show-error --output /dev/null --write-out '%{http_code}')
for ((i = 0; i < MAESTRO_UPLOAD_FIELD_COUNT; i++)); do
	field_name_variable="MAESTRO_UPLOAD_FIELD_${i}_NAME_B64"
	field_value_variable="MAESTRO_UPLOAD_FIELD_${i}_VALUE_B64"
	decode_into field_name "${!field_name_variable}"
	decode_into field_value "${!field_value_variable}"
	curl_args+=(--form-string "${field_name}=${field_value}")
done

find "$upload_directory" -type f -print0 |
	(
		upload_failed=0
		while IFS= read -r -d '' file; do
			relative_path="${file#"$upload_directory"/}"
			upload_succeeded=0
			for attempt in 0 1 2 3; do
				if http_code="$(curl --disable "${curl_args[@]}" \
					--form-string "key=${upload_prefix}/${relative_path}" \
					--form 'file=@/dev/fd/3;filename=payload' \
					"$upload_url" 3<"$file")"; then
					upload_succeeded=1
					break
				else
					curl_exit=$?
				fi

				if ((attempt == 3)); then
					break
				fi
				case "$curl_exit:$http_code" in
				7:* | 28:* | 22:408 | 22:429 | 22:500 | 22:502 | 22:503 | 22:504)
					sleep 1
					;;
				*)
					break
					;;
				esac
			done
			if ((upload_succeeded == 0)); then
				upload_failed=1
			fi
		done
		exit "$upload_failed"
	)
