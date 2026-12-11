#!/usr/bin/env bash
# Copyright 2026 The HuaTuo Authors
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
# http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

set -euo pipefail

readonly IMAGES_SCRIPT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly IMAGES_LOCK_FILE=/tmp/huatuo-benchmark.lock
images_file=${1:-"${IMAGES_SCRIPT_DIR}/../configs/images.lock.yaml"}
if (($# > 1)); then
	printf 'Usage: %s [images.lock.yaml]\n' "$0" >&2
	exit 2
fi
for images_tool in docker yq jq flock stat; do
	command -v "${images_tool}" > /dev/null || {
		printf 'Required command missing: %s\n' "${images_tool}" >&2
		exit 1
	}
done
images_json=$(yq -o=json '.' "${images_file}")
if ! jq -se 'length == 1 and (.[0] | type == "array" and length > 0 and all(.[]; type == "string" and length > 0) and length == (unique | length))' <<< "${images_json}" > /dev/null; then
	printf 'Expected one YAML list of unique complete image references: %s\n' "${images_file}" >&2
	exit 1
fi
mapfile -t images_references < <(jq -r '.[]' <<< "${images_json}")
for images_reference in "${images_references[@]}"; do
	if [[ ! ${images_reference} =~ ^[a-zA-Z0-9._:/@-]+$ || ${images_reference} != */* || ${images_reference##*/} != *:* ]]; then
		printf 'Use a complete repository reference with tag or digest: %s\n' "${images_reference}" >&2
		exit 1
	fi
done
umask 077
if [[ -L ${IMAGES_LOCK_FILE} ]]; then
	printf 'Refusing symlink lock: %s\n' "${IMAGES_LOCK_FILE}" >&2
	exit 1
fi
exec {images_lock_fd}>> "${IMAGES_LOCK_FILE}"
if [[ $(stat -Lc '%u:%a' "/proc/self/fd/${images_lock_fd}") != "${EUID}:600" || ! -f /proc/self/fd/${images_lock_fd} ]]; then
	printf 'Unexpected benchmark lock owner, mode or type\n' >&2
	exit 1
fi
flock -n "${images_lock_fd}" || {
	printf 'A benchmark or image preparation is already running\n' >&2
	exit 1
}
docker info > /dev/null
for images_reference in "${images_references[@]}"; do
	if docker image inspect "${images_reference}" > /dev/null 2>&1; then
		printf 'Cached: %s\n' "${images_reference}" >&2
	else
		printf 'Pulling: %s\n' "${images_reference}" >&2
		docker image pull "${images_reference}"
	fi
done
