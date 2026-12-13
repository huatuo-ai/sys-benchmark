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

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/benchmarks/cpu"
	"github.com/huatuo-ai/sys-benchmark/internal/benchmarks/metrics"
	"github.com/huatuo-ai/sys-benchmark/internal/benchmarks/storage"
	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/impact"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
	"github.com/huatuo-ai/sys-benchmark/internal/runner"
	"github.com/huatuo-ai/sys-benchmark/workloads/fio"
	"github.com/huatuo-ai/sys-benchmark/workloads/redis"
)

const usage = `sys-benchmark run <benchmark> [--config <file>] [--charts <file>]
sys-benchmark status [<run-id>]
sys-benchmark status --impact-report <run-id> [--output <dir> [--charts <file>]]
sys-benchmark retest <run-id> [--list | --ids 318,387] [--wait]
sys-benchmark render <run-id> --output <dir> [--partial]
sys-benchmark load <elasticsearch|etcd|flink|ray|nats> --help

benchmark: iotracing, metrics.scrape, cpu.scheduler, cpu.profiler,
cpu.profiler.elasticsearch, cpu.profiler.etcd, cpu.profiler.flink,
cpu.profiler.ray, cpu.profiler.nats

--config 默认读取当前目录 bench.yaml。run 在后台执行，status 查询进度或离线输出报告。`

func run(ctx context.Context, args []string) error {
	if len(args) > 0 && args[0] == "load" {
		return load(ctx, args[1:])
	}
	scenarios := map[string]runner.Scenario{
		"metrics.scrape": {
			Defaults:  metrics.Defaults(),
			Cleanup:   redis.Cleanup,
			Baseline:  "运行相同 bamai 与 Redis 负载，无主动抓取",
			Candidate: "正式窗口定频抓取 bamai /metrics",
			Validate:  metrics.Validate,
			Open:      func(r *result.Recorder) runner.Session { return &metrics.Session{Recorder: r} },
		},
		"iotracing": {
			Defaults:  storage.Defaults(),
			Baseline:  "只运行 fio，轮号作为随机种子",
			Candidate: "独立 iotracing 就绪后运行相同 fio 负载",
			Validate:  storage.Validate,
			Open:      func(r *result.Recorder) runner.Session { return &storage.Session{Recorder: r} },
			Cleanup:   fio.Cleanup,
		},
	}
	for _, plan := range cpu.Plans() {
		scenarios[plan.Name] = runner.Scenario{
			Defaults:  plan,
			Baseline:  "相同业务与压测，无 factor",
			Candidate: "所有已配置 factor 就绪后执行相同负载",
			Validate:  cpu.Validate,
			Open:      func(r *result.Recorder) runner.Session { return &cpu.Session{Recorder: r} },
		}
	}

	if len(args) == 0 || args[0] == "--help" || args[0] == "help" {
		fmt.Println(usage)
		return nil
	}
	if args[0] == "_worker" && len(args) >= 2 {
		return runner.Worker(ctx, args[1], scenarios, args[2:])
	}
	if args[0] != "run" && args[0] != "status" && args[0] != "retest" && args[0] != "render" {
		return fmt.Errorf("unknown command %q\n%s", args[0], usage)
	}
	configPath, args, err := configurationArgs(args)
	if err != nil {
		return err
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	if args[0] == "run" {
		if len(args) < 2 {
			return fmt.Errorf("usage: sys-benchmark run <benchmark>")
		}
		scenario, ok := scenarios[args[1]]
		if !ok {
			return fmt.Errorf("unknown scenario %q", args[1])
		}
		plan, err := cfg.Resolve(scenario.Defaults)
		if err != nil {
			return err
		}
		if err = scenario.Validate(plan); err != nil {
			return err
		}
		_, requested, err := chartOptions(args[2:], false)
		if err != nil {
			return err
		}
		snapshot, err := impact.ResolveCharts(&plan, requested)
		if err != nil {
			return err
		}

		dir, err := runner.Start(ctx, plan, scenarios, snapshot)
		if err != nil {
			return err
		}
		fmt.Printf("运行编号 %s\n结果目录 %s\n", filepath.Base(dir), dir)
		return nil
	}
	roots := []string{}
	if cfg.Environment.WorkDir != "" {
		roots = append(roots, filepath.Join(cfg.Environment.WorkDir, "runs"))
	}
	if cfg.Environment.ResultsDir != "" && (len(roots) == 0 || roots[0] != cfg.Environment.ResultsDir) {
		roots = append(roots, cfg.Environment.ResultsDir)
	}
	if args[0] == "retest" || args[0] == "render" {
		return archiveCommand(ctx, args, roots, scenarios)
	}
	var id string
	offline := len(args) >= 3 && args[1] == "--impact-report"
	switch {
	case offline:
		id = args[2]
	case len(args) == 2 && args[1] != "--impact-report":
		id = args[1]
	case len(args) == 1:
	default:
		return fmt.Errorf("usage: sys-benchmark status [<run-id> | --impact-report <run-id>]")
	}
	if offline {
		if !filepath.IsLocal(id) || filepath.Base(id) != id || id == "." {
			return fmt.Errorf("invalid run id %q", id)
		}
		archiveDir, err := runner.ArchiveDirectory(roots, id)
		if err != nil {
			return err
		}
		output, requested, err := chartOptions(args[3:], true)
		if err != nil {
			return err
		}
		m, s, err := runner.Measurements(archiveDir, false)
		if err != nil {
			return err
		}
		if output != "" {
			return impact.Save(archiveDir, output, requested, m, s)
		}
		return impact.Render(archiveDir, os.Stdout, m, s)
	}
	dir, s, err := runner.FindInRoots(roots, id)
	if err != nil {
		return err
	}
	end := s.Updated
	if s.State == "running" {
		end = time.Now()
	}
	planned := s.PlannedPairs
	if planned == 0 && (s.Skipped < s.Cases || s.Cases == 0) {
		planned = s.Rounds * max(s.Cases, 1)
	}
	fmt.Printf("运行编号 %s\n场景 %s\n状态 %s\n进度 第 %d/%d 轮 %s %s\n已用时间 %s\n有效配对 %d/%d\n", s.ID, s.Scenario, s.State, s.Round, s.Rounds, s.Group, s.Phase, end.Sub(s.Started).Round(time.Second), s.ValidPairs, planned)
	if s.Cases > 0 {
		fmt.Printf("组合 %d/%d %s，已完成 %d，跳过 %d\n", s.Case, s.Cases, s.CaseLabel, s.Completed, s.Skipped)
	}
	if s.Cleanup != "" {
		fmt.Println("清理", s.Cleanup)
	}
	if s.Error != "" {
		fmt.Println("失败原因", s.Error)
	}
	fmt.Println("日志", filepath.Join(dir, "worker.log"))
	if _, err = os.Stat(filepath.Join(dir, result.RetestFile)); err == nil {
		fmt.Println("复核记录", filepath.Join(dir, result.RetestFile))
	}
	if _, err = os.Stat(filepath.Join(dir, "report.md")); err == nil && s.State == "completed" {
		fmt.Println("报告", filepath.Join(dir, "report.md"))
	}
	return nil
}

func chartOptions(args []string, offline bool) (string, *config.ChartConfig, error) {
	flags := flag.NewFlagSet("charts", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var output, path string
	flags.StringVar(&path, "charts", "", "chart configuration file")
	if offline {
		flags.StringVar(&output, "output", "", "export directory")
	}
	if err := flags.Parse(args); err != nil {
		return "", nil, err
	}
	if flags.NArg() != 0 {
		return "", nil, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	var emptyFlag string
	flags.Visit(func(f *flag.Flag) {
		if f.Value.String() == "" {
			emptyFlag = f.Name
		}
	})
	if emptyFlag != "" {
		return "", nil, fmt.Errorf("--%s requires a nonempty path", emptyFlag)
	}
	if path == "" {
		return output, nil, nil
	}
	if offline && output == "" {
		return "", nil, fmt.Errorf("--charts requires --output for offline export")
	}

	cfg, err := config.LoadCharts(path)
	return output, cfg, err
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func configurationArgs(args []string) (string, []string, error) {
	path := "bench.yaml"
	var filtered []string
	seen := false
	for i := 0; i < len(args); i++ {
		value, joined := strings.CutPrefix(args[i], "--config=")
		if !joined && args[i] != "--config" {
			filtered = append(filtered, args[i])
			continue
		}
		if seen {
			return "", nil, fmt.Errorf("--config may only be specified once")
		}
		seen = true
		if !joined {
			i++
			if i >= len(args) {
				return "", nil, fmt.Errorf("--config requires a path")
			}
			value = args[i]
		}
		if value == "" || strings.HasPrefix(value, "--") {
			return "", nil, fmt.Errorf("--config requires a nonempty path")
		}
		path = value
	}
	return path, filtered, nil
}
