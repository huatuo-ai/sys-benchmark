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

benchmark_bin=$(command -v "${BENCHMARK_BIN:-sys-benchmark}")
: "${HUATUO_DIR:?Set HUATUO_DIR to the test build}"
: "${BENCHMARK_WORK_DIR:?Set BENCHMARK_WORK_DIR to the work disk}"
fault_tmp=$(mktemp -d)
printf '验收目录 %s\n' "${fault_tmp}"
cd "${fault_tmp}"
jq -n --arg h "${HUATUO_DIR}" --arg w "${BENCHMARK_WORK_DIR}" --arg out "${fault_tmp}" '{
  environment:{evaluated_tool_dir:$h,work_dir:$out},defaults:{rounds:3,duration:"4s",warmup:"0s"},
  scenarios:[{name:"iotracing",args:[("--directory="+$w+"/{fio_dir}"),"--rw=randread","--ioengine=libaio","--direct=1","--bs=4k","--iodepth=256"]}]
}' >bench.yaml
"${benchmark_bin}" run iotracing
if "${benchmark_bin}" run iotracing; then
	echo 'unexpected second worker' >&2
	exit 1
fi
for fault_dir in "${fault_tmp}"/runs/*; do
	fault_state="${fault_dir}/status.json"
	fault_deadline=$((SECONDS + 600))
	while ! jq -e '.round==2 and .group=="candidate" and .phase=="fio measurement"' "${fault_state}" >/dev/null; do
		((SECONDS < fault_deadline))
		jq -e '.state=="running"' "${fault_state}" >/dev/null
		sleep 0.2
	done
	fault_worker=$(jq -r .pid "${fault_state}")
	# Only signal the iotracing executable owned by this particular worker.
	fault_pid=$(pgrep -P "${fault_worker}" -x iotracing)
	[[ $(readlink "/proc/${fault_pid}/exe") == "$(realpath "${HUATUO_DIR}/bin/iotracing")" ]]
	kill -KILL "${fault_pid}"
	while jq -e '.state=="running"' "${fault_state}" >/dev/null; do
		((SECONDS < fault_deadline))
		sleep 1
	done
	jq -e '.state=="failed" and .round==2 and .valid_pairs==1 and .group=="candidate"' "${fault_state}" >/dev/null
	jq -e '.samples[-1].error | length>0' "${fault_dir}/result.json" >/dev/null
	[[ ! -e $(jq -r .resources.private_root "${fault_dir}/manifest.json") ]]
done
