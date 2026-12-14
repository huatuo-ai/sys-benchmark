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

source "$(dirname "$0")/lib.sh"
benchmark_bin=$(command -v "${BENCHMARK_BIN:-sys-benchmark}")
: "${HUATUO_DIR:?Set HUATUO_DIR to the Huatuo build directory}"
: "${BENCHMARK_REDIS_ADDRESS:?Set BENCHMARK_REDIS_ADDRESS to a dedicated test Redis host:port}"
metrics_tmp=$(mktemp -d)
printf '验收目录 %s\n' "${metrics_tmp}"
cd "${metrics_tmp}"
jq -n --arg h "${HUATUO_DIR}" --arg w "${metrics_tmp}" --arg redis "${BENCHMARK_REDIS_ADDRESS}" '{
  environment:{evaluated_tool_dir:$h,work_dir:$w,results_dir:($w+"/runs"),redis_address:$redis},
  scenarios:[{name:"metrics.scrape",rounds:1,warmup:"1s",duration:"20s",scrape_interval:"10s"}]
}' >bench.yaml
"${benchmark_bin}" run metrics.scrape
for metrics_dir in "${metrics_tmp}"/runs/*; do
	benchmark_wait_for_report "${metrics_dir}" 600
	jq -e '.valid_pairs==1 and (.samples | length)==2' "${metrics_dir}/result.json" >/dev/null
	jq -e '.scrapes | length == 0' "${metrics_dir}/raw/001-baseline/observation.json" >/dev/null
	jq -e '(.scrapes | length)>0' "${metrics_dir}/raw/001-candidate/observation.json" >/dev/null
done
