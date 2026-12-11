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

GO ?= go

.PHONY: build test vet test-report check clean

build:
	$(GO) build -o huatuo-benchmark ./cmd/huatuo-benchmark

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

test-report: build
	BENCHMARK_BIN="$(CURDIR)/huatuo-benchmark" bash integration/test_report.sh

check: vet test test-report

clean:
	$(RM) ./huatuo-benchmark
