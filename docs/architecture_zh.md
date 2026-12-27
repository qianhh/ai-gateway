# AI 网关架构设计

## 1. 目标与范围

设计一个面向多租户的 Go 独立 AI 网关，提供 OpenAI 兼容的 Chat Completions API，并统一上游模型接入、流式转发、身份与用量策略、路由和故障治理。

首版基线：

- **数据面：** 无状态 Go HTTP 服务，可横向扩容。
- **持久化：** PostgreSQL 保存租户、API Key 元数据、模型部署、路由和策略配置。
- **实时协调：** Redis 承担跨实例 RPM/TPM 速率限制和短期协调；严格花费/周期硬配额由 PostgreSQL 持久化预留保证。
- **边缘代理：** Kong、APISIX 或 Envoy 可选；由其承担 TLS、网络入口及通用边缘策略，AI 语义由网关负责。
- **首版协议：** `POST /v1/chat/completions`、`GET /v1/models`；兼容非流式 JSON 和 SSE 流式响应。

不在本文阶段实现代码、数据库迁移或部署文件。模型厂商特有协议通过 provider adapter 隔离，实际支持的厂商与参数应另行确定。

## 2. 组件与请求生命周期

```text
Client
  │ HTTPS / OpenAI-compatible API
  ▼
Optional edge proxy (Kong / APISIX / Envoy)
  │ streaming-safe pass-through
  ▼
Go AI Gateway replicas
  ├─ HTTP/API & SSE handler
  ├─ API-key authentication, tenant/RBAC policy
  ├─ rate-limit coordinator ──────────── Redis
  ├─ hard-quota reservations ─────────── PostgreSQL
  ├─ model catalog, routing & scheduler ─ PostgreSQL config
  ├─ provider adapters ───────────────── Model providers
  └─ usage/audit events ───────────────── PostgreSQL / telemetry
```

处理顺序：

1. 校验请求体大小（`GATEWAY_MAX_REQUEST_BODY_BYTES`，默认 1 MiB）、JSON、必需字段及 `model`；生成网关 request ID，不信任客户端传入的租户身份。
2. 验证 Bearer API Key，解析 tenant、角色、权限和 key 状态。
3. 解析租户可见的逻辑模型与策略；拒绝无权限模型，不向其他租户暴露模型目录。
4. 通过 Redis 原子检查 RPM，再进入实例本地有界准入/优先级队列；排队期间检查 context/deadline，且不提前持有费用预留。
5. 请求出队后，在 Redis 检查/预留 TPM，并在 PostgreSQL 事务中为严格花费/周期配额创建幂等、持久的最大费用预留。
6. 按模型部署选择副本与 provider adapter，建立带请求 context 的上游调用；仅允许访问管理配置的 provider endpoint。
7. 非流式响应归一化后返回；流式响应由单一 writer 按 SSE 帧转发并刷新。
8. 将实际 usage 幂等结算到持久账本并释放预留差额；执行状态不明时保留预留并对账，不得因请求取消或进程重启而直接释放。

控制面可先采用 PostgreSQL 管理表和受控配置发布；数据面读取不可变的已发布快照，避免每个 token chunk 访问数据库。每个配置快照带版本号，切换配置应原子完成。

## 3. OpenAI 兼容 API 契约

### `POST /v1/chat/completions`

首版兼容范围必须作为显式能力矩阵维护，不把“OpenAI 兼容”解释为支持所有 API：

| 能力 | 首版约定 |
| --- | --- |
| 文本 `messages`、`model`、`stream`、常用采样参数 | `model` 和 `messages` 必须非空，消息内容仅支持文本，`stream` 缺省为 `false`。校验 `temperature` 在 [0, 2]、`top_p` 在 [0, 1]、`n` 和输出 token 限制为正数、`stop` 为字符串或最多 4 个字符串、penalty 在 [-2, 2]、`logit_bias` 值在 [-100, 100]；调用前还需按模型能力进一步校验。 |
| `tools` / `tool_choice`（function calling） | 支持；校验 schema，归一化非流式 `tool_calls` 与流式 `delta.tool_calls`，保留 `finish_reason`；网关只转发工具调用，不执行客户端工具 |
| `response_format` | 支持 `json_object` 与受约束的 `json_schema`，仅对声明支持的 deployment 开放 |
| 输出 token 限制 | 优先使用 `max_completion_tokens`；对兼容模型显式支持 `max_tokens` 别名；两者同时出现时拒绝请求 |
| `stream_options.include_usage` | 支持时在终止帧前发送最终 usage chunk；不保证所有上游都有实测 usage |
| 图像、音频、视频等多模态字段 | 首版不支持；明确返回参数错误，不静默丢弃或错误转译 |

字段、约束和错误映射应带兼容性版本，并通过针对目标 OpenAI SDK 的契约测试。未知/不支持字段采用一致策略（建议 400 `unsupported_parameter`），不得将网关私有字段悄悄传给任意上游。`stream` 缺省为 `false`；客户端只能指定逻辑模型，上游 provider/deployment 由租户授权的映射决定。

非流式响应归一化 `id`、`object`、`created`、`model`、`choices`、`finish_reason`、tool calls 和 `usage`；流式响应归一化 `choices[].delta`、工具调用增量、finish chunk 及终止标记。只暴露上游实际支持且通过兼容性验证的功能。

`usage` 至少定义 `prompt_tokens`、`completion_tokens`、`total_tokens`；可选的 `prompt_tokens_details.cached_tokens`、`completion_tokens_details.reasoning_tokens` 等字段仅在上游提供或精确可得时返回。估算 token 需记录 tokenizer/版本和 `estimated` 来源，不能伪装成供应商实测值。无法可靠估算时在账本标记缺失；硬配额预留必须使用经验证的保守上界、强制输出上限和版本化价格表。若无法给出可靠上界，则不能声称对供应商最终账单有绝对硬上限。

`GET /v1/models` 仅返回当前 key/tenant 获准使用的逻辑模型，采用兼容的 `{object:"list", data:[{id, object:"model", created, owned_by}]}` 结构。不得泄漏上游凭证、内部地址或其他租户的部署信息。

### 错误格式

在响应头尚未发送前，使用 HTTP 状态码和稳定 JSON 结构：

```json
{
  "error": {
    "message": "A concise, safe-to-expose explanation",
    "type": "rate_limit_error",
    "param": null,
    "code": "tenant_rpm_exceeded"
  }
}
```

使用适当的 400（参数/格式错误）、401（缺少或无效凭证）、403（已认证但无权限）、404（不可见/不存在模型）、413（请求体过大）、429（本租户限流/硬配额）以及 502/503/504（上游或依赖故障/超时）。Provider 返回的 429 不得误报成租户限流；应映射为可区分的上游错误（通常 503），并仅在有明确 `Retry-After` 时透传重试提示。Provider 凭证错误也应映射为网关上游故障，而不是客户端 401。具体 `type`、`code` 和 HTTP 映射形成稳定契约；错误消息不得包含密钥、上游原始敏感正文或其他租户数据。

首版稳定映射如下：

| HTTP 状态码 | `type` | `code` |
| --- | --- | --- |
| 400 | `invalid_request_error` | `invalid_json`、`invalid_content_type`、`invalid_parameter`、`missing_required_parameter`、`unsupported_parameter` |
| 401 | `authentication_error` | `missing_api_key`、`invalid_api_key` |
| 403 | `permission_error` | `permission_denied` |
| 404 | `invalid_request_error` | `model_not_found` |
| 413 | `invalid_request_error` | `request_too_large` |
| 429 | `rate_limit_error` | `tenant_rpm_exceeded`、`tenant_tpm_exceeded`、`tenant_hard_quota_exceeded` |
| 500 | `server_error` | `internal_error` |
| 502 | `server_error` | `upstream_error` |
| 503 | `server_error` | `upstream_rate_limited`、`upstream_unavailable`、`dependency_unavailable` |
| 504 | `server_error` | `upstream_timeout` |

响应 message 由网关按错误码选择；不返回不可信的 provider 错误文本。仅在存在有效且明确的重试提示时添加 `Retry-After`。

## 4. SSE 流式转发

### HTTP 与事件行为

- 流式成功响应使用 `Content-Type: text/event-stream; charset=utf-8`、`Cache-Control: no-cache, no-transform`、`X-Accel-Buffering: no`。
- Provider adapter 将厂商事件转换为网关的 OpenAI chunk 契约；仅在已验证上游本身符合该契约时才透传。增量解析需支持 CRLF、多个 `data:` 行、注释/心跳和任意网络分片，并设置最大行/事件大小，拒绝畸形或超限事件。
- 不能假设一次网络 `Read` 对应一个 token/chunk；每个完整规范化 SSE 帧写出后即 flush。单一 writer 串行负责事件和心跳，避免并发写入造成帧交错。
- 收到并验证上游响应头后再提交下游 `200 text/event-stream`；在此之前的 provider 错误仍按 JSON/HTTP 错误返回。启动超时应有界；响应提交后错误用固定格式 `data: {"error":{"message":"…","type":"…","code":"…"}}\n\n` 发送并关闭，不伪造 `[DONE]`。
- 上游成功结束时发送一次 `data: [DONE]\n\n`。若请求含 `stream_options.include_usage=true`，在终止帧前尽可能发送最终 usage chunk；adapter 必须负责去重上游终止标记。
- 仅在上游已确认接受流后发送注释心跳（如 `: keep-alive\n\n`）；心跳周期短于代理/负载均衡 idle timeout。心跳不得重置请求总时长或伪装成模型输出。

### 断连、取消与资源上限

- Go handler 全程使用 `r.Context()`；检测到 context 取消或写入/flush 失败时取消上游请求并停止读取。断连检测受传输协议和缓冲影响，不承诺瞬时发现；必须在每次写入/读取循环检查取消。
- 使用 `http.ResponseController.Flush()` 或所选 Go 版本对应的 flush 能力；写入错误意味着下游不可继续写，不能继续消耗上游 token。客户端断连不代表 provider 一定停止计费。
- 分离上游连接、首字节、流内 idle 和总时长 deadline；设置最大请求/事件/响应字节数、最大流并发、每租户并发上限。释放限额前先按实际或不确定 usage 结算预留。
- 对 HTTP/2 不设置非法或无意义的 `Connection` hop-by-hop 响应头；HTTP/1.1 keep-alive 由服务器和代理协商。

### 反向代理要求

所有代理层必须关闭响应缓冲和压缩变换，允许 chunk 立即转发，并将读取超时设置为高于最大允许空闲时间。以 Nginx 为例，入口 location 至少需要核对：

```nginx
location /v1/chat/completions {
proxy_http_version 1.1;
proxy_set_header Connection "";
proxy_buffering off;
proxy_request_buffering off;
proxy_cache off;
gzip off;
proxy_read_timeout 6m;
}
```

`proxy_read_timeout` 是网关连续两次读取之间的空闲超时，应大于流 idle timeout（默认 30 秒）和心跳周期（默认 15 秒）。示例中的 6 分钟也高于默认 5 分钟总时长限制。其他配置下，应在总时长上限之上留出运维余量。`gzip off` 关闭该 location 的 Nginx 压缩；其他代理层也需配置等效的压缩排除规则。此路由不要启用 `proxy_ignore_headers X-Accel-Buffering`。

运行 `go test ./internal/transport/http -run TestReverseProxySSE -count=1`，验证 chunk 可见性和断连取消能穿过 Go HTTP 反向代理。还需确认部署中的 Ingress/CDN/service mesh 未重新启用缓冲、压缩或过短 idle timeout。部署验收要测量首 chunk 延迟、chunk 间隔、心跳穿透、客户端断连后的上游取消，而非仅验证返回了 `text/event-stream`。

## 5. 身份、密钥与租户隔离

### API Key 生命周期

- Key 使用高熵随机 secret，只在创建时展示一次；格式包含可用于查找记录的非秘密 key ID，例如 `gw_<key-id>_<secret>`。仅通过 `Authorization: Bearer` 传递，不接受 URL query 中的密钥。
- PostgreSQL 保存 key ID、tenant ID、状态、权限/角色、有效期、创建/轮换/吊销时间和 secret 的 HMAC-SHA-256 verifier；HMAC pepper 独立保存在 KMS/secret manager。比较 verifier 使用 constant-time compare。数据库和日志中均不存明文 key。
- 签发时授予最小权限和可选模型范围；轮换支持短暂的新旧 key 重叠，完成客户端迁移后吊销旧 key。吊销后拒绝新请求；在途请求按明确的策略完成或取消。
- 对 key 元数据设置短期正向缓存，并用 Redis 失效通知降低吊销延迟；缓存最大陈旧时间必须有硬上限并在文档/API 中说明。缓存过期后须回查 PostgreSQL；若数据库不可用则认证 fail closed 并返回依赖故障，不能继续信任过期的 active 状态。若要求严格即时吊销，则认证路径必须进行同步权威检查，不能依赖异步缓存失效。

当前 `internal/auth` 生命周期服务生成 128 位 key ID 和 256 位 secret，仅存储 HMAC-SHA-256 verifier，并只在签发或轮换时返回完整 key。构造服务时可配置正向缓存 TTL，上限为 30 秒；缓存未命中或过期时必须读取权威存储，存储错误时认证 fail closed。轮换由存储层通过一次原子操作创建新 key，并设置旧 key 的 `ValidUntil` 重叠截止时间；吊销会立即清除本实例缓存。多副本存储适配器应发布失效通知（例如通过 Redis），同时保留 30 秒的最大陈旧时间约束。认证结果在请求生命周期内有效，因此吊销会阻止后续认证，但不会取消已完成认证的在途请求。PostgreSQL、Redis 适配器和管理 HTTP API 作为独立集成实现。

### HMAC、RBAC 与租户边界

- HMAC 用于 verifier，不将它误当作请求签名或重放保护。若需要签名认证，应另定义 canonical request（method/path/body hash/timestamp/nonce）、时钟偏差和 nonce 防重放存储，不与 Bearer API Key 混为一谈。
- RBAC 至少区分 tenant admin、key manager、model operator、usage reader 等控制面角色；数据面 key 权限进一步限定模型、速率、token 预算和并发。
- 所有持久化对象带 `tenant_id`，查询必须显式注入 tenant 范围；PostgreSQL 可再用 Row-Level Security 作纵深防御。缓存 key、队列项、用量聚合、审计和导出均按 tenant 命名空间隔离。
- Provider 凭证只保存 secret manager 引用；权限校验失败、模型不存在和模型对该租户不可见的响应需避免形成跨租户枚举 oracle。
- 日志和 trace 对 Authorization、prompt/response 内容及敏感用户标识默认脱敏；prompt 记录需有独立授权、保留期限和审计策略。

## 6. 流量治理与熔断

### 分布式限流与严格配额

- 每个策略同时可约束 tenant、API Key、逻辑模型和全局 provider deployment，维度由策略配置决定。
- **速率限制**：RPM/TPM 使用 Redis Lua 或等价原子操作执行 token bucket；需严格滚动窗口的规则可用滑动窗口。RPM 在请求入队前检查/扣减；TPM 在请求出队、即将调用 provider 时按保守输入估值和允许的最大输出量预留窗口额度，完成后按实际 usage 调整，调用前取消则释放预留。TPM 预留按 request ID 幂等；若随后 PostgreSQL 硬配额预留失败，补偿释放 TPM 预留，且不能在 provider 已接受请求后仅因超时而释放。TPM 是窗口内处理速率，不等同于费用配额。未提供输出上限时使用租户/模型策略中的最大值。Redis 故障时受限请求默认 fail closed 返回 503；实例本地 fallback 只允许作为明确标记、带超发上限的降级方案。
- **硬性费用/周期配额**：PostgreSQL 是权威账本。每次可能计费的上游调用前，事务性创建唯一 request ID 的持久 reservation，并原子检查 `已结算 + 已预留 + 本次最大费用 <= 配额`；可用行锁或条件更新避免并发超发。最大费用须基于经验证的保守输入 token 上界、强制的最大输出 token 和版本化价格表；无可靠上界的请求不得声称受硬费用上限保护。
- 这里的“硬配额”保证网关计费账本不超过预留边界；若供应商可能按超出网关上界的规则计费，最终供应商账单仍需对账，并配置安全余量或供应商侧 spending limit。没有供应商硬限额时，不承诺绝对封顶供应商发票金额。
- 调用完成后以同一 request ID 幂等写入实际 usage/费用并释放未用预留；若实际 usage 超过预留，应记录账本不变量违例、冻结后续该租户的硬配额 admission 并告警，不能静默丢弃差额。若支持客户端幂等键，必须按 tenant 作用域保存并校验相同请求体；它不能替代 provider 的幂等保证，也不能使流式响应可安全重放。进程崩溃、数据库暂时不可用或 provider 执行状态不明时，保留 reservation；从 provider usage/账单对账后再结算或释放，禁止仅因 TTL 到期自动归还可能已消费的额度。
- 用事务 outbox 或等价的可重放机制将持久账本事件送往分析/审计系统；消费者按 request ID 幂等。Provider 执行与本地数据库不能构成分布式原子事务，因此需定义未知状态和账单差异的人工/自动对账流程。
- PostgreSQL 不可用时拒绝新的硬配额请求；已有请求依赖已写入的 reservation 上限，结算写入可重试。Redis 的主从切换可能丢失已确认的限流计数，所以 Redis token bucket 只提供设定精度内的速率保护，不承诺故障切换期间绝对零超发；若 RPM/TPM 也必须严格不超发，需将该限制一并纳入强一致持久化准入。

### 优先级与背压

- 首版队列在每个网关实例内有界运行，可按 tenant 做本地公平调度并按优先级选择；负载均衡到不同副本时不保证全局公平、全局优先级顺序或跨实例队列长度。若这些成为硬性要求，需另建有租约、取消、背压和故障恢复语义的集中调度器，不能仅把普通 Redis list 称为全局公平队列。
- 使用有限队列深度和请求 deadline，拒绝时返回 429/503 与建议重试时间；取消或超时的等待者及时移除。队列等待期间不提前占用 provider 并发槽或持有费用预留。
- 高优先级不能绕过硬性安全额度；为每租户设置最大排队数和并发数，避免一个租户占满内存/上游连接。
- 流式请求只在开始生成前排队；一旦上游调用启动即占用并发槽。对延迟敏感且队列实现尚未具备严格公平/取消能力的版本，应先返回过载错误而不是无限排队。

### 熔断与降级

- 按 provider deployment 统计连接失败、超时、5xx 和限流错误；使用闭合、打开、半开状态及探测请求，按错误类型配置阈值和恢复窗口。
- 熔断器初版可在每个实例本地维护，配合健康检查和路由器快速避开故障副本；此状态是尽力而为，不作为准确全局配额。若要求全局统一熔断，再评估 Redis 协调的复杂度及依赖故障风险。
- 降级只切换到显式配置且满足数据驻留、模型能力、租户权限和预算约束的备用部署；不自动把请求降到能力/安全策略不同的模型。

## 7. 模型路由、负载均衡与重试

### 路由决策

1. 逻辑模型解析到租户允许的 deployment 集合及能力约束。
2. 按可用性、地域/数据驻留、上下文长度、工具调用/多模态能力和策略过滤候选集。
3. 对剩余副本用加权轮询分配基础流量；候选集较大或权重变化频繁时，可采用平滑加权轮询。
4. 在满足租户并发与部署容量约束下，以最少在途请求作为负载修正；在途数是实例本地短期状态，需结合过载保护，避免对它作精确全局计数。
5. 对支持亲和的模型，可按 `tenant_id + model + user/session affinity` 做加盐一致性哈希/weighted rendezvous，并设置亲和 TTL；若有明确 KV-cache key API，应优先使用供应商提供的 cache-aware 信号。

仅凭会话哈希不能保证命中上游 KV cache：缓存可能是供应商内部管理、在副本间共享或随时驱逐。亲和只作为软提示；健康、容量与权限优先于亲和。

### 故障切换与重试

- Provider adapter 分类错误为“确定未发送/未接收请求”“明确拒绝且未执行”（如部分 429）和“执行状态不确定”。只对有证据表明未执行的情况进行有界重试/切换；避免重试造成重复生成和重复计费。
- 流式请求在首个下游字节发出后绝不重试。即使尚未向客户端发送 chunk，若上游已可能接受请求且执行状态不明，也不盲目重试。发生在响应头发送前的切换仍须满足错误分类、重试预算、deadline、熔断及幂等条件。
- 非流式请求同样可能产生计费副作用；默认不对不确定执行状态自动重试。若 provider 支持幂等键，使用稳定的网关请求 ID 并遵循该 provider 的幂等保证与有效期。
- 重试使用总预算和指数退避/抖动；尊重上游 `Retry-After`，不重试客户端 4xx、鉴权错误和策略拒绝。记录每次尝试的 deployment、原因和费用关联，但不得记录密钥或 prompt。

## 8. 数据与运行边界

建议的持久对象包括 `tenants`、`api_keys`、`roles/permissions`、`logical_models`、`deployments`、`routing_policies`、`quotas`、`quota_reservations`、`usage_ledger`、`audit_events` 和 `outbox`。实际 schema 和迁移不属于本阶段。

- PostgreSQL 保存权威配置、硬配额 reservation、审计和 usage ledger；配置变更走校验、版本化、发布和回滚流程。明确 HA、备份恢复、RPO/RTO、连接池容量和数据库故障时的 admission/settlement 行为。
- Redis 保存短期限流桶、短期 key 缓存/失效信号和可选协调状态，不作为严格费用账本；设置 ACL、TLS、独立命名空间、淘汰策略和故障切换测试。限流状态丢失必须被监测，不能被描述为硬配额仍严格成立。
- 使用连接池时，在同一数据库事务内以事务局部方式设置 tenant context（如 `SET LOCAL`），避免复用连接残留上个请求的 tenant 身份；RLS 是纵深防御，应用查询仍须显式带 tenant 条件。
- Provider 调用设置连接池、TLS 校验、连接/首字节/idle timeout、响应体上限和并发上限；凭证通过 secret manager 注入。
- Provider endpoint 只能由受控管理配置提供；数据面不得接受客户端传入的 URL、任意 host 或 redirect 目标。对出口实施 allowlist/DNS/IP 检查和网络策略，阻止 SSRF、云 metadata 访问及重定向绕过。
- 控制面与数据面分离：通过独立管理 API 或受控配置流程完成租户、RBAC、模型部署、密钥签发/轮换/吊销和配额变更；管理者通过企业身份/OIDC 或等价强认证，所有变更写入不可抵赖的审计事件。控制面凭证不能复用为数据面 API Key。
- 发布多个无状态 Go 副本；健康检查区分 liveness 与依赖 readiness。滚动发布期间配置版本兼容，指标标签不得包含 key、tenant 原文或高基数 request ID。
- 必要指标包括请求/错误率、首字节与端到端延迟、活跃流数、断连取消数、Redis/PostgreSQL 延迟、RPM/TPM 拒绝数、预留与实际 token 差额、部署健康和重试次数。追踪传播 request ID 和上游 attempt ID。

## 9. Kong、APISIX、Envoy 集成比较

| 组件 | 主要扩展路径 | 适合放在边缘层的逻辑 | 需要注意 |
| --- | --- | --- | --- |
| Kong Gateway | Lua 插件/PDK；也有外部 Go plugin server 扩展路径 | TLS、通用鉴权、粗粒度路由、入口限流 | 插件生命周期和响应过滤行为要实测；对 SSE 禁止缓冲/聚合响应 body |
| Apache APISIX | Lua 插件；External Plugin Runner 可通过外部进程扩展（含多语言实现路径） | TLS、通用插件策略、基础路由和可观测性 | 外部 runner 会引入 IPC/进程部署边界；逐版本核对 runner 的功能和流式兼容 |
| Envoy | C++ HTTP filter、Wasm filter、外部处理 `ext_proc` | L4/L7 入口、策略过滤、service mesh 统一治理 | `ext_proc` 的 body buffering 模式可能破坏流式；配置为逐片处理并验证 backpressure、取消与超时 |

**建议：** AI 网关保持独立 Go 服务，集中实现 OpenAI 协议适配、模型语义路由、usage 结算和 SSE 转发。边缘网关负责 TLS、网络 ACL、通用限流/日志及可选粗粒度认证；避免将模型供应商凭证或复杂 usage 计费逻辑复制到多个插件中。若部署环境强制要求插件，优先将插件作为轻薄适配层调用独立网关，并对连接池、失败关闭策略和流式传输做端到端 PoC。

项目选型前须锁定具体产品/版本，核对其插件 API、外部处理语义、许可证、运维模型和 SSE 行为；上表是架构路径比较，不是版本兼容性承诺。

## 10. 建议落地顺序与验收重点

1. 先确定 OpenAI 兼容字段范围、错误映射、usage 来源和目标 provider。
2. 实现协议与 provider adapter、请求 ID、基础认证和租户模型授权。
3. 建立 Redis 原子 RPM/TPM 速率限制与 PostgreSQL 硬配额预留/结算，并验证 Redis 故障策略。
4. 完成 SSE 逐帧转发、反向代理配置、断连取消、超时和并发背压的集成验证。
5. 加入 weighted routing、最少在途修正、熔断、受控故障切换与安全重试。
6. 对 Kong/APISIX/Envoy 中实际部署的一种做流式 PoC，再决定是否需要插件及其职责。

上线门槛应包含：目标 OpenAI SDK 对 tools、JSON 输出和 usage 的契约测试；流量压测下首 chunk 与 chunk 间隔可控；分片/多行 SSE、断连取消、上游启动错误和下游写入失败测试；两个以上网关实例共享速率限制；并发硬配额预留、进程崩溃和 PostgreSQL/Redis 故障切换不会突破硬花费上限；连接池复用下 RLS/tenant context 无串租；provider endpoint 无法由客户端操纵；租户间 key/模型/usage 不可交叉读取；吊销延迟符合承诺；不确定执行状态不会触发重复流式生成。

## 参考文档

- [Kong Gateway plugin development](https://docs.konghq.com/gateway/latest/plugin-development/)
- [Kong Go plugin server](https://docs.konghq.com/gateway/latest/plugin-development/pluginserver/)
- [Apache APISIX plugin development](https://apisix.apache.org/docs/apisix/plugin-develop/)
- [Apache APISIX external plugin](https://apisix.apache.org/docs/apisix/external-plugin/)
- [Envoy external processing filter](https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/ext_proc_filter)
- [Envoy WebAssembly extensions](https://www.envoyproxy.io/docs/envoy/latest/intro/arch_overview/advanced/wasm)
