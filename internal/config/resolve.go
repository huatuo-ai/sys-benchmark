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

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

func (p *Plan) resolvePrograms() error {
	if p.Legacy {
		if err := p.RestoreLegacyPrograms(); err != nil {
			return err
		}
	}

	if len(p.Programs) == 0 {
		return fmt.Errorf("benchmark %s requires programs", p.Name)
	}
	var err error
	p.Combinations, err = ExpandPrograms(p.Programs)
	if err != nil {
		return fmt.Errorf("benchmark %s: %w", p.Name, err)
	}
	if err = ValidateVariables(p.Programs); err != nil {
		return err
	}
	if p.Method == MethodFio || p.Legacy && p.Name == "iotracing" {
		if !p.Legacy {
			p.Cases = nil
		}
		for _, c := range p.Combinations {
			var loadgen, factors int
			for _, prog := range c.Programs {
				if prog.Load == LoadGenerator {
					loadgen++
				}
				if prog.Load == LoadFactor {
					factors++
					if prog.Image != "" {
						return fmt.Errorf("iotracing factor must run on the host")
					}
				}
				if prog.Load == LoadServer {
					return fmt.Errorf("iotracing does not use server programs")
				}
			}
			if loadgen != 1 || factors != 1 {
				return fmt.Errorf("iotracing requires one loadgen and one factor")
			}
			if !p.Legacy {
				for _, prog := range c.Programs {
					if prog.Load == LoadGenerator {
						ioCase, err := DescribeIO(prog.Args)
						if err != nil {
							return err
						}
						for _, d := range c.Dimensions {
							if d.Program == prog.Name {
								ioCase.Options = append(ioCase.Options, d.Option+"="+d.Value)
							}
						}
						p.Cases = append(p.Cases, ioCase)
					}
				}
			}
		}
	}
	for _, prog := range p.Programs {
		if prog.Tool != "docker" {
			continue
		}
		if p.ImagesFile == "" {
			if !slices.Contains(p.Images, prog.Image) {
				p.Images = append(p.Images, prog.Image)
			}
			continue
		}
		if p.Images == nil {
			p.Images, err = readImages(p.ImagesFile)
			if err != nil {
				return fmt.Errorf("read image list %s: %w", p.ImagesFile, err)
			}
			seen := map[string]bool{}
			for _, image := range p.Images {
				if !imageReferencePattern.MatchString(image) || seen[image] {
					return fmt.Errorf("invalid or duplicate image %q in %s", image, p.ImagesFile)
				}
				seen[image] = true
			}
		}
		if !slices.Contains(p.Images, prog.Image) {
			return fmt.Errorf("image %s is not listed in %s", prog.Image, p.ImagesFile)
		}
	}
	return nil
}

// FioArgs preserves legacy fio configuration while producing a complete argv.
func FioArgs(plan Plan, dir, output, cpu string, round int) []string {
	args := append([]string{"--name=huatuo-benchmark"}, plan.Args...)
	if _, ok := Option(args, "--directory"); !ok {
		args = append(args, "--directory="+dir)
	}
	return append(args, "--size={fio_job_bytes}", "--filename_format=job.$jobnum", "--cpus_allowed_policy=split", "--allow_file_create=0", "--cpus_allowed="+cpu, "--group_reporting", "--randrepeat=1", "--randseed="+strconv.Itoa(round), "--time_based", fmt.Sprintf("--ramp_time=%ds", int64(plan.Warmup/time.Second)), fmt.Sprintf("--runtime=%ds", int64(plan.Duration/time.Second)), "--output-format=json", "--output="+output)
}

// RestoreLegacyPrograms supplies the program definitions implicit in early archives.
func (p *Plan) RestoreLegacyPrograms() error {
	switch p.Name {
	case "iotracing":
		fixed := FioArgs(*p, "{fio_dir}", "{raw_dir}/fio.json", "{program_cpus}", 0)
		for i, arg := range fixed {
			if strings.HasPrefix(arg, "--randseed=") {
				fixed[i] = "--randseed={round}"
			}
		}
		load := Program{
			Name: "fio",
			Load: LoadGenerator,
			Tool: "fio",
			Args: fixed,
		}
		for _, c := range p.Cases {
			var group []Axis
			for _, arg := range c.Options {
				key, value, _ := strings.Cut(arg, "=")
				group = append(group, Axis{
					Option: key,
					Values: []string{value},
				})
			}
			if len(group) > 0 {
				load.Matrix = append(load.Matrix, group)
			}
		}
		p.Programs = []Program{load, {
			Name: "iotracing",
			Load: LoadFactor,
			Tool: "{evaluated_tool_dir}/bin/iotracing",
			Args: []string{"--bpf-path={evaluated_tool_dir}/bpf/iotracing.o", "--device={device}", "--duration={capture_seconds}", "--output=json", "--max-process=4096", "--max-files-per-process=4096"},
		}}
	case "metrics.scrape":
		args := append([]string{"--server={redis_host}", "--port={redis_port}", "--key-prefix={redis_prefix}", "--key-minimum=1", "--key-maximum=10000", "--expiry-range=86400-86400"}, p.Args...)
		args = append(args, "--test-time={phase_seconds}", "--print-percentiles=99", "--json-out-file={raw_dir}/memtier.json")
		bamaiArgs := []string{"--config-dir", "{run_dir}", "--config", "huatuo-bamai.conf", "--bpf-dir", "{evaluated_tool_dir}/bpf", "--tools-bin-dir", "{evaluated_tool_dir}/bin", "--region", "benchmark", "--disable-storage"}
		if p.Environment.KubernetesNode == "" {
			bamaiArgs = append(bamaiArgs, "--disable-kubelet")
		}
		p.Programs = []Program{
			{
				Name: "memtier",
				Load: LoadGenerator,
				Tool: p.Tool,
				Args: args,
			},
			{
				Name: "bamai",
				Load: LoadServer,
				Tool: "{evaluated_tool_dir}/bin/huatuo-bamai",
				Args: bamaiArgs,
			},
			{
				Name: "scrape",
				Load: LoadFactor,
				Tool: "curl",
				Args: []string{"--fail", "--silent", "http://127.0.0.1:19714/metrics"},
			},
		}

	default:
		return fmt.Errorf("legacy benchmark %s has no configuration adapter", p.Name)
	}
	return nil
}
