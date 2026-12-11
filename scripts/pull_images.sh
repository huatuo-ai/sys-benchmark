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

for image in \
	redis:7.2.5 \
	redislabs/memtier_benchmark:2.6.2 \
	docker.elastic.co/elasticsearch/elasticsearch:8.15.5 \
	registry.k8s.io/etcd:3.5.24-0 \
	flink:1.20.1-scala_2.12-java17 \
	rayproject/ray:2.40.0-py311-cpu \
	nats:2.10.24-alpine
do
	docker pull -- "$image"
done
