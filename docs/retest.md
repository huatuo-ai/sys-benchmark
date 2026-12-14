# 配对性能测试的复核与绘图

一次运行先完成全部可执行档位的初测，再按测试 ID 建立复核名单。初测通过的档位直接进入最终数据集。待复核档位第一次复测通过时，程序用这一整次的基线、对比组和诊断数据替换同 ID 的初测数据。正式 SVG 和 Markdown 中的数值都来自这份数据集。图中仅展示负载条件、指标和组别。

## 配置与判定

在 `benchmarks` 中每个 `name` 下配置 `retest`。下例也是省略配置时的默认值。运行启动时会保存生效配置，续测沿用归档中的阈值和已用次数。

```yaml
benchmarks:
  - name: iotracing
    rounds: 2
    retest:
      max-rounds: 3
      mean_abs_change_pct: 5
      pair_abs_change_pct: 10
```

`rounds` 是每个档位每次测量的配对数。`retest.max-rounds` 是每个待复核档位最多可以复测的次数，必须为正整数。示例中的一次复测包含两对、四次测量。复测沿用初测的负载参数、种子和测量时长，第一对先执行对比组，后续逐对交换顺序。

| 判据 | 进入复核的条件 |
|---|---|
| 均值待复核 | 对同一指标分别求基线和对比组均值，`abs((对比均值 − 基线均值) / 基线均值) × 100` 达到均值阈值 |
| 单对待复核 | 任意一对的 `abs((对比值 − 基线值) / 基线值) × 100` 达到单对阈值 |
| 数据不足 | 指标缺失或有效配对数不足 |
| 基线为零 | 同一对的基线值为零且对比值非零。两边均为零时该对视为无变化 |

两个阈值均为有限正百分数，使用未舍入的测量值。程序按归档中的工具和指标定义选择业务指标，因此自定义 benchmark 名称也沿用对应工具的判据。每次判定分别记录当次失败的指标和原因。

| 场景 | 复核指标 |
|---|---|
| iotracing | 负载各读写方向的吞吐量和完成延迟 P99 |
| metrics.scrape、cpu.scheduler、cpu.profiler | Redis 吞吐量和 P99 |
| cpu.profiler.elasticsearch、etcd、ray、nats | 对应业务吞吐量和 P99 |
| cpu.profiler.flink | 行吞吐量 |

CPU、RSS、采集器统计等辅助指标随整档数据一并替换。因硬件条件跳过的档位保留跳过原因。

## 执行与续测

1. 初测结束后，程序记录所有触发档位、规则、指标和轮次，按测试 ID 顺序复测。
2. 每次复测独立应用同一组规则。任一指标仍失败且有剩余额度时，继续复测该档位。通过后立即停止该档位。测量进程、环境或归档出错时，程序记录错误并退出，以便排除故障后续测。
3. 一个档位耗尽额度时，本次执行退出并标记为 `failed`。尚未执行的档位仍在名单中。只有全部档位通过、资源清理成功，才自动发布正式报告和 SVG。

```bash
./sys-benchmark retest "$run_id" --list
./sys-benchmark retest "$run_id" --ids 318,387 --wait
./sys-benchmark retest "$run_id" --wait
./sys-benchmark status "$run_id"
```

`--list` 显示测试 ID、参数、状态、已尝试次数、初测原因及最近一次复测的原因和原始数据路径。`--ids` 接受复核名单内的测试 ID，省略时续测仍有额度的档位。通过的档位直接跳过。已开始的尝试占用一次额度，包括中断的尝试。同一台机器同时只执行一个测量任务。

默认后台执行；使用 `--wait` 可获取本次执行的退出码。所选档位通过、其余档位尚待复核时，运行状态为 `pending`。存在已经耗尽额度的档位时，整体仍为 `failed`。所有命令均支持 `--config <file>` 定位工作目录。

## 归档

```text
<work_dir>/runs/<run-id>/
  bench.yaml                 生效配置
  manifest.json              档位定义、运行环境和测量命令
  status.json                整体状态、进度和失败原因
  samples.jsonl              初测逐样本测量日志
  raw/                       初测工具输出
  retest/
    retest.json              初测失败、每次复测的判定与原始数据路径
    raw/<测试ID>/<次数>/     例如 raw/318/01/
      samples.jsonl          本次复测的配对测量日志
      001-candidate/         第一对的对比组工具输出
      001-baseline/          第一对的基线组工具输出
  result.json                按档位合并后的测量结果
  report.md                  基于合并结果生成的正式报告
  charts/                    正式 SVG
```

`retest.json` 中的 `initial_failures` 保存初测原因，`attempts[].issues` 保存每次复测仍失败的原因。`attempts[].raw` 是相对运行目录的路径。程序先登记尝试，再写原始数据，最后保存判定；恢复中断任务时按已记录的有效配对核对该次尝试。

## 用已有数据生成 SVG

```bash
./sys-benchmark render "$run_id" --output ./export
./sys-benchmark render "$run_id" --partial --output ./diagnostic
```

`render` 离线生成 `report.md` 和 `charts/*.svg`，使用归档的绘图配置。正常导出读取最终数据集；缺少 `result.json` 时，可从初测及已通过复测的 `samples.jsonl` 重建。失败或未完成的运行使用 `--partial` 导出诊断快照；Markdown 标明诊断用途。导出目录应位于运行归档目录之外。

旧版归档的指标名在读取时转换为新版标识。续测保留初测日志的原始格式，新一轮复测的日志单独存放在对应的尝试目录。

历史 fio 运行若在同一工作目录的 `reports/<run-id>/merged-data.json` 中已有人工确认的替换清单，程序依照该清单核对对应档位、配对记录和 fio 原始文件，保留已接受的配对数。对这种归档执行 `retest --list` 可以预览其余待复核档位；第一次续测时保存名单。
