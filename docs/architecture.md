# AI 网关架构设计

## 1. 目标与范围

设计一个面向多租户的 Go 独立 AI 网关，提供 OpenAI 兼容的 Chat Completions API，并统一上游模型接入、流式转发、身份与用量策略、路由和故障治理。

首版基线：

- **数据面：** 无状态 Go HTTP 服务，可横向扩容。
- **持久化：** PostgreSQL 保存租户、API Key 元数据、模型部署、路由和策略配置。
- **实时协调：** Redis 承担跨实例限流、配额预留和短期协调；不是身份或配置的唯一数据源。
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
  ├─ quota/rate-limit coordinator ───── Redis
  ├─ model catalog, routing & scheduler ─ PostgreSQL config
  ├─ provider adapters ───────────────── Model providers
  └─ usage/audit events ───────────────── PostgreSQL / telemetry
```

处理顺序：

1. 校验请求大小、JSON、必需字段及 `model`；生成/透传网关 request ID。
2. 验证 Bearer API Key，解析 tenant、角色、权限和 key 状态。
3. 解析租户可见的逻辑模型与策略；拒绝无权限模型，不向其他租户暴露模型目录。
4. 预估输入 token，原子预留 RPM/TPM 与配额；若策略要求，等待有界优先级队列。
5. 按模型部署选择副本与 provider adapter，建立带请求 context 的上游调用。
6. 非流式响应归一化后返回；流式响应逐个 SSE 事件转发并刷新。
7. 根据上游 usage 或明确标记的估算值结算预留，记录审计/用量事件；请求取消时释放未使用预留。

控制面可先采用 PostgreSQL 管理表和受控配置发布；数据面读取不可变的已发布快照，避免每个 token chunk 访问数据库。每个配置快照带版本号，切换配置应原子完成。

## 3. OpenAI 兼容 API 契约

### `POST /v1/chat/completions`

- 请求沿用 OpenAI Chat Completions 的核心字段：`model`、`messages`、`stream`、`temperature`、`top_p`、`max_tokens` 等。只接受明确支持的字段；未知字段按兼容性策略忽略或返回参数错误，不将网关私有字段悄悄传给任意上游。
- `stream` 缺省为 `false`。上游模型名通过租户授权的逻辑模型映射，不直接信任客户端提供的 provider 或 deployment。
- 非流式响应包含 `id`、`object`、`created`、`model`、`choices` 以及 `usage`；`usage` 的 `prompt_tokens`、`completion_tokens`、`total_tokens` 在可得时使用供应商实际值。
- 若上游没有报告 usage，网关可用版本固定的 tokenizer 估算并标记内部来源为 `estimated`；不得将估算伪装成供应商实测值。无法可靠估算时，在内部账本标记缺失并按已配置的计费策略处理。
- `GET /v1/models` 仅返回当前 key/tenant 获准使用的逻辑模型，采用兼容的 `{object:"list", data:[{id, object:"model", created, owned_by}]}` 结构。不得泄漏上游凭证、内部地址或其他租户的部署信息。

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

使用适当的 400（参数/格式错误）、401（缺少或无效凭证）、403（已认证但无权限）、404（不可见/不存在模型）、409（配额或策略冲突，若采用）、429（限流/配额）以及 502/503/504（上游/依赖故障/超时）。具体 `type`、`code` 和 HTTP 映射形成稳定契约；可附 `Retry-After` 和 request ID。错误消息不得包含密钥、上游原始敏感正文或其他租户数据。

## 4. SSE 流式转发

### HTTP 与事件行为

- 流式成功响应使用 `Content-Type: text/event-stream; charset=utf-8`、`Cache-Control: no-cache, no-transform`、`X-Accel-Buffering: no`。
- 保留上游 SSE 事件边界和顺序；按完整 SSE 帧转发，不能假设一次网络 `Read` 就对应一个 token/chunk。每写出一个已解析/规范化的事件帧即调用 flush。
- 连接建立后，若上游持续沉默，可按配置周期发送 SSE 注释心跳（如 `: keep-alive\n\n`）；心跳只防止空闲连接超时，不代表模型输出。周期必须短于所有代理/负载均衡器的 idle timeout。
- 正常结束按协议发送 `data: [DONE]\n\n`。如果客户端已收到响应头后上游失败，不能再改变 HTTP 状态；发送有文档说明的 SSE error data frame 后关闭，不伪造成功结束。代理上游原生 OpenAI 格式时应避免重复添加终止帧。
- 若请求含 `stream_options.include_usage=true`，尽可能在终止帧前发送最终 usage chunk；缺失或估算的 usage 必须按上节的来源规则处理。

### 断连、取消与资源上限

- Go handler 全程使用 `r.Context()`；客户端取消或写入失败时，立即取消上游请求、停止读取、释放并发槽及未结算预留。
- 使用 `http.ResponseController.Flush()` 或当前 Go 版本适用的 flush 能力；flush/写入错误必须被处理为连接终止，不能继续消耗上游 token。
- 配置上游连接/首字节/整体 idle timeout、最大流时长、最大并发流数、每租户并发上限和最大响应字节数。流可长于普通请求 deadline，但仍必须有明确 idle 与总时长策略。
- 对 HTTP/2 不设置非法或无意义的 `Connection` hop-by-hop 响应头；HTTP/1.1 keep-alive 由服务器和代理协商。

### 反向代理要求

所有代理层必须关闭响应缓冲和压缩变换，允许 chunk 立即转发，并将读取超时设置为高于最大允许空闲时间。以 Nginx 为例，入口 location 至少需要核对：

```nginx
proxy_buffering off;
proxy_cache off;
proxy_read_timeout 3600s;
```

同时验证 Ingress/CDN/service mesh 没有重新启用缓冲、压缩或过短 idle timeout。数值应按产品最大流时长确定，而不是直接照搬示例。部署验收要测量首 chunk 延迟、chunk 间隔、心跳穿透、客户端断连后的上游取消，而非仅验证返回了 `text/event-stream`。

## 5. 身份、密钥与租户隔离

### API Key 生命周期

- Key 使用高熵随机 secret，只在创建时展示一次；格式包含可用于查找记录的非秘密 key ID，例如 `gw_<key-id>_<secret>`。仅通过 `Authorization: Bearer` 传递，不接受 URL query 中的密钥。
- PostgreSQL 保存 key ID、tenant ID、状态、权限/角色、有效期、创建/轮换/吊销时间和 secret 的 HMAC-SHA-256 verifier；HMAC pepper 独立保存在 KMS/secret manager。比较 verifier 使用 constant-time compare。数据库和日志中均不存明文 key。
- 签发时授予最小权限和可选模型范围；轮换支持短暂的新旧 key 重叠，完成客户端迁移后吊销旧 key。吊销后拒绝新请求；在途请求按明确的策略完成或取消。
- 对 key 元数据设置短期正向缓存，并用 Redis 失效通知降低吊销延迟；缓存最大陈旧时间必须有硬上限并在文档/API 中说明。若要求严格即时吊销，则认证路径必须进行同步权威检查，不能依赖异步缓存失效。

### HMAC、RBAC 与租户边界

- HMAC 用于 verifier，不将它误当作请求签名或重放保护。若需要签名认证，应另定义 canonical request（method/path/body hash/timestamp/nonce）、时钟偏差和 nonce 防重放存储，不与 Bearer API Key 混为一谈。
- RBAC 至少区分 tenant admin、key manager、model operator、usage reader 等控制面角色；数据面 key 权限进一步限定模型、速率、token 预算和并发。
- 所有持久化对象带 `tenant_id`，查询必须显式注入 tenant 范围；PostgreSQL 可再用 Row-Level Security 作纵深防御。缓存 key、队列项、用量聚合、审计和导出均按 tenant 命名空间隔离。
- Provider 凭证只保存 secret manager 引用；权限校验失败、模型不存在和模型对该租户不可见的响应需避免形成跨租户枚举 oracle。
- 日志和 trace 对 Authorization、prompt/response 内容及敏感用户标识默认脱敏；prompt 记录需有独立授权、保留期限和审计策略。

## 6. 流量治理与熔断

### 分布式限流与配额

- 每个策略同时可约束 tenant、API Key、逻辑模型和全局 provider deployment，维度由策略配置决定。
- RPM 使用 Redis 原子令牌桶（容量控制 burst、按时间补充），需要严格滚动窗口语义的套餐可另用滑动窗口计数。TPM 在接收请求时按 tokenizer/请求大小预估并原子预留；完成后用实际 usage 结算差额，取消/失败时按供应商是否计费的规则结算。
- Redis Lua 脚本或等价事务保证令牌检查、扣减、预留和过期清理原子完成。Redis Cluster 下相关 key 使用一致 hash tag；限流 key 有 TTL，避免无限增长。
- 周期配额（天/月）采用带过期的 Redis 实时计数，结合持久化 usage ledger 对账。应定义账本延迟、迟到 usage、供应商账单差异和超额补偿行为。
- Redis 不可用时默认对受 RPM/TPM/花费约束的请求 **fail closed** 并返回可重试的 503；不可静默退化为各实例独立额度，否则会突破租户预算。若业务需要降级放行，必须由运维显式配置风险上限。

### 优先级与背压

- 队列仅用于受控的短时排队；按 tenant 做公平调度，使用有限队列深度和请求 deadline，拒绝时返回 429/503 与建议重试时间。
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

建议的持久对象包括 `tenants`、`api_keys`、`roles/permissions`、`logical_models`、`deployments`、`routing_policies`、`quotas`、`usage_ledger` 和 `audit_events`。实际 schema 和迁移不属于本阶段。

- PostgreSQL 保存权威配置和审计/账本；配置变更走校验、版本化、发布和回滚流程。
- Redis 保存短期限流桶、token 预留、短期 key 缓存/失效信号和可选排队状态；设置 ACL、TLS、独立命名空间及内存/淘汰策略。生产限额不可因普通 cache eviction 而无声丢失。
- Provider 调用设置连接池、TLS 校验、连接/首字节/idle timeout、响应体上限和并发上限；凭证通过 secret manager 注入。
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
3. 建立 Redis 原子 RPM/TPM 预留/结算以及 PostgreSQL usage ledger，并验证 Redis 故障策略。
4. 完成 SSE 逐帧转发、反向代理配置、断连取消、超时和并发背压的集成验证。
5. 加入 weighted routing、最少在途修正、熔断、受控故障切换与安全重试。
6. 对 Kong/APISIX/Envoy 中实际部署的一种做流式 PoC，再决定是否需要插件及其职责。

上线门槛应包含：流量压测下首 chunk 与 chunk 间隔可控；断连会取消 provider 请求；两个以上网关实例共享额度且不会超发；租户间 key/模型/usage 不可交叉读取；吊销延迟符合承诺；故障与不确定执行状态不会触发重复流式生成。

## 参考文档

- [Kong Gateway plugin development](https://docs.konghq.com/gateway/latest/plugin-development/)
- [Kong Go plugin server](https://docs.konghq.com/gateway/latest/plugin-development/pluginserver/)
- [Apache APISIX plugin development](https://apisix.apache.org/docs/apisix/plugin-develop/)
- [Apache APISIX external plugin](https://apisix.apache.org/docs/apisix/external-plugin/)
- [Envoy external processing filter](https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/ext_proc_filter)
- [Envoy WebAssembly extensions](https://www.envoyproxy.io/docs/envoy/latest/intro/arch_overview/advanced/wasm)
