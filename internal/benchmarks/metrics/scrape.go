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

package metrics

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/huatuo"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
	"github.com/huatuo-ai/sys-benchmark/workloads/redis"
)

func Defaults() config.Plan {
	return config.Plan{
		Name:           "metrics.scrape",
		Revision:       2,
		Tool:           "memtier_benchmark",
		Rounds:         3,
		Order:          "swap_each_round",
		Warmup:         5 * time.Second,
		Duration:       30 * time.Second,
		ScrapeInterval: 10 * time.Second,
		Args:           []string{"--threads=2", "--clients=10", "--pipeline=1", "--ratio=1:1", "--data-size=64"},
	}
}

type Session struct {
	*result.Recorder
	memtier    string
	bamai      string
	url        string
	ticks      float64
	containers []string
	factorArgs []string
}

// containers enumerates the live containers on a standalone Linux node.
// On Kubernetes use the node's containerStatuses published by the API server.
func containers(ctx context.Context, node string) ([]string, error) {
	if node != "" {
		b, err := exec.CommandContext(ctx, "kubectl", "get", "pods", "--all-namespaces", "--field-selector", "spec.nodeName="+node, "--request-timeout=10s", "-o", "json").Output()
		if err != nil {
			return nil, fmt.Errorf("list containers on %s: %w", node, err)
		}
		var list struct {
			Items []struct {
				Status struct {
					Containers []struct {
						ID    string `json:"containerID"`
						State struct {
							Running *struct{} `json:"running"`
						} `json:"state"`
					} `json:"containerStatuses"`
				} `json:"status"`
			} `json:"items"`
		}
		if err = json.Unmarshal(b, &list); err != nil {
			return nil, err
		}
		var ids []string
		for _, pod := range list.Items {
			for _, c := range pod.Status.Containers {
				if c.State.Running != nil && c.ID != "" {
					ids = append(ids, c.ID)
				}
			}
		}
		slices.Sort(ids)
		return ids, nil
	}
	files, err := filepath.Glob("/proc/[0-9]*/cgroup")
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, p := range files {
		b, err := os.ReadFile(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, field := range strings.FieldsFunc(string(b), func(r rune) bool { return r == '/' || r == '-' || r == '.' || r == '\n' }) {
			if len(field) == 64 && strings.Trim(field, "0123456789abcdef") == "" {
				set[field] = true
			}
		}
	}
	var ids []string
	for id := range set {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, nil
}

func (s *Session) Prepare(ctx context.Context) error {
	p := s.Manifest.Plan
	var err error
	clientTool := p.Tool
	for _, program := range p.Programs {
		if program.Load == config.LoadGenerator {
			clientTool = program.Tool
		}
	}
	s.memtier, err = exec.LookPath(clientTool)
	if err != nil {
		return err
	}
	s.bamai = filepath.Join(p.Environment.HuatuoDir, "bin", "huatuo-bamai")
	for _, path := range []string{s.memtier, s.bamai} {
		sum, err := host.Fingerprint(path)
		if err != nil {
			return err
		}
		s.Manifest.Software[filepath.Base(path)+" SHA-256"] = sum
		s.Manifest.Software[filepath.Base(path)] = host.CommandOutput(ctx, path, "--version")
	}
	objects, err := filepath.Glob(filepath.Join(p.Environment.HuatuoDir, "bpf", "*.o"))
	if err != nil || len(objects) == 0 {
		return fmt.Errorf("expected BPF objects in %s/bpf", p.Environment.HuatuoDir)
	}
	hashes := map[string]string{}
	for _, obj := range objects {
		hash, err := host.Fingerprint(obj)
		if err != nil {
			return err
		}
		digest, _, _ := strings.Cut(hash, " ")
		hashes[filepath.Base(obj)] = digest
	}
	if err = result.Save(filepath.Join(s.Dir, "raw", "bpf-objects.json"), hashes); err != nil {
		return err
	}
	encoded, err := json.Marshal(hashes)
	if err != nil {
		return err
	}
	s.Manifest.Software["BPF 对象清单 SHA-256"] = fmt.Sprintf("%x (raw/bpf-objects.json)", sha256.Sum256(encoded))
	clk := host.CommandOutput(ctx, "getconf", "CLK_TCK")
	s.ticks, err = strconv.ParseFloat(clk, 64)
	if err != nil || s.ticks <= 0 {
		return fmt.Errorf("invalid CLK_TCK %q", clk)
	}
	if node := p.Environment.KubernetesNode; node != "" {
		out, err := exec.CommandContext(ctx, "kubectl", "get", "node", node, "--request-timeout=10s", "-o", "name").CombinedOutput()
		if err != nil {
			return fmt.Errorf("verify Kubernetes node %s: %w: %s", node, err, out)
		}
		s.Manifest.Software["Kubernetes node"] = strings.TrimSpace(string(out))
	}
	s.containers, err = containers(ctx, p.Environment.KubernetesNode)
	if err != nil {
		return err
	}
	s.Manifest.Resources["背景容器数"] = strconv.Itoa(len(s.containers))
	if err = result.Save(filepath.Join(s.Dir, "containers.json"), s.containers); err != nil {
		return err
	}
	addr := "127.0.0.1:19714"
	s.url = "http://" + addr
	s.Manifest.Resources["抓取间隔"] = p.ScrapeInterval.String()
	s.Manifest.Resources["Redis 地址"] = p.Environment.RedisAddress
	// Keep only metric collectors relevant to this experiment; both groups load this exact file.
	const conf = `BlackList = ["cpuidle","cpusys","dload","dropwatch","hungtask","iotracing","irqtracing","memburst","memory_oom_kill","memory_reclaim_events","memory_threshold_snapshot","mthreads_xid","net_rx_latency","netdev_bonding_lacp","netdev_events","netdev_txqueue_timeout","ras","sched-blame","sched_tick","softlockup","tcp_retransmit","ascend_npu","metax_gpu","mthreads_gpu","netdev_hw","netdev_qdisc","netdev_rdma_link","net_conntrack","blk_iostat"]
[HTTPServer]
ListenAddress = "127.0.0.1:19714"
[HTTPServer.Auth]
BearerToken = "%s"
`
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.Dir, "huatuo-bamai.conf"), []byte(fmt.Sprintf(conf, hex.EncodeToString(token[:]))), 0600)
}

func (s *Session) Measure(ctx context.Context, sample *result.Sample, phase func(string) error) (err error) {
	p := s.Manifest.Plan
	raw := filepath.Join(s.Dir, sample.Raw)
	if err = os.Mkdir(raw, 0700); err != nil {
		return err
	}
	before, err := containers(ctx, p.Environment.KubernetesNode)
	if err != nil {
		return err
	}
	if !slices.Equal(before, s.containers) {
		return errors.New("background containers changed before measurement")
	}
	if err = huatuo.CheckConflict(); err != nil {
		return err
	}
	probe, err := net.Listen("tcp", "127.0.0.1:19714")
	if err != nil {
		return fmt.Errorf("reserve bamai address: %w", err)
	}
	if err = probe.Close(); err != nil {
		return err
	}
	variables := map[string]string{"huatuo_dir": p.Environment.HuatuoDir, "run_dir": s.Dir, "raw_dir": raw, "run_id": s.Manifest.ID}
	var server config.Program
	var client config.Program
	var factor config.Program
	for _, program := range p.Combinations[sample.Case-1].Programs {
		switch program.Load {
		case config.LoadServer:
			server = program
		case config.LoadGenerator:
			client = program
		case config.LoadFactor:
			factor = program
		}
	}
	args := []string{s.bamai}
	for _, arg := range server.Args {
		value, renderErr := config.Render(arg, variables)
		if renderErr != nil {
			return renderErr
		}
		args = append(args, value)
	}
	if server.CPUs != "" {
		cpu, err := host.CPUSet(server.CPUs)
		if err != nil {
			return err
		}
		args = append([]string{"taskset", "-c", cpu}, args...)
	}
	s.factorArgs = nil
	if sample.Group == "candidate" {
		tool, err := config.Render(factor.Tool, variables)
		if err != nil {
			return err
		}
		s.factorArgs = []string{tool}
		for _, arg := range factor.Args {
			value, err := config.Render(arg, variables)
			if err != nil {
				return err
			}
			s.factorArgs = append(s.factorArgs, value)
		}
		if factor.CPUs != "" {
			cpu, err := host.CPUSet(factor.CPUs)
			if err != nil {
				return err
			}
			s.factorArgs = append([]string{"taskset", "-c", cpu}, s.factorArgs...)
		}
		if err = s.Record(sample.Round, sample.Group, s.factorArgs); err != nil {
			return err
		}
	}

	if err = s.Record(sample.Round, sample.Group, args); err != nil {
		return err
	}
	if err = phase("等待 bamai 就绪"); err != nil {
		return err
	}
	b, err := huatuo.StartBamai(ctx, args, raw, s.url)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, b.Stop()) }()
	redisHost, redisPort, _ := net.SplitHostPort(p.Environment.RedisAddress)
	prefix := s.Manifest.ID + "-" + strconv.Itoa(sample.Round) + "-" + sample.Group + "-"
	s.Manifest.Resources["redis_prefix"] = prefix
	if err = result.Save(filepath.Join(s.Dir, "manifest.json"), s.Manifest); err != nil {
		return err
	}
	defer func() {
		cleanErr := redis.Cleanup(context.WithoutCancel(ctx), s.Manifest)
		err = errors.Join(err, cleanErr, result.Save(filepath.Join(s.Dir, "manifest.json"), s.Manifest))
	}()
	variables["redis_host"] = redisHost
	variables["redis_port"] = redisPort
	variables["redis_prefix"] = prefix
	variables["phase_seconds"] = strconv.FormatInt(int64(p.Duration/time.Second), 10)
	variables["duration_seconds"] = variables["phase_seconds"]
	variables["warmup_seconds"] = strconv.FormatInt(int64(p.Warmup/time.Second), 10)
	variables["round"] = strconv.Itoa(sample.Round)
	variables["runtime_dir"] = filepath.Join(s.Dir, "runtime")
	var clientArgs []string
	for _, arg := range client.Args {
		value, err := config.Render(arg, variables)
		if err != nil {
			return err
		}
		clientArgs = append(clientArgs, value)
	}
	database, err := redis.Describe(clientArgs, p.Environment.RedisAddress)
	if err != nil {
		return err
	}
	loadCtx, cancel := context.WithTimeout(ctx, p.Warmup+p.Duration+2*time.Minute)
	defer cancel()
	if err = phase("Redis 数据准备"); err != nil {
		return err
	}
	if err = database.Ready(loadCtx); err != nil {
		return err
	}
	if err = database.Prepare(loadCtx); err != nil {
		return err
	}
	if p.Warmup > 0 {
		if err = phase("Redis 预热"); err != nil {
			return err
		}
		variables["phase_seconds"] = strconv.FormatInt(int64(p.Warmup/time.Second), 10)
		if _, err = redis.Run(loadCtx, s.Recorder, nil, client, variables, sample.Round, sample.Group, filepath.Join(raw, "warmup"), redis.Warmup); err != nil {
			return err
		}
	}
	if err = phase("Redis 正式采样"); err != nil {
		return err
	}
	variables["phase_seconds"] = strconv.FormatInt(int64(p.Duration/time.Second), 10)

	sampling, stopSampling := context.WithCancel(loadCtx)
	done := make(chan captureResult, 1)
	go func() { done <- s.observe(loadCtx, sampling.Done(), b, sample.Group) }()
	measured, waitErr := redis.Run(loadCtx, s.Recorder, nil, client, variables, sample.Round, sample.Group, raw, redis.MeasurementPhase)
	stopSampling()
	capture := <-done
	if err = result.Save(filepath.Join(raw, "observation.json"), capture); err != nil {
		return err
	}
	if waitErr != nil {
		return fmt.Errorf("memtier: %w (see %s/memtier.log)", waitErr, sample.Raw)
	}
	if capture.Failure != "" {
		return errors.New(capture.Failure)
	}

	sample.Window = result.Window{Started: measured.Start, Finished: measured.Finish}
	sample.Metrics = measured.Metrics
	evidence, err := capture.align(measured, s.ticks, p.ScrapeInterval, sample.Group)
	if err != nil {
		return err
	}
	sample.Evidence = fmt.Sprintf("背景容器 %d，%s", len(before), evidence)
	after, err := containers(ctx, p.Environment.KubernetesNode)
	if err != nil {
		return err
	}
	if !slices.Equal(before, after) {
		return errors.New("background containers changed during measurement")
	}
	return nil
}

func Validate(p config.Plan) error {
	if p.ScrapeInterval <= 0 || p.ScrapeInterval > p.Duration || p.Warmup%time.Second != 0 || p.Duration%time.Second != 0 {
		return fmt.Errorf("metrics.scrape requires whole seconds and a positive scrape interval within duration")
	}
	if p.Legacy {
		return redis.ValidateLegacy(p)
	}
	if _, _, err := net.SplitHostPort(p.Environment.RedisAddress); err != nil {
		return fmt.Errorf("metrics.scrape requires external environment.redis_address")
	}
	for _, combination := range p.Combinations {
		counts := map[config.LoadKind]int{}
		for _, program := range combination.Programs {
			counts[program.Load]++
			if program.Tool == "docker" {
				return fmt.Errorf("metrics.scrape uses native bamai, memtier and scrape commands; Docker business load is supported by cpu.profiler")
			}
		}
		if counts[config.LoadGenerator] != 1 || counts[config.LoadFactor] != 1 || counts[config.LoadServer] != 1 {
			return fmt.Errorf("metrics.scrape requires one memtier loadgen, one bamai server and one periodic factor")
		}
	}
	return nil
}
