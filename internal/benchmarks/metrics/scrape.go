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
	"syscall"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/huatuo"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
	"github.com/huatuo-ai/sys-benchmark/internal/workload"
)

func Defaults() config.Plan {
	return config.Plan{
		Name:           "metrics.scrape",
		Revision:       1,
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
	s.memtier, err = exec.LookPath(p.Tool)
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
	args := []string{s.bamai, "--config-dir", s.Dir, "--config", "huatuo-bamai.conf", "--bpf-dir", filepath.Join(p.Environment.HuatuoDir, "bpf"), "--tools-bin-dir", filepath.Join(p.Environment.HuatuoDir, "bin"), "--region", "benchmark", "--disable-storage"}
	if p.Environment.KubernetesNode == "" {
		args = append(args, "--disable-kubelet")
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
		cleanErr := Cleanup(context.WithoutCancel(ctx), s.Manifest)
		err = errors.Join(err, cleanErr, result.Save(filepath.Join(s.Dir, "manifest.json"), s.Manifest))
	}()
	common := []string{"--server=" + redisHost, "--port=" + redisPort, "--key-prefix=" + prefix, "--key-minimum=1", "--key-maximum=" + strconv.Itoa(maxKey), "--expiry-range=86400-86400"}
	size := "--data-size=64"
	for _, arg := range p.Args {
		if strings.HasPrefix(arg, "--data-size=") {
			size = arg
		}
	}
	preload := append(slices.Clone(common), "--threads=1", "--clients=1", "--requests="+strconv.Itoa(maxKey), "--ratio=1:0", "--key-pattern=S:S", size)
	start := func(loadCtx context.Context, stage string, args []string) (*exec.Cmd, error) {
		if err := s.Record(sample.Round, sample.Group, append([]string{s.memtier}, args...)); err != nil {
			return nil, err
		}
		log, err := os.Create(filepath.Join(raw, stage+".log"))
		if err != nil {
			return nil, err
		}
		defer log.Close()
		cmd := exec.CommandContext(loadCtx, s.memtier, args...)
		cmd.Stdout, cmd.Stderr = log, log
		cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
		return cmd, cmd.Start()
	}
	loadCtx, cancel := context.WithTimeout(ctx, p.Duration+p.Warmup+2*time.Minute)
	defer cancel()
	if err = phase("Redis 数据准备"); err != nil {
		return err
	}
	cmd, err := start(loadCtx, "prefill", preload)
	if err != nil {
		return err
	}
	if err = cmd.Wait(); err != nil {
		return fmt.Errorf("prefill Redis: %w (see %s/prefill.log)", err, sample.Raw)
	}
	common = append(common, p.Args...)
	if p.Warmup > 0 {
		if err = phase("Redis 预热"); err != nil {
			return err
		}
		cmd, err = start(loadCtx, "warmup", append(slices.Clone(common), fmt.Sprintf("--test-time=%d", p.Warmup/time.Second)))
		if err != nil {
			return err
		}
		if err = cmd.Wait(); err != nil {
			return fmt.Errorf("warmup Redis: %w", err)
		}
	}
	if err = phase("Redis 正式采样"); err != nil {
		return err
	}
	output := filepath.Join(raw, "memtier.json")
	args = append(common, fmt.Sprintf("--test-time=%d", p.Duration/time.Second), "--print-percentiles=99", "--json-out-file="+output)
	cmd, err = start(loadCtx, "memtier", args)
	if err != nil {
		return err
	}
	sampling, stopSampling := context.WithCancel(loadCtx)
	done := make(chan captureResult, 1)
	go func() { done <- s.observe(loadCtx, sampling.Done(), b, sample.Group) }()
	waitErr := cmd.Wait()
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
	measured, err := workload.ParseMemtier(output, p.Duration)
	if err != nil {
		return err
	}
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
