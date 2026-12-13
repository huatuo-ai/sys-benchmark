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

CPU 与调度场景使用 [CPU 配置示例](configs/cpu.example.yaml)。原生参数保留在每个 program 的多行 `args` 中，`cpus` 和 `matrix` 也归属于 program。`load` 必填，可取 `loadgen`、`factor`、`server`；前两类各至少一个。压测前运行 `scripts/pull_images.sh` 拉取脚本内置的 7 个示例镜像。运行场景时只使用其 `program.image` 指定的本地镜像。

轮数、测量时长和 fio 矩阵可在 YAML 中调整。[默认配置](configs/bench.example.yaml) · [矩阵示例](configs/bench.full.yaml) · [场景配置与绘图选项](docs/usage.md)

要快速查看 iotracing 报告，使用 [报告验证配置](configs/benchmark.iotracing.mini.yaml)。调整其中的两个环境路径后，执行 `./sys-benchmark run iotracing --config configs/benchmark.iotracing.mini.yaml`。该计划需要 4 个可用逻辑 CPU，以 4 个顺序读组合分别画出块大小、jobs 数和队列深度的对比。每组测量 2 秒，初测共 16 次 fio 测量。

**16 CPU 的 iotracing 全量评测**覆盖顺序读、顺序写、随机读、随机写四种模式。每种模式交叉扫描 5 档每 job 队列深度（1、2、4、8、16）、5 档块大小（4 KiB、16 KiB、64 KiB、256 KiB、1 MiB）和 4 档 jobs 数（2、4、8、16），共 400 个组合。fio 使用进程可用的逻辑 CPU，完整执行需要至少 16 个。可用 CPU 较少时会跳过 jobs 数超出可用 CPU 数的组合。[16 CPU 全量配置](configs/benchmark.iotracing.16-cpus.yaml)

在配置中调整环境路径后，使用以下命令启动。初测每个组合按 AB、BA 执行两对，共 1,600 次 fio 测量。每个样本覆写并同步各 job 的 32 MiB 文件，在末次同步 3 秒后启动 fio。仅预热和测量合计 7 小时 33 分 20 秒，另计准备、等待及进程启停时间。

```bash
./sys-benchmark run iotracing --config configs/benchmark.iotracing.16-cpus.yaml
```

## 使用方式

使用 Go 1.24 或更高版本和 Make，在仓库根目录构建。以下示例启动 I/O 追踪影响测试并查看后台进度。

```bash
make
./sys-benchmark run iotracing
./sys-benchmark status
```

测量指标抓取影响时，运行 `./sys-benchmark run metrics.scrape`。CPU 示例运行 `./sys-benchmark run cpu.profiler.etcd --config configs/cpu.example.yaml`。JVM/Python profiling 需要按本机修改 `--tool-path`；Ray 示例使用 amd64 CPU 镜像，arm64 主机需调整场景配置中的标签并提前拉取对应镜像。全部组合通过复核后，打开 `<work_dir>/runs/<run-id>/report.md` 查看报告和图表。要从已有归档导出报告，输入启动时返回的运行编号。

```bash
read -r -p 'Run ID: ' run_id
./sys-benchmark status --impact-report "$run_id" --output ./export
```

所有场景在初测结束后自动复核。默认两组均值相差达到 5%，或任意一对相差达到 10%，即进入复测。使用 `retest <run-id> --list` 查看档位和原因。[复核配置、续测与离线绘图](docs/retest.md)

导出的报告为 `export/report.md`。省略 `--output ./export` 时，命令将 Markdown 写到标准输出。

各场景报告依次列出测试环境、测试方法和结果分析。结果分析先展示性能对比图，再按负载组合汇总影响百分比，并列出有效配对的实测明细。指标抓取场景默认绘制 Redis 吞吐和 P99，以及 bamai 的 CPU 和 RSS。CPU profiling 与调度观测场景另列采集器诊断和采样证据。

iotracing 吞吐总表每种读写模式显示一行，固定 jobs 数和每 job 队列深度，优先展示实测块大小最多的一组。覆盖数相同时，先选较大的队列深度，再选较大的 jobs 数。各组合的有效配对数、实测值和跳过原因可在明细中查看。

每个折线或散点面板按自己的有效数据设置纵轴，基线组和对比组共用 4 格、5 个刻度。跨面板比较绝对值时，请读取各自的刻度和单位。P99 面板中所有点都为正且最大值达到最小值的 10 倍时，纵轴标明 `Log scale`，每格表示相同的倍数。
