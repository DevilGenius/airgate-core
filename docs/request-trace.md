# 原生请求监控与 Trace

## 请求和执行

HTTP 生成入口在 API Key 鉴权前开始观察，Host 在校验生成信封前开始观察，结束时仅在请求失败、被拒绝、取消、重试/修复后成功或成功但待对账时提交一条请求投影。首次执行且正常结算成功不入队、不写监控记录，仍正常记录用量、结算并触发告警恢复。模型列表、后台探测、账号测试和独立 WebSocket 会话不属于生成请求。压缩与普通 Responses 使用同一条链路。请求 ID 由 Core 分配，与执行账本和 HTTP 响应头一致；任务沿用 `task:<id>`，只有成功创建根账本的调用会关联该账本。

- `succeeded`：重试、修复后成功或成功但待对账；是否已结算独立展示。`failed`：执行或服务失败；`rejected`：执行前的 4xx 拒绝；`canceled`：客户端取消。已开始流式输出后，监控记录逻辑终态和 `output_written`，逻辑状态不代表可以改写已发送的 HTTP 状态。
- `initial`、`retry`、`repair` 只计实际进入 `Executor.Execute` 的调用。选中账号后未获准执行的记录单独计入 `blocked_count`，不计入执行次数。重试或修复不产生新请求。`committed` 是禁止普通重放的输出屏障，包含暂存至结算完成的终帧，并不等于客户端已收到。
- `GET /api/v1/admin/monitor/requests/summary` 只聚合最近一小时已落库的监控记录和相关执行次数，不能用来计算全站成功率。运行时延迟和错误率的成功样本取自每请求一条的路由用量日志，排除已有失败、拒绝或取消记录的请求，不重复计算重试成功。错误样本只计算 `failed` 和 `rejected`。
- `GET /api/v1/admin/monitor/requests` 支持 `request_id`、`source`（`http`、`host`）、`type`、账号、状态等筛选。账号和上游状态可匹配之前的尝试。按页批量关联 `routing_execution_requests` 和 `routing_execution_attempts`，按实际分发顺序展示线路、账号、模型、协议、证据、失败类别、计时和用量维度。顺位在账本中从 0 开始，在界面从 1 开始。结算状态反映最新对账结果。
- 管理页自动刷新使用 `compact=true` 只取列表字段与统计，不预取整页账本。点击时间线按监控行 `id` 获取完整详情；它与可能被任务复用的 `request_id` 不同。性能对照方法见 [监控性能测试](monitor-performance.md)。

## 监控中心与存储

- 请求链默认按 `(finished_at DESC, id DESC)` 分页，亦可切换 `sort=started_at`。`from`、`to` 和游标都针对选中的时间列，切换后从第一页重新查询。`created_at` 表示结束时间，`updated_at` 是监控快照的最后写入时间，不以事件的恢复或对账时间重新排序。客户端必须原样传回游标的小数秒和 ID。
- `monitor_chains` 每个被记录的入口一行。悬停读取 `detail.steps` 和按执行序号关联的脱敏诊断，点击按行 ID 获取完整账本。无上游调用时执行次数为 0，不构造 `1# 503`。网关最终状态与单次上游 HTTP 状态分开展示。
- `events` 记录零到多个历史事实：`account_disabled` 只在调度器实际禁用账号后附带当次序号和账号 ID；`no_available_upstream` 表示模型调度无候选，不等同于重试预算用尽、协议拒绝或任意 503；`pending_reconciliation` 表示生成成功但未正常结算，或有实际消耗证据且计费数据缺失或不完整；仅有 `possibly_executed`、握手耗时或首事件耗时的失败不会触发，正常计费的重试成功也不会因先前的过载而触发；`trace_written` 与 Trace 在同一事务中写入。恢复或删除正文不擦除历史事实。用 `event=<类型>`、`event=none`、`retried=true`、`q=<搜索词>` 筛选。近一小时的请求数、执行数、事件数分别计算。
- `monitor_incidents` 以活动 hash 唯一索引合并重复故障，保留首次时间、最近发生时间和次数。后台巡检按 `account_checker`、`token_refresh` 过滤；监控服务按 `monitor_worker` 过滤。无可用上游告警按分组与请求模型合并，后续成功时触发恢复。这些告警不额外增加请求行。
- `monitor_traces` 单独保存按摘要去重的压缩正文。排队或写入失败不设置 `trace_written`；保留 `trace_dropped` 原因并尽力报告监控服务故障。

**升级注意**：`20261215000000_monitor_chains.sql` 首次执行时，在一个事务中删除旧的 `monitor_events`、`monitor_request_events`、`monitor_request_trace` 及其中全部数据，并记录迁移校验和。升级前导出需要保留的监控和 Trace，停掉使用旧表的 Core 实例；不要手动重复执行 SQL。迁移不删除账号、用量、执行账本或系统配置。

`monitor_chains` 只保存有期限的终态投影、计数、筛选键和有序尝试引用，不复制完成账本、定价明细、凭证、原始上游错误或请求正文。监控是尽力而为的异步写入，队列拥塞、进程中断或写入失败可导致监控缺失，不能据此结算或触发重试。计费和对账以执行账本、用量日志为准。系统事件与进程、数据库、Redis 采样独立。

## 可选诊断

`request_trace_enabled` 默认关闭。开启后只在请求最终未成功时排队，成功请求即使经历重试也不存正文。Trace v3 包含入口元数据、通过 JSON 解析的入口正文（如有）、尝试引用与终态。入口仅提供 JSON 内容类型，不传递原始请求头；未完成读取或 JSON 解析失败时不保存正文片段。不采集插件出站正文、SSE 帧、WebSocket 帧或 continuation。无需 SDK 调试协议。

专用队列最多 32 项、入口正文合计 64 MiB，单份未压缩 JSON 上限 32 MiB。工作线程通过 `traceredaction` 清理凭证与图片等字段后计算摘要并用 gzip 存储。关闭、超预算、队列满或编码失败时降级为普通请求投影。获取时校验版本、长度和摘要。普通提示词及业务内容仍可能敏感，应仅在必要时短期开启并及时清理。

管理员在时间线中按需下载 Trace。普通监控记录默认保留七天，Trace **不自动过期**。`DELETE /api/v1/admin/monitor/request-traces` 只删除 Trace；`DELETE /api/v1/admin/monitor/requests` 先删除请求投影，再删除 Trace，`before` 分别按 `finished_at` 和 `last_seen_at` 截止，不传则全部清空。两次删除非原子，`deleted` 只统计请求投影。监控清理本身不删除执行账本、用量日志或结算数据。独立的[临时执行账本清理](request-routing.md#临时执行账本与长期凭据)会跳过仍有未过期监控记录的请求。Trace 保留的是当时的尝试引用，不会无限期保留执行明细。
