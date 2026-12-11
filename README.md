# sys-benchmark

## 项目用途

`sys-benchmark` 在专用 Linux 测试机上运行配对性能实验，比较相同负载在基线组和开启华佗观测功能后的表现。

| 场景 | 测量内容 |
|---|---|
| `iotracing` | I/O 追踪对 fio 吞吐量、IOPS 和完成延迟 P99 的影响 |
| `metrics.scrape` | 定期抓取 bamai 指标对 Redis 吞吐量、P99 和 bamai 资源占用的影响 |
| `cpu.profiler` | Redis + memtier 的 CPU profiling 影响 |
| `cpu.scheduler` | Redis 负载下调度观测的单项或联合影响 |
| `cpu.profiler.elasticsearch`、`cpu.profiler.etcd` | 搜索聚合、KV 读取或写入的 profiling 影响 |
| `cpu.profiler.flink`、`cpu.profiler.ray`、`cpu.profiler.nats` | 流计算、固定 actor 计算、消息收发的 profiling 影响 |

## 配置方式

首次使用时，从示例创建 `bench.yaml`，并按本机环境修改路径。

```bash
cp -n configs/bench.example.yaml bench.yaml
```

- `environment.huatuo_dir` 指向包含 `bin/` 和 `bpf/` 的华佗构建目录。
- `environment.work_dir` 指向测试盘上的工作目录；新运行统一写入其下 `runs/<run-id>/`。旧 `results_dir` 仅用于历史查询。
- `iotracing` 默认在宿主机文件上运行，需要 fio、`findmnt` 和 BPF 权限。`metrics.scrape` 需要 `memtier_benchmark`，并在 `environment.redis_address` 填写专用测试 Redis 的 `host:port`。

CPU 与调度场景使用 [CPU 配置示例](configs/cpu.example.yaml)。原生参数保留在每个 program 的多行 `args` 中，`cpus` 和 `matrix` 也归属于 program。`load` 必填，可取 `loadgen`、`factor`、`server`；前两类各至少一个。镜像列表集中在 [images.lock.yaml](configs/images.lock.yaml)，需要下载时使用 `scripts/pull_images.sh`（依赖 Docker、yq v4、jq）。运行仅使用本地镜像。

轮数、测量时长和 fio 矩阵可在 YAML 中调整。[默认配置](configs/bench.example.yaml) · [矩阵示例](configs/bench.full.yaml) · [场景配置与绘图选项](docs/usage.md)

## 使用方式

使用 Go 1.24 或更高版本和 Make，在仓库根目录构建。以下示例启动 I/O 追踪影响测试并查看后台进度。

```bash
make
./sys-benchmark run iotracing
./sys-benchmark status
```

测量指标抓取影响时，运行 `./sys-benchmark run metrics.scrape`。CPU 示例运行 `./sys-benchmark run cpu.profiler.etcd --config configs/cpu.example.yaml`。JVM/Python profiling 需要按本机修改 `--tool-path`；Ray 镜像区分 amd64/arm64，详见使用说明。运行结束后，打开 `<work_dir>/runs/<run-id>/report.md` 查看报告和图表。要从已有归档导出报告，输入启动时返回的运行编号。

```bash
read -r -p 'Run ID: ' run_id
./sys-benchmark status --impact-report "$run_id" --output ./export
```

导出的报告为 `export/report.md`。省略 `--output ./export` 时，命令将 Markdown 写到标准输出。
