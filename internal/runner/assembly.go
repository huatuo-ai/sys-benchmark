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

package runner

import (
	"context"
	"fmt"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
	"github.com/huatuo-ai/sys-benchmark/internal/tool"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/elasticsearch"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/etcd"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/flink"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/nats"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/ray"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/redis"
)

// business is consumed by the paired experiment, with six real implementations.
// Prepare returns the complete fixed business process set before warmup/attach.
type business interface {
	Prepare(context.Context) ([]host.Process, error)
	RunPhase(context.Context, string, time.Duration) (measurement.Reading, error)
	Close(context.Context) error
}

type definition struct {
	language string
	symbols  []string
	servers  []string
	kind     string
}

var definitions = map[string]definition{
	"redis": {
		language: "c",
		symbols:  []string{"redis", "processCommand", "processInputBuffer", "aeProcessEvents"},
	},
	"elasticsearch": {
		language: "java",
		kind:     "elasticsearch",
		servers:  []string{"elasticsearch"},
		symbols:  []string{"org.elasticsearch", "org/elasticsearch", "org.apache.lucene", "org/apache/lucene"},
	},
	"etcd": {
		language: "go",
		kind:     "etcd",
		servers:  []string{"etcd"},
		symbols:  []string{"go.etcd.io/etcd", "etcdserver", "mvcc"},
	},
	"flink": {
		language: "java",
		kind:     "flink",
		servers:  []string{"jobmanager", "taskmanager"},
		symbols:  []string{"org.apache.flink", "org/apache/flink", "StreamTask", "GroupAgg"},
	},
	"ray": {
		language: "python",
		kind:     "ray",
		servers:  []string{"ray"},
		symbols:  []string{"compute", "arithmetic.py"},
	},
	"nats": {
		language: "go",
		kind:     "nats",
		servers:  []string{"nats"},
		symbols:  []string{"nats-server", "processMsg", "processInbound", "readLoop"},
	},
}

func openBusiness(rec *measurement.Archive, sample *measurement.Sample, variables map[string]string, raw string, engineEvaluation *tool.Load) (business, error) {
	d, ok := definitions[rec.Manifest.Plan.Business]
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
			Executor:    engineEvaluation.Executor,
		}, nil
	case "elasticsearch":
		return &elasticsearch.Evaluation{Load: engineEvaluation}, nil
	case "etcd":
		return &etcd.Evaluation{Load: engineEvaluation}, nil
	case "flink":
		return &flink.Evaluation{Load: engineEvaluation}, nil
	case "ray":
		return &ray.Evaluation{Load: engineEvaluation}, nil
	case "nats":
		return &nats.Evaluation{Load: engineEvaluation}, nil
	}
	return nil, fmt.Errorf("missing CPU workload factory")
}
