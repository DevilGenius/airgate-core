# 请求模型路由

Bundle 只公开 `requests[].key`。`models` 是实际模型与售价，`targets` 是模型的执行线路，每条线路直接声明 `platform`、`execution_template` 和 `upstream_model`。价格按每次实际执行的模型计算；上游成本可按路径单独覆盖。

「全局路由配置」打开时自动加载左侧第一份 Bundle，默认选中「请求模型」。切换配置时也会回到此页。「请求模型」与「实际模型」列表均按标识自然降序排列，不影响 DSL 中的首选与回退顺序。通常先在实际模型详情添加执行线路，再创建请求别名或编排首选与回退。只有新建和复制会新增配置。草稿按原编号保存，首次发布后可绑定分组。编辑已发布配置时，修改只保存在当前弹窗，点击「保存并生效」按当前修订号校验、编译并原子替换，配置编号和分组绑定不变。保存失败或修订冲突不影响原配置。执行记录关联不可变的内部版本，已开始的请求继续使用原快照和价目。

## 执行线路与协议

- 在「实际模型 → 执行线路」一键添加 **OpenAI OAuth**，或直接选择平台与插件执行模板。账号仍归分组管理；相同平台和凭证类型的 OAuth 线路自动共享组内凭证，新增账号无需改配置。线路 `capability_overrides` 只能收窄插件和模型能力。
- API Key 按平台和线路 `endpoint` 匹配凭证的 `base_url`。留空仅使用官方地址，不是通配符。OpenAI 和 Claude 末尾 `/`、`/v1` 等价；不同自定义地址及路径仍隔离。示例：`{"key":"sol-relay","enabled":true,"model_key":"gpt-6.2-sol","platform":"openai","execution_template":"api_key","endpoint":"https://relay.example/v1","upstream_model":"gpt-6.2-sol"}`。不接受 `channels`、`channel_key`、`endpoint_config`、`allowed_protocols` 或账号名单。
- 线路省略 `protocol` 时，发布自动为 Chat、Responses、Messages 建立入口索引，支持 `/v1/chat/completions`、`/v1/responses`、`/responses`、`/v1/messages`。只使用插件实际声明的 HTTP generate 出站；同一线路优先同协议，其次 Responses。不同线路仍按分组优先级调度，不因多协议重复计权。`bps` 等特殊接口必须显式填写 `targets[].protocol`，只使用插件声明的原生路径，未实现则发布失败。
- 同协议保留厂商扩展，仅在必要时整理输出上限别名、Responses 的 `messages` 输入等。跨协议按需转换文本、系统指令、函数工具和调用历史、JSON 与 SSE；流式文本增量交付，工具参数组装完整后交付。转换不改插件原始计量。跨协议不支持的图片、私有状态、缓存控制、签名等不做猜测转换。
- `max_tokens`、`max_completion_tokens`、`max_output_tokens` 的 `null` 视为未指定；显式上限必须是正整数，只能指定一项。协议桥转换字段名，不移除有效上限。内置 Codex OAuth 的 WebSocket 和 SSE 均由 OpenAI 插件在发送前移除不支持的参数（包括输出上限、`temperature`、`top_p`），不保证按客户端指定的上限截断，按实际用量计费。需要严格限制输出时，应选择支持上限的 API Key 或自定义 Responses 端点，插件会向这些端点传递上限。遇到端点明确不支持的参数时，Core 在当前请求内跳过相同端点、凭证类型及协议的其他账号，在尝试预算内回退。没有兼容线路时返回 400；没有可用凭证时返回 503。遇到 `response.incomplete` 且原因是 `max_output_tokens` 的正常截断时，按上游实际用量计费，不重发。

## 上游筛选

模型路由接口（`contracts`）定义候选必须满足的条件。请求模型默认跟随线路的凭证类型，`credential_types` 仅用于进一步收窄。例如，在已有实际模型和线路的 Bundle 中添加：

```json
{
  "contracts": [{"key":"coding-capable","tags":["coding-tools"],"min_success_rate":0.95,"cognition_passed":true}],
  "requests": [
    {"key":"coding","contract":"coding-capable"},
    {"key":"coding-fallback","models":["primary-model","backup-model"],"credential_types":["apikey"]}
  ]
}
```

将 `coding-tools` 登记在相应实际模型的 `profile.tags` 中。自动模式按接口筛出同层候选，显式 `models` 从首选到回退分层。没有匹配的入口、能力或账号就拒绝。未配置的名字不会因为与上游模型同名而自动公开。

`min_success_rate` 使用 0–1 的比例（界面输入百分数），0 或省略表示不限制。按当前节点「凭证 × 上游模型」的 30 分钟固定桶读取内存统计；未满 10 次有效请求允许预热，达到后低于阈值直接排除，等于阈值仍可用。成功与上游瞬时故障计入分母，客户端错误、限流、未发送等不计入。新桶重新预热。此条件不同于账号原有的软降权。需要自定义规则时，可在启动服务前设置 `Server.UpstreamFilter`，用不含密钥的 `attempt.UpstreamFacts` 做并发安全、无 I/O 的判断；仅能收窄候选，预览和执行前均会检查。

高推理服务可要求 `series`、`edition`、`min_effort`、`verified`。实际模型和路径都要登记足够的 `max_effort`。`verified: true` 同时要求路径已核验且当前账号的 `extra.routing_verified` 为真；未登记不算通过。此处是管理员声明，不是上游回答质量鉴定。Responses、Chat 和 Messages 可提高未指定或较低的推理档位，Messages 出站只接受可表达的 `low/medium/high/max`，不降低客户端已要求的档位。

若业务上的「不降智」指账号检测结果，可单独设置 `cognition_passed: true`，只允许已有 `extra.cognition_degraded: false` 的具体凭证；结果为真、缺失或未知都不通过。这项硬条件不同于管理员的执行核验，也不受账号优先级覆盖。

在「全局路由配置 → 概览」的「分组绑定」区域，卡片第二行显示当前绑定的 Bundle 名称与编号，长名称单行省略，悬停可查看完整名称；未绑定时在同一位置显示「未绑定」。已勾选的卡片表示绑定到当前选中的 Bundle。勾选立即保存绑定，取消勾选则解除与当前 Bundle 的绑定。一个分组只有一份绑定，绑定到其他 Bundle 不用先解绑；在旧 Bundle 取消勾选不会解除它已切换到的新绑定。绑定与当前草稿分开保存。

在「凭证管理」表格的优先级列头可切换「默认优先级」和任意分组。点击对应凭证的优先级区域编辑，回车或点出保存，按 `Esc` 取消。默认模式只更新 `public.accounts.priority`。分组模式只编辑已绑定该组的凭证，未绑定的凭证显示 `—`；没有覆盖值时显示继承的默认值，清空覆盖值并保存可恢复继承。排序按当前范围的有效优先级在分页前执行，未绑定所选分组的凭证在升序和降序中均排在最后。

覆盖值存于 `public.routing_group_account_priorities`，由 `(group_id, account_id)` 唯一确定，不属于 Bundle，改绑后仍保留。后台管理员可通过 `GET/PUT /api/v1/admin/routing/groups/:id/priorities` 查询或更新覆盖，提交 `priority: null` 恢复继承。有效优先级取覆盖值（包括 0 和负数），没有覆盖才取凭证默认值。去掉成员关系时数据库级联清理覆盖。分组绑定与覆盖由节点加载为不可变视图；集群节点不是同一时刻切换。健康、限额和授权仍在执行准入时检查。

路由只解析一次，后续尝试共享该请求捕获的配置与价格。路由和选号读取内存快照，不回源查询账号或代理；相同上游模型的多条路径合并读取调度状态，同层内同一账号不因路径多而获得额外权重。分布式准入仍使用 Redis；请求审计与结算仍写数据库并在写操作内部验证身份，API Key 鉴权缓存未命中也可能查询数据库。

「概览」中的路由预览位于分组绑定下方，也可通过请求详情的「预览此请求」直接跳转。进入概览后自动预览，切换凭证分组、请求模型、入站协议或推理档位时自动刷新候选。预览始终使用左侧所选配置的当前内容（包括未保存的修改）。选择分组只决定使用哪些凭证和优先级，不会切换到该组绑定的配置，也不会修改绑定或占用额度。候选表占满概览的剩余空间，候选增多时在表内滚动；首选与回退层级、具体账号和有效优先级在每条数据行显示。预览展示线路与预计出站协议，包含当前节点的成功率筛选，但不检查具体请求正文、实时负载或额度；实际执行时仍会重新检查。

当前路由目录、三协议桥接和上游筛选统一作为首版协议（`request-catalog-v1`），不兼容此前的开发草稿或编译产物。已初始化的数据库不会因修改迁移文件而自动更新，不要跳过校验或直接重置数据库。
