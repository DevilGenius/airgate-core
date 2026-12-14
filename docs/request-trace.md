# 原生请求监控与 Trace

## 请求和执行

HTTP 生成入口在 API Key 鉴权前开始观察，Host 在校验生成信封前开始观察，结束时仅在请求失败、被拒绝、取消、重试/修复后成功或成功但待对账时提交一条请求投影。首次执行且正常结算成功不入队、不写监控记录，仍正常记录用量、结算并触发告警恢复。模型列表、后台探测、账号测试和独立 WebSocket 会话不属于生成请求。压缩与普通 Responses 使用同一条链路。请求 ID 由 Core 分配，与执行账本和 HTTP 响应头一致；任务沿用 `task:<id>`，只有成功创建根账本的调用会关联该账本。

- `succeeded`：重试、修复后成功或成功但待对账；是否已结算独立展示。`failed`：执行或服务失败；`rejected`：执行前的 4xx 拒绝；`canceled`：客户端取消。已开始流式输出后，监控记录逻辑终态和 `output_written`，逻辑状态不代表可以改写已发送的 HTTP 状态。
- `initial`、`retry`、`repair` 只计实际进入 `Executor.Execute` 的调用。选中账号后未获准执行的记录单独计入 `blocked_count`，不计入执行次数。重试或修复不产生新请求。`committed` 是禁止普通重放的输出屏障，包含暂存至结算完成的终帧，并不等于客户端已收到。
- `GET /api/v1/admin/monitor/requests/summary` 只聚合最近一小时已落库的监控记录和相关执行次数，不能用来计算全站成功率。运行时延迟和错误率的成功样本取自每请求一条的路由用量日志，排除已有失败、拒绝或取消记录的请求，不重复计算重试成功。错误样本只计算 `failed` 和 `rejected`。
- `GET /api/v1/admin/monitor/requests` 支持 `request_id`、`source`（`http`、`host`）、`type`、账号、状态等筛选。账号和上游状态可匹配之前的尝试。按页批量关联 `routing_execution_requests` 和 `routing_execution_attempts`，按实际分发顺序展示线路、账号、模型、协议、证据、失败类别、计时和用量维度。顺位在账本中从 0 开始，在界面从 1 开始。结算状态反映最新对账结果。
- 管理页自动刷新使用 `compact=true` 只取列表字段与统计，不预取整页账本。点击时间线按监控行 `id` 获取完整详情；它与可能被任务复用的 `request_id` 不同。性能对照方法见 [监控性能测试](monitor-performance.md)。

`monitor_request_events` 只保存有期限的终态投影、计数、筛选键和有序尝试引用，不复制完成账本、定价明细、凭证、原始上游错误或请求正文。监控是尽力而为的异步写入，队列拥塞、进程中断或写入失败可导致监控缺失，不能据此结算或触发重试。计费和对账以执行账本、用量日志为准。系统事件与进程、数据库、Redis 采样独立。

## 可选诊断

`request_trace_enabled` 默认关闭。开启后只在请求最终未成功时排队，成功请求即使经历重试也不存正文。Trace v3 包含入口元数据、通过 JSON 解析的入口正文（如有）、尝试引用与终态。入口仅提供 JSON 内容类型，不传递原始请求头；未完成读取或 JSON 解析失败时不保存正文片段。不采集插件出站正文、SSE 帧、WebSocket 帧或 continuation。无需 SDK 调试协议。

专用队列最多 32 项、入口正文合计 64 MiB，单份未压缩 JSON 上限 32 MiB。工作线程通过 `traceredaction` 清理凭证与图片等字段后计算摘要并用 gzip 存储。关闭、超预算、队列满或编码失败时降级为普通请求投影。获取时校验版本、长度和摘要。普通提示词及业务内容仍可能敏感，应仅在必要时短期开启并及时清理。

管理员在时间线中按需下载 Trace。普通监控记录默认保留七天，Trace **不自动过期**。`DELETE /api/v1/admin/monitor/request-traces` 只删除 Trace；`DELETE /api/v1/admin/monitor/requests` 先删除请求投影，再删除 Trace，`before` 分别按 `created_at` 和 `last_seen_at` 截止，不传则全部清空。两次删除非原子，`deleted` 只统计请求投影。监控清理本身不删除执行账本、用量日志或结算数据。独立的[临时执行账本清理](request-routing.md#临时执行账本与长期凭据)会跳过仍有未过期监控记录的请求。Trace 保留的是当时的尝试引用，不会无限期保留执行明细。
