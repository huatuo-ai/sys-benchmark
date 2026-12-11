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

# Wait for the detached job and verify that its archived report is reproducible.
benchmark_wait_for_report() {
	local dir=$1 deadline=$((SECONDS + $2))
	while [[ $(jq -r .state "${dir}/status.json") == running ]]; do
		if ((SECONDS >= deadline)); then
			"${benchmark_bin}" status "${dir##*/}"
			return 1
		fi
		sleep 1
	done
	"${benchmark_bin}" status "${dir##*/}"
	jq -e '.state == "completed"' "${dir}/status.json" >/dev/null
	"${benchmark_bin}" status --impact-report "${dir##*/}" >replay.md
	cmp replay.md "${dir}/report.md"
}
