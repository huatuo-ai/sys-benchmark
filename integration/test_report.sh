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

# Replay an archived result on a machine without the benchmark workload.
repo_dir=$(cd "$(dirname "$0")/.." && pwd)
benchmark_bin=$(command -v "${BENCHMARK_BIN:-sys-benchmark}")
report_tmp=$(mktemp -d)
trap 'rm -rf -- "${report_tmp}"' EXIT
cd "${report_tmp}"
mkdir -p runs/fixture
printf 'environment: {results_dir: runs}\n' >bench.yaml
jq -n '{
  id:"fixture",schema_version:4,started:"2026-01-01T00:00:00Z",
  hardware:{"内存":"MemTotal: 1048576 kB","网卡":"eth0 | test；eth1 test"},
  description:{version:1,layout:"fio",title:"fio I/O performance",baseline:"Baseline",candidate:"With observation",
    definitions:[{key:{program:"fio",id:"bandwidth",series:"read"},raw_name:"read MiB/s",selector:"throughput",label:"Throughput",unit:"MiB/s",meaning:"completed I/O bandwidth",direction:"higher"}],
    dimensions:[{key:"mode",program:"fio",option:"--rw",label:"Mode",kind:"category"}],
    charts:{charts:[]}},
  plan:{name:"fio-observation",method:"fio",tools:{fio:{kind:"fio",adapter_version:1}},
    rounds:1,order:"swap_each_round",duration_ns:1000000000,
    cases:[{mode:"read",block:"4k",depth:1,jobs:1}]}
}' >runs/fixture/manifest.json
jq '(.jobs[0].read.bw_bytes / 1048576) as $base | {
  schema_version:4,id:"fixture",valid_pairs:1,cleanup:"已清理",error:"采集失败\r\n设备离线",
  differences:[{case:1,round:1,metric:{program:"fio",id:"bandwidth",series:"read"},baseline:$base,candidate:($base*0.9),delta:(-0.1*$base),percent:-10}]
}' "${repo_dir}/integration/testdata/test_fio.json" >runs/fixture/result.json
"${benchmark_bin}" status --impact-report fixture >report.md
grep -Fxq '| 项目 | 配置 |' report.md
grep -Fxq '| 内存 | 1.0 GiB |' report.md
grep -Fxq '| 网卡 | eth0 \| test<br>eth1 test |' report.md
grep -Fxq '失败原因　采集失败；设备离线' report.md
grep -Fq '| 1/1 | MiB/s |' report.md
if grep -Eq '有效配对 [0-9]+/|清理状态|完成组合' report.md; then
	exit 1
fi
grep -Fq -- '-10.00%' report.md

# Freeze an explicit round view, publish partial measurements, and replay it
# after moving the archive. The missing second round must stay a gap.
jq '.plan.rounds = 3' runs/fixture/manifest.json >manifest.json
mv manifest.json runs/fixture/manifest.json
jq '.valid_pairs = 2 | .differences += [(.differences[0] | .round = 3)]' runs/fixture/result.json >result.json
mv result.json runs/fixture/result.json
cat >runs/fixture/charts.yaml <<'YAML'
explicit: true
charts:
  - x: round
    metrics: [throughput]
YAML
"${benchmark_bin}" status --impact-report fixture --output runs/fixture
cp -R runs/fixture runs/copy
"${benchmark_bin}" status --impact-report copy >replay.md
cmp runs/copy/report.md replay.md
image=$(sed -nE 's/^!.*\((charts\/[a-f0-9]+\.svg)\)$/\1/p' replay.md)
[[ -n ${image} && -f runs/copy/${image} ]]
grep -Fq 'No valid pair for this round' "runs/copy/${image}"

# Export another selection independently of the archived snapshot.
printf 'charts: []\n' >tables.yaml
"${benchmark_bin}" status --impact-report fixture --output tables --charts tables.yaml
grep -Fq '(../runs/fixture/manifest.json)' tables/report.md
if grep -Fq '.svg)' tables/report.md; then
	exit 1
fi
"${benchmark_bin}" status --impact-report fixture --output export
cp export/report.md previous.md
snapshots=(export/charts/*.yaml)
# Changing the filter creates a new configuration asset. Block its publication.
printf 'charts: [{x: round, metrics: [throughput], filter: {mode: read}}]\n' >read.yaml
"${benchmark_bin}" status --impact-report fixture --charts read.yaml --output alternate
alternate_snapshots=(alternate/charts/*.yaml)
next_snapshot=${alternate_snapshots[0]#alternate/}
mkdir "export/${next_snapshot}"
if "${benchmark_bin}" status --impact-report fixture --charts read.yaml --output export 2>publish-error.log; then
	exit 1
fi
grep -Fq "${next_snapshot}" publish-error.log
cmp previous.md export/report.md
[[ -f ${snapshots[0]} ]]
cmp "export/${image}" "runs/fixture/${image}"
cmp runs/fixture/report.md runs/copy/report.md
