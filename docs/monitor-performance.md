# 请求监控性能对照

当前只记录失败、拒绝、取消和重试或修复后的成功请求。`BenchmarkNativeMonitorPipeline/Success` 检查首次成功零入队、零丢弃；`TwoRetries` 仍等待每批 128 条写入内存仓储。下文为策略调整前的历史测试，首次成功的仓储成本不再适用。

## 同步路径优化（以 `dec96b43` 为基线）

下表比较已完成 Request / Attempt 重构的上一版本和本轮实现。Windows amd64、i7-12700KF、Go 1.27.3，交替顺序 5 轮，每项 300 ms 取中位数。测试程序和 SDK 在同一环境构建。除并发项外使用 `GOMAXPROCS=1`。

| 负载 | 优化前 | 本轮 | 耗时降低 | B/请求（前 → 后） |
|---|---:|---:|---:|---:|
| 成功事件提交与取出 | 3471 ns | 79.51 ns | 97.7% | 1728 → 0 |
| 准入拒绝提交与取出 | 2419 ns | 79.04 ns | 96.7% | 1640 → 0 |
| 执行失败提交与取出 | 3467 ns | 79.05 ns | 97.7% | 1753 → 0 |
| 8 个并发生产者，摊销 | 825.2 ns | 137.0 ns | 83.4% | 984 → 0 |
| Trace 提交与取出 64 KiB | 1371 ns | 103.1 ns | 92.5% | 1216 → 0 |
| Trace 提交与取出 1 MiB | 1339 ns | 100.2 ns | 92.5% | 1216 → 0 |
| 入口到内存仓储，首次成功 | 5.441 µs | 2.177 µs | 60.0% | 4298 → 1721 |
| 入口到内存仓储，两次重试后成功 | 6.441 µs | 2.524 µs | 60.8% | 6394 → 2121 |

**零分配只指提交阶段**。每条记录按值进入有界队列，首个尝试内联，开始重试才分配历史。`BenchmarkMonitorTerminalProducer` 含一次终态时间采样、带一次真实形状的尝试引用、入队及取出，89.13 ns/次，0 B、0 allocs。`TestTerminalProducerAllocationBudget` 同时检查正常、满队列、Trace 提交。`BenchmarkMonitorRecord` 和 `BenchmarkRequestTraceEnqueue` 使用预建输入，不含后续投影、脱敏、压缩和存储。

`BenchmarkNativeMonitorPipeline` 每批 128 条，包含生成请求 ID、绑定身份、构建尝试记录、正常入队、真实聚合协程脱敏和计算摘要，等待内存仓储逐条检查结果，并验证提交数等于写入数、无丢弃。对照时两版测试使用各自对应的报告结构，输入和断言一致。查看 `ns/request`，`B/op` 和 `allocs/op` 按批报告，需除以 128。它不含插件执行、计费、网络与 PostgreSQL I/O，不是线上延迟承诺。

另测预建报告入队加消费投影，1 / 3 / 32 次尝试分别为 1.640 / 1.834 / 2.415 µs。32 次场景的消费端分配量由 1720 B 增至 3960 B，因本轮在消费者生成尝试引用与过滤键，旧基准在计时前已构造这些数组；该数字不代表入口总分配量。上表包含完整构造的两项更适合判断总体开销。

```bash
# 先按下节设置 GOCACHE，以下从 airgate-core/backend 运行。
go test ./internal/app/monitor -run '^TestTerminal' -bench '^BenchmarkMonitor(TerminalProducer|Attempts|Record)$' -cpu 1 -benchmem -benchtime=300ms -count=5
go test ./internal/server -run '^$' -bench '^BenchmarkNativeMonitorPipeline$' -cpu 1 -benchmem -benchtime=300ms -count=5
```

## 原始重构对照的复测方法

基线为 Core `41782e51`（原生执行接口已切换、监控尚未重构）。从 AirGate 主目录运行，需 Python 3.12+、Git、Go、本地 SDK。脚本在主目录 `tmp` 下解包基线的后端，使用相同 SDK 和主目录 `.gocache` 构建两套测试程序，不切换分支、不改索引。

```bash
export GOCACHE="$(cygpath -aw "$PWD/.gocache")"
mkdir -p .gocache
# 可选：指向专用的本地 PostgreSQL 测试实例，使用 lib/pq 键值格式。
export AIRGATE_BENCH_POSTGRES='host=127.0.0.1 port=58463 dbname=postgres user=monitorbench sslmode=disable'
# 仅限本地已放置该脚本的环境，scripts/local/ 不纳入版本控制。
python airgate-core/backend/scripts/local/monitor_perf.py --base 41782e51 --rounds 5 --duration 300ms
(cd airgate-core/backend && go test ./internal/app/monitor -run '^$' -bench '^BenchmarkMonitorAttempts$' -benchmem -cpu 1 -benchtime=300ms -count=5)
```

未设置 `AIRGATE_BENCH_POSTGRES` 时只比较 8 个内存场景。指定时额外比较 3 个 PostgreSQL 场景，另报完整列表和打开详情的耗时。建表只在 `search_path=pg_temp` 的单连接中进行，不运行应用迁移。不要指向生产库。临时表包含 10 万个请求、12 万次尝试，其中最近一小时 1 万个请求、1.2 万次尝试。每十个请求中有一个经历两次重试。数据库填充与索引构建不计时。

每轮交替调整两版本的执行次序，按每项 `ns/op` 的中位数对比。任一对照项耗时未降低至少 5% 时脚本以非零状态退出。请在空闲机器上运行，不要同时跑构建和其他性能测试。此门槛约束下列固定负载，不是线上 P95/P99 或整体网关吞吐承诺。

## 首轮监控重构历史结果（`41782e51` → `dec96b43`）

Windows amd64，i7-12700KF，Go 1.27.3，PostgreSQL 19.0 本地回环。每项 5 轮，每轮至少 300 ms。除并发生产者使用 `GOMAXPROCS=8` 外均为 1。

| 工作负载 | 重构前 | 当前 | 耗时降低 | 分配字节/次（前 → 后） |
|---|---:|---:|---:|---:|
| 成功形状事件入队 | 17.805 µs | 3.461 µs | 80.6% | 3378 → 1728 |
| 准入拒绝事件入队 | 6.865 µs | 2.393 µs | 65.1% | 1881 → 1640 |
| 执行失败事件入队 | 17.952 µs | 3.466 µs | 80.7% | 3410 → 1753 |
| 8 个并发生产者，摊销 | 1.683 µs | 0.802 µs | 52.4% | 2127 → 984 |
| Trace 入队 64 KiB | 5.153 µs | 1.348 µs | 73.8% | 1528 → 1216 |
| Trace 入队 1 MiB | 4.987 µs | 1.309 µs | 73.8% | 1528 → 1216 |
| Trace 处理 64 KiB | 378.873 µs | 225.926 µs | 40.4% | 810229 → 480696 |
| Trace 处理 1 MiB | 5.472 ms | 3.195 ms | 41.6% | 12673630 → 7385874 |
| 请求汇总 | 47.945 ms | 6.018 ms | 87.4% | 17373 → 3706 |
| 管理页刷新 50 条 | 547.369 µs | 425.665 µs | 22.2% | 288418 → 167023 |
| 每批写入 100 条 | 3.588 ms | 1.785 ms | 50.3% | 1301450 → 429382 |

## 口径与限制

- 旧版原生生成未完整调用请求监控。事件基准向两版 `RecordRequest` 传相同字段，计入规范化、脱敏、入队和同步取出，不将旧版漏记视为零开销，也不代表实际成功请求总延迟降低。并发数值为总时间除以完成量，不是单请求时延。基准校验入队数、丢弃数及写入数，不能靠丢弃事件提高成绩。
- 新版 `BenchmarkMonitorAttempts` 另测带预构建尝试引用的请求入队，1、3、32 次执行分别为 2.996、3.062、3.093 µs，均只生成一条投影。不包含执行、引用构造或数据库 I/O。
- Trace 处理基准使用相同入口文本，不额外传旧版出站副本。包含队列、脱敏、编码、摘要、压缩、内存仓储及释放预算，不包含真实写盘和后台排队等待。含加密字段或 Unicode 转义键仍需完整解析。
- 汇总按各版本管理页的功能比较。旧版读取全部、5 分钟及 1 小时的严重度分组，新版只聚合最近一小时请求及尝试；不声称等价 SQL 加速。临时表测试不含持久化 WAL、网络拥塞和生产并发。
- 列表对照是页面刷新成本。新版 `compact=true` 不预载整页执行账本；按行 ID 打开三次尝试的时间线为 **335 µs**。直接获取 50 条完整投影为 **1.095 ms**，比旧版不含执行详情的列表更慢，不属于等价的对照项。需要全量详情的调用方仍应使用完整查询。
