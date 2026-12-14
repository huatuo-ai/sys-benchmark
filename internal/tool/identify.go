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

package tool

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
)

func executableKind(command string) config.ToolKind {
	switch filepath.Base(command) {
	case "fio":
		return config.ToolFio
	case "schbench":
		return config.ToolSchbench
	case "memtier_benchmark":
		return config.ToolMemtier
	case "redis-server":
		return config.ToolRedis
	case "elasticsearch":
		return config.ToolElasticsearch
	case "etcd":
		return config.ToolEtcd
	case "nats-server":
		return config.ToolNATS
	case "profiler":
		return config.ToolProfiler
	case "iotracing":
		return config.ToolIOTracing
	case "huatuo-bamai":
		return config.ToolBamai
	case "curl":
		return config.ToolCurl
	case "sys-benchmark", "{benchmark_bin}":
		return config.ToolBenchmark
	}
	return config.ToolUnknown
}

func imageKind(reference string) config.ToolKind {
	repository, _, _ := strings.Cut(reference, "@")
	if colon := strings.LastIndex(repository, ":"); colon > strings.LastIndex(repository, "/") {
		repository = repository[:colon]
	}
	repository = strings.TrimPrefix(repository, "docker.io/")
	repository = strings.TrimPrefix(repository, "index.docker.io/")
	repository = strings.TrimPrefix(repository, "library/")
	switch repository {
	case "redis":
		return config.ToolRedis
	case "redislabs/memtier_benchmark", "redis/memtier_benchmark":
		return config.ToolMemtier
	case "docker.elastic.co/elasticsearch/elasticsearch":
		return config.ToolElasticsearch
	case "registry.k8s.io/etcd":
		return config.ToolEtcd
	case "flink":
		return config.ToolFlink
	case "rayproject/ray":
		return config.ToolRay
	case "nats":
		return config.ToolNATS
	}
	return config.ToolUnknown
}

// Identify resolves command evidence before image evidence; names are only hints.
// Strong contradictory evidence is rejected before any workload is started.
func Identify(program config.Program) (config.ToolIdentity, error) {
	identity := config.ToolIdentity{AdapterVersion: 1}
	command := program.Tool
	if program.Tool == "docker" {
		command = program.Command
	}
	identity.Kind = executableKind(command)
	if identity.Kind != config.ToolUnknown {
		identity.Source = "command:" + command
	}
	if program.Tool == "docker" {
		image := imageKind(program.Image)
		if image != config.ToolUnknown && identity.Kind != config.ToolUnknown && image != identity.Kind {
			return identity, fmt.Errorf("program %s: command %s conflicts with image %s", program.Name, command, program.Image)
		}
		if identity.Kind == config.ToolUnknown && image != config.ToolUnknown {
			identity.Kind = image
			identity.Source = "image:" + program.Image
		}
	}
	if identity.Kind == config.ToolUnknown {
		hints := map[string]config.ToolKind{
			"fio": config.ToolFio, "memtier": config.ToolMemtier,
			"redis": config.ToolRedis, "profiler": config.ToolProfiler,
			"iotracing": config.ToolIOTracing, "bamai": config.ToolBamai,
		}
		if hint, found := hints[program.Name]; found {
			identity.Kind = hint
			identity.Source = "name:" + program.Name
		}
	}
	if identity.Kind == config.ToolUnknown {
		return identity, fmt.Errorf("program %s: unsupported command %q and image %q", program.Name, command, program.Image)
	}
	switch identity.Kind {
	case config.ToolFio:
		identity.Format = "fio-json"
	case config.ToolSchbench:
		identity.Format = "schbench-json+stderr"
	case config.ToolMemtier:
		identity.Format = "memtier-json"
	case config.ToolBenchmark:
		if len(program.Args) < 2 || program.Args[0] != "load" {
			return identity, fmt.Errorf("program %s requires a supported load subcommand", program.Name)
		}
		switch program.Args[1] {
		case "elasticsearch", "etcd", "flink", "ray", "nats":
		default:
			return identity, fmt.Errorf("program %s: unsupported load %q", program.Name, program.Args[1])
		}
		identity.Operation = program.Args[1]
		identity.Format = "benchmark-json"
	}
	return identity, nil
}

// VerifyImage checks the actual entrypoint protocol without interpreting arbitrary
// shell scripts. The expected adapter is already frozen by compilation.
func VerifyImage(program config.Program, expected config.ToolIdentity, entrypoint, command []string) error {
	args := command
	if program.Command != "" {
		args = append([]string{program.Command}, program.Args...)
	} else if len(program.Args) > 0 {
		args = program.Args
	}
	entry := append([]string(nil), entrypoint...)
	// Official Elasticsearch images wrap their entrypoint with tini.
	if len(entry) >= 2 && filepath.Base(entry[0]) == "tini" {
		entry = entry[1:]
		if len(entry) > 0 && entry[0] == "--" {
			entry = entry[1:]
		}
	}
	if len(entry) > 0 {
		kind := executableKind(entry[0])
		if kind != config.ToolUnknown {
			if kind != expected.Kind {
				return fmt.Errorf("program %s: actual image entrypoint %s conflicts with %s", program.Name, entry[0], expected.Kind)
			}
			if program.Command != "" && executableKind(program.Command) == kind {
				return fmt.Errorf("program %s: command duplicates executable image entrypoint", program.Name)
			}
			return nil
		}
		if len(entry) != 1 || filepath.Base(entry[0]) != "docker-entrypoint.sh" || imageKind(program.Image) != expected.Kind {
			return fmt.Errorf("program %s: unsupported image entrypoint %v", program.Name, entrypoint)
		}
		switch expected.Kind {
		case config.ToolRedis:
			if len(args) > 0 && strings.HasPrefix(args[0], "-") {
				return nil
			}
		case config.ToolFlink:
			if len(args) > 0 && (args[0] == "jobmanager" || args[0] == "taskmanager") {
				return nil
			}
		case config.ToolElasticsearch:
			if len(args) > 0 && args[0] == "eswrapper" {
				return nil
			}
			if program.Command == "bash" && len(args) == 3 && args[1] == "-ec" && elasticsearchStartup.MatchString(args[2]) {
				return nil
			}
		case config.ToolNATS:
			if len(args) > 0 && strings.HasPrefix(args[0], "-") {
				return nil
			}
		}
	}
	if len(args) == 0 {
		return fmt.Errorf("program %s: image has no recognized executable", program.Name)
	}
	actual := executableKind(args[0])
	if actual == expected.Kind {
		return nil
	}
	if expected.Kind == config.ToolRay && (filepath.Base(args[0]) == "python" || filepath.Base(args[0]) == "python3") && len(args) > 1 && args[1] == "/work/arithmetic.py" {
		return nil
	}
	return fmt.Errorf("program %s: unsupported image invocation %q for %s", program.Name, args[0], expected.Kind)
}

var elasticsearchStartup = regexp.MustCompile(`^export ES_JAVA_OPTS='-Xms[0-9]+[mgMG] -Xmx[0-9]+[mgMG]'; exec /usr/local/bin/docker-entrypoint.sh elasticsearch(?: -E[A-Za-z0-9_.]+=[A-Za-z0-9_.-]+)*$`)
