// Copyright 2026 The HuaTuo Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package config

// ToolKind identifies an actual executable or service, independently of its name.
type ToolKind string

const (
	ToolUnknown       ToolKind = ""
	ToolFio           ToolKind = "fio"
	ToolSchbench      ToolKind = "schbench"
	ToolMemtier       ToolKind = "memtier_benchmark"
	ToolRedis         ToolKind = "redis"
	ToolElasticsearch ToolKind = "elasticsearch"
	ToolEtcd          ToolKind = "etcd"
	ToolFlink         ToolKind = "flink"
	ToolRay           ToolKind = "ray"
	ToolNATS          ToolKind = "nats"
	ToolBenchmark     ToolKind = "sys-benchmark"
	ToolProfiler      ToolKind = "profiler"
	ToolIOTracing     ToolKind = "iotracing"
	ToolBamai         ToolKind = "huatuo-bamai"
	ToolCurl          ToolKind = "curl"
)

// ToolIdentity freezes the evidence used to select a program adapter.
type ToolIdentity struct {
	Kind           ToolKind `json:"kind"`
	Source         string   `json:"source"`
	Operation      string   `json:"operation,omitempty"`
	Format         string   `json:"format,omitempty"`
	Version        string   `json:"version,omitempty"`
	ImageID        string   `json:"image_id,omitempty"`
	AdapterVersion int      `json:"adapter_version"`
	Entrypoint     []string `json:"entrypoint,omitempty"`
	Command        []string `json:"command,omitempty"`
}

// Method describes the required measurement lifecycle, never a user-facing name.
type Method string

const (
	MethodUnknown     Method = ""
	MethodFio         Method = "fio"
	MethodApplication Method = "application"
	MethodScrape      Method = "periodic_scrape"
)
