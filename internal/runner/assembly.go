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
	"github.com/huatuo-ai/sys-benchmark/internal/tool/schbench"
)

// Prepare returns any persistent server processes before warmup and attachment.
type business interface {
	Prepare(context.Context) ([]host.Process, error)
	RunPhase(context.Context, string, time.Duration) (measurement.Reading, error)
	Close(context.Context) error
}

type definition struct {
	language string
	symbols  []string
	servers  []string
}

var definitions = map[string]definition{
	"redis": {
		language: "c",
		symbols:  []string{"redis", "processCommand", "processInputBuffer", "aeProcessEvents"},
	},
	"schbench": {},
	"elasticsearch": {
		language: "java",
		servers:  []string{"elasticsearch"},
		symbols:  []string{"org.elasticsearch", "org/elasticsearch", "org.apache.lucene", "org/apache/lucene"},
	},
	"etcd": {
		language: "go",
		servers:  []string{"etcd"},
		symbols:  []string{"go.etcd.io/etcd", "etcdserver", "mvcc"},
	},
	"flink": {
		language: "java",
		servers:  []string{"jobmanager", "taskmanager"},
		symbols:  []string{"org.apache.flink", "org/apache/flink", "StreamTask", "GroupAgg"},
	},
	"ray": {
		language: "python",
		servers:  []string{"ray"},
		symbols:  []string{"compute", "arithmetic.py"},
	},
	"nats": {
		language: "go",
		servers:  []string{"nats"},
		symbols:  []string{"nats-server", "processMsg", "processInbound", "readLoop"},
	},
}

func openBusiness(rec *measurement.Archive, sample *measurement.Sample, variables map[string]string, raw string, engineEvaluation *tool.Load) (business, error) {
	switch rec.Manifest.Plan.Business {
	case "schbench":
		return &schbench.Evaluation{Services: engineEvaluation.Services}, nil
	case "redis":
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
	return nil, fmt.Errorf("unknown CPU workload %q", rec.Manifest.Plan.Business)
}
