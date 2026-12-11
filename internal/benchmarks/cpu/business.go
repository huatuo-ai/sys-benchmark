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

package cpu

import (
	"context"
	"fmt"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
	"github.com/huatuo-ai/sys-benchmark/workloads/elasticsearch"
	"github.com/huatuo-ai/sys-benchmark/workloads/etcd"
	"github.com/huatuo-ai/sys-benchmark/workloads/execution"
	"github.com/huatuo-ai/sys-benchmark/workloads/flink"
	"github.com/huatuo-ai/sys-benchmark/workloads/nats"
	"github.com/huatuo-ai/sys-benchmark/workloads/ray"
	"github.com/huatuo-ai/sys-benchmark/workloads/redis"
)

// business is consumed by the paired experiment, with six real implementations.
// Prepare returns the complete fixed business process set before warmup/attach.
type business interface {
	Prepare(context.Context) ([]host.Process, error)
	Warmup(context.Context) error
	Measure(context.Context) (result.Measurement, error)
	Close(context.Context) error
}

type definition struct {
	language string
	symbols  []string
	servers  []string
	kind     string
}

var definitions = map[string]definition{
	"cpu.profiler": {
		language: "c",
		symbols:  []string{"redis", "processCommand", "processInputBuffer", "aeProcessEvents"},
	},
	"cpu.scheduler": {},
	"cpu.profiler.elasticsearch": {
		language: "java",
		kind:     "elasticsearch",
		servers:  []string{"elasticsearch"},
		symbols:  []string{"org.elasticsearch", "org/elasticsearch", "org.apache.lucene", "org/apache/lucene"},
	},
	"cpu.profiler.etcd": {
		language: "go",
		kind:     "etcd",
		servers:  []string{"etcd"},
		symbols:  []string{"go.etcd.io/etcd", "etcdserver", "mvcc"},
	},
	"cpu.profiler.flink": {
		language: "java",
		kind:     "flink",
		servers:  []string{"jobmanager", "taskmanager"},
		symbols:  []string{"org.apache.flink", "org/apache/flink", "StreamTask", "GroupAgg"},
	},
	"cpu.profiler.ray": {
		language: "python",
		kind:     "ray",
		servers:  []string{"ray"},
		symbols:  []string{"compute", "arithmetic.py"},
	},
	"cpu.profiler.nats": {
		language: "go",
		kind:     "nats",
		servers:  []string{"nats"},
		symbols:  []string{"nats-server", "processMsg", "processInbound", "readLoop"},
	},
}

// Plans registers concrete benchmark names; image names never select a parser.
func Plans() []config.Plan {
	var plans []config.Plan
	for _, name := range []string{"cpu.profiler", "cpu.scheduler", "cpu.profiler.elasticsearch", "cpu.profiler.etcd", "cpu.profiler.flink", "cpu.profiler.ray", "cpu.profiler.nats"} {
		plans = append(plans, config.Plan{
			Name:     name,
			Revision: 2,
			Rounds:   10,
			Order:    "swap_each_round",
			Warmup:   10 * time.Second,
			Duration: 60 * time.Second,
		})
	}
	return plans
}

func openBusiness(rec *result.Recorder, sample *result.Sample, variables map[string]string, raw string, engineEvaluation *execution.Evaluation) (business, error) {
	d, ok := definitions[rec.Manifest.Plan.Name]
	if !ok {
		return nil, fmt.Errorf("unknown CPU benchmark %s", rec.Manifest.Plan.Name)
	}
	switch d.kind {
	case "":
		return &redis.Evaluation{
			Archive:     rec,
			Combination: engineEvaluation.Combination,
			Sample:      sample,
			Variables:   variables,
			Raw:         raw,
			Engine:      engineEvaluation.Engine,
		}, nil
	case "elasticsearch":
		return &elasticsearch.Evaluation{Evaluation: engineEvaluation}, nil
	case "etcd":
		return &etcd.Evaluation{Evaluation: engineEvaluation}, nil
	case "flink":
		return &flink.Evaluation{Evaluation: engineEvaluation}, nil
	case "ray":
		return &ray.Evaluation{Evaluation: engineEvaluation}, nil
	case "nats":
		return &nats.Evaluation{Evaluation: engineEvaluation}, nil
	}
	return nil, fmt.Errorf("missing CPU workload factory")
}
