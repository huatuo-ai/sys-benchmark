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
	"fmt"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/tool"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/fio"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/memtier"
)

// Resolve selects a configuration entry, then derives adapters from its programs.
func Resolve(cfg config.Config, name string) (config.Plan, error) {
	if cfg.Benchmarks == nil {
		var defaults config.Plan
		switch name {
		case "iotracing":
			defaults = fio.Defaults()
		case "metrics.scrape":
			defaults = memtier.ScrapeDefaults()
		default:
			return config.Plan{}, fmt.Errorf("legacy benchmark %q has no adapter", name)
		}
		resolved, err := cfg.Resolve(defaults)
		if err != nil {
			return resolved, err
		}
		if err = bindPrograms(&resolved); err != nil {
			return resolved, err
		}
		err = validatePlan(resolved)
		return resolved, err
	}
	var programs []config.Program
	for _, entry := range cfg.Benchmarks {
		if entry.Name == name {
			programs = entry.Programs
			break
		}
	}
	if programs == nil {
		return config.Plan{}, fmt.Errorf("benchmark %q is not configured", name)
	}
	defaults := config.Plan{
		Name:     name,
		Revision: 3,
		Rounds:   10,
		Order:    "swap_each_round",
		Warmup:   10 * time.Second,
		Duration: 60 * time.Second,
		Programs: programs,
	}
	if err := bindPrograms(&defaults); err != nil {
		return defaults, err
	}
	switch defaults.Method {
	case config.MethodFio:
		defaults = fio.Defaults()
		defaults.Name = name
		defaults.Programs = programs
	case config.MethodScrape:
		defaults = memtier.ScrapeDefaults()
		defaults.Name = name
		defaults.Programs = programs
	}
	if err := bindPrograms(&defaults); err != nil {
		return defaults, err
	}
	resolved, err := cfg.Resolve(defaults)
	if err != nil {
		return resolved, err
	}
	if err = bindPrograms(&resolved); err != nil {
		return resolved, err
	}
	err = validatePlan(resolved)
	return resolved, err
}

func bindPrograms(plan *config.Plan) error {
	plan.Tools = make(map[string]config.ToolIdentity)
	plan.Services = make(map[string]string)
	var client config.ToolIdentity
	var clients, factors int
	var hasBamai, hasScrape bool
	for _, program := range plan.Programs {
		identity, err := tool.Identify(program)
		if err != nil {
			return err
		}
		plan.Tools[program.Name] = identity
		switch program.Load {
		case config.LoadGenerator:
			client = identity
			clients++
		case config.LoadFactor:
			factors++
			switch identity.Kind {
			case config.ToolCurl:
				hasScrape = true
			case config.ToolProfiler, config.ToolBamai, config.ToolIOTracing:
			default:
				return fmt.Errorf("program %s: unsupported factor %s", program.Name, identity.Kind)
			}
		case config.LoadServer:
			if identity.Kind == config.ToolBamai {
				hasBamai = true
				continue
			}
			role := string(identity.Kind)
			if identity.Kind == config.ToolFlink {
				switch program.Command {
				case "jobmanager", "taskmanager":
					role = program.Command
				default:
					return fmt.Errorf("flink server %s requires jobmanager or taskmanager command", program.Name)
				}
			}
			switch identity.Kind {
			case config.ToolRedis, config.ToolElasticsearch, config.ToolEtcd, config.ToolFlink, config.ToolRay, config.ToolNATS:
			default:
				return fmt.Errorf("program %s: unsupported service %s", program.Name, identity.Kind)
			}
			if previous, exists := plan.Services[role]; exists {
				return fmt.Errorf("ambiguous %s services %s and %s", role, previous, program.Name)
			}
			plan.Services[role] = program.Name
		}
	}
	if clients != 1 || factors == 0 {
		return fmt.Errorf("benchmark %s requires one loadgen and at least one factor", plan.Name)
	}
	switch client.Kind {
	case config.ToolSchbench:
		plan.Method = config.MethodApplication
		plan.Business = "schbench"
	case config.ToolFio:
		plan.Method = config.MethodFio
		plan.Business = ""
	case config.ToolMemtier:
		plan.Method = config.MethodApplication
		plan.Business = "redis"
		if hasBamai && hasScrape {
			plan.Method = config.MethodScrape
		}
		if plan.Method == config.MethodApplication && plan.Services["redis"] == "" {
			return fmt.Errorf("memtier requires a Redis service or the supported external Redis scrape experiment")
		}
	case config.ToolBenchmark:
		plan.Method = config.MethodApplication
		plan.Business = client.Operation
	default:
		return fmt.Errorf("unsupported loadgen %s", client.Kind)
	}
	return nil
}

// validatePlan verifies the bound capabilities before allocating runtime resources.
func validatePlan(plan config.Plan) error {
	for _, program := range plan.Programs {
		identity, exists := plan.Tools[program.Name]
		if !exists || identity.Kind == config.ToolUnknown || identity.AdapterVersion != 1 {
			return fmt.Errorf("program %s has an unsupported frozen adapter", program.Name)
		}
	}

	switch plan.Method {
	case config.MethodFio:
		if err := validateFio(plan); err != nil {
			return err
		}
		factors := 0
		for _, program := range plan.Programs {
			if program.Load == config.LoadGenerator && (program.Tool == "docker" || plan.Tools[program.Name].Kind != config.ToolFio) {
				return fmt.Errorf("fio requires a native fio loadgen")
			}
			if program.Load == config.LoadFactor {
				factors++
				if plan.Tools[program.Name].Kind != config.ToolIOTracing {
					return fmt.Errorf("fio requires an iotracing factor")
				}
			}
		}
		if factors != 1 {
			return fmt.Errorf("fio requires exactly one iotracing factor")
		}
		return nil
	case config.MethodApplication:
		return validateProfiling(plan)
	case config.MethodScrape:
		return validateScrape(plan)
	default:
		return fmt.Errorf("unsupported frozen measurement method %q", plan.Method)
	}
}
