# sys-benchmark

## 工具用途

`sys-benchmark` 在 Linux 上运行基线与开启华佗观测后的配对性能测试，评估 I/O 追踪、CPU profiling、调度观测和指标抓取对业务负载的影响，并生成报告。

## 使用方式

准备 Go 1.24 或更高版本、Make，以及所选配置依赖的压测工具、华佗构建产物和 BPF 权限。Docker 负载需要提前拉取配置中指定的镜像。

在仓库根目录构建，并复制最小 I/O 测试配置：

```bash
make build
cp -n configs/benchmark.iotracing.mini.yaml bench.yaml
```

修改 `bench.yaml` 中的 `environment.huatuo_dir`、`environment.work_dir` 和各程序的 `cpus`，使其符合本机环境。其他测试配置见 [configs](configs/)。

按配置中的 `benchmarks[].name` 启动测试，并查询后台进度：

```bash
sudo ./sys-benchmark run iotracing --config bench.yaml
sudo ./sys-benchmark status --config bench.yaml
```

运行结束后，打开 `<work_dir>/runs/<run-id>/report.md` 查看报告。使用启动时返回的运行编号导出报告：

```bash
read -r -p '运行编号: ' run_id
sudo ./sys-benchmark status --impact-report "$run_id" --config bench.yaml --output ./export
```

导出的报告位于 `export/report.md`；省略 `--output` 时，Markdown 输出到标准输出。
