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

# Run on a dedicated Linux host with the built Huatuo artifacts.
benchmark_bin=$(command -v "${BENCHMARK_BIN:-sys-benchmark}")
: "${HUATUO_DIR:?Set HUATUO_DIR to the build containing bin/iotracing and bpf/iotracing.o}"
: "${BENCHMARK_WORK_DIR:?Set BENCHMARK_WORK_DIR to a dedicated work disk}"
storage_tmp=$(mktemp -d)
printf '验收目录 %s\n' "${storage_tmp}"
source "$(dirname "$0")/lib.sh"
cd "${storage_tmp}"
jq -n --arg h "${HUATUO_DIR}" --arg w "${BENCHMARK_WORK_DIR}" --arg out "${storage_tmp}" --arg mode "${BENCHMARK_STORAGE_MODE:-}" '{
  environment:{evaluated_tool_dir:$h, work_dir:$out},
  defaults:{rounds:2, warmup:"0s", duration:"2s",order:"swap_each_round"},
  scenarios:[{name:"iotracing",args:["--ioengine=libaio","--direct=1",("--directory="+$w+"/{fio_dir}")],matrix:{"--rw":["randread","write"],"--iodepth":[16],"--bs":["4k","16k"],"--numjobs":[1]}}]
} | if $mode == "" then . else .scenarios[0].storage_mode = $mode end' >bench.yaml
"${benchmark_bin}" run iotracing
for storage_dir in "${storage_tmp}"/runs/*; do
	benchmark_wait_for_report "${storage_dir}" 600
	jq -e '.state == "completed" and .valid_pairs == 8 and .completed_cases == 4' "${storage_dir}/status.json" >/dev/null
	jq -es 'group_by(.case) | length==4 and all(.[];map(.group)==["baseline","candidate","candidate","baseline"])' "${storage_dir}/samples.jsonl" >/dev/null
	jq -es 'all(.[] | select(.group=="candidate"); .evidence | test("inode [1-9][0-9]*$"))' "${storage_dir}/samples.jsonl" >/dev/null
	jq -e --arg mode "${BENCHMARK_STORAGE_MODE:-host_file}" '
	  .plan.storage_mode == $mode and
	  (if $mode == "loop" then .resources["loop direct IO"] == "enabled"
	   else .resources["loop direct IO"] == null and all(.commands[].argv[0]; . != "mount" and . != "losetup" and . != "mkfs.ext4") end)
	' "${storage_dir}/manifest.json" >/dev/null
	storage_root=$(jq -r .resources.private_root "${storage_dir}/manifest.json")
	[[ ! -e ${storage_root} ]]
done
