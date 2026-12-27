# AI Gateway Architecture

## 1. Goals and Scope

Design a standalone, multi-tenant Go AI gateway that provides an OpenAI-compatible Chat Completions API and unifies upstream model integration, streaming proxying, identity and usage policies, routing, and failure management.

Initial baseline:

- **Data plane:** Stateless Go HTTP service that can scale horizontally.
- **Persistence:** PostgreSQL stores tenant, API key metadata, model deployment, routing, and policy configuration.
- **Real-time coordination:** Redis handles cross-instance RPM/TPM rate limiting and short-lived coordination. Strict spend/period hard quotas are guaranteed by persistent reservations in PostgreSQL.
- **Edge proxy:** Kong, APISIX, or Envoy is optional; it handles TLS, network ingress, and generic edge policies, while the gateway handles AI semantics.
- **Initial protocols:** `POST /v1/chat/completions` and `GET /v1/models`; support both non-streaming JSON and SSE streaming responses.

This document does not cover implementation, database migrations, or deployment files. Provider-specific protocols are isolated behind provider adapters. The actual supported providers and parameters should be determined separately.

## 2. Components and Request Lifecycle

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

Request processing order:

1. Validate request body size, JSON, required fields, and `model`; reject bodies larger than the configured `GATEWAY_MAX_REQUEST_BODY_BYTES` (default 1 MiB), generate a gateway request ID, and do not trust client-supplied tenant identity.
2. Validate the Bearer API key and resolve the tenant, roles, permissions, and key status.
3. Resolve the logical models and policies visible to the tenant; reject unauthorized models and do not expose other tenants' model catalogs.
4. Atomically check RPM through Redis, then enter a bounded instance-local admission/priority queue. Check context/deadline while queued and do not reserve spend in advance.
5. After dequeueing, check/reserve TPM in Redis and create an idempotent, persistent maximum-cost reservation for strict spend/period quotas in a PostgreSQL transaction.
6. Select a replica and provider adapter for the model deployment, then make an upstream call with the request context. Only access provider endpoints configured by management.
7. Normalize and return non-streaming responses; forward streaming responses as SSE frames through a single writer and flush them.
8. Settle actual usage idempotently in the persistent ledger and release the unused reservation. If execution status is unknown, retain the reservation and reconcile it; never release it solely because the request was canceled or the process restarted.

The control plane can initially use PostgreSQL management tables and controlled configuration publishing. The data plane reads immutable published snapshots to avoid database access for every token chunk. Each configuration snapshot has a version number, and configuration switching should be atomic.

## 3. OpenAI-Compatible API Contract

### `POST /v1/chat/completions`

The initial compatibility scope must be maintained as an explicit capability matrix. “OpenAI-compatible” does not mean that every API is supported:

| Capability | Initial contract |
| --- | --- |
| Text `messages`, `model`, `stream`, and common sampling parameters | Support non-empty `model` and `messages`, text-only message content, and `stream` (default `false`). Validate `temperature` in [0, 2], `top_p` in [0, 1], positive `n` and output token limits, `stop` as a string or up to four strings, penalties in [-2, 2], and `logit_bias` values in [-100, 100]. Apply additional model-specific capability checks before dispatch. |
| `tools` / `tool_choice` (function calling) | Supported; validate schemas, normalize non-streaming `tool_calls` and streaming `delta.tool_calls`, and preserve `finish_reason`; the gateway only forwards tool calls and does not execute client tools |
| `response_format` | Support `json_object` and constrained `json_schema` only for deployments that declare support |
| Output token limit | Prefer `max_completion_tokens`; explicitly support the `max_tokens` alias for compatible models and reject requests that set both |
| `stream_options.include_usage` | When supported, send the final usage chunk before the terminal frame; upstreams are not guaranteed to provide measured usage |
| Image, audio, video, and other multimodal fields | Not supported initially; return a clear parameter error rather than silently dropping or incorrectly translating them |

Fields, constraints, and error mappings should be versioned for compatibility and covered by contract tests against the target OpenAI SDK. Apply a consistent policy to unknown/unsupported fields (recommended: 400 `unsupported_parameter`); never silently pass gateway-private fields to arbitrary upstreams. `stream` defaults to `false`; clients can specify only a logical model, while the upstream provider/deployment is selected through a tenant-authorized mapping.

Normalize non-streaming responses for `id`, `object`, `created`, `model`, `choices`, `finish_reason`, tool calls, and `usage`. Normalize streaming responses for `choices[].delta`, tool-call deltas, the finish chunk, and the terminal marker. Expose only features actually supported upstream and verified for compatibility.

At minimum, `usage` defines `prompt_tokens`, `completion_tokens`, and `total_tokens`. Optional fields such as `prompt_tokens_details.cached_tokens` and `completion_tokens_details.reasoning_tokens` are returned only when provided by the upstream or precisely derivable. Estimated tokens must record the tokenizer/version and an `estimated` source; they must not be represented as provider-measured values. If usage cannot be estimated reliably, mark it as missing in the ledger. Hard-quota reservations must use a validated conservative upper bound, enforced output limits, and a versioned price table. If no reliable upper bound can be provided, do not claim an absolute hard cap on the provider's final bill.

`GET /v1/models` returns only logical models authorized for the current key/tenant, using the compatible `{object:"list", data:[{id, object:"model", created, owned_by}]}` structure. Never expose upstream credentials, internal addresses, or deployment information belonging to other tenants.

### Error Format

Before response headers have been sent, use an HTTP status code and a stable JSON structure:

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

Use appropriate status codes: 400 (invalid parameters/format), 401 (missing or invalid credentials), 403 (authenticated but unauthorized), 404 (invisible/nonexistent model), 413 (request body too large), 429 (tenant rate limit/hard quota), and 502/503/504 (upstream or dependency failure/timeout). Do not misreport a provider's 429 as a tenant rate limit; map it to a distinguishable upstream error (usually 503), and forward a retry hint only when an explicit `Retry-After` is available. Map provider credential errors to gateway upstream failures rather than client 401s. The specific `type`, `code`, and HTTP mapping form a stable contract. Error messages must not contain keys, sensitive raw upstream bodies, or data belonging to other tenants.

The initial stable mappings are:

| HTTP status | `type` | `code` |
| --- | --- | --- |
| 400 | `invalid_request_error` | `invalid_json`, `invalid_content_type`, `invalid_parameter`, `missing_required_parameter`, `unsupported_parameter` |
| 401 | `authentication_error` | `missing_api_key`, `invalid_api_key` |
| 403 | `permission_error` | `permission_denied` |
| 404 | `invalid_request_error` | `model_not_found` |
| 413 | `invalid_request_error` | `request_too_large` |
| 429 | `rate_limit_error` | `tenant_rpm_exceeded`, `tenant_tpm_exceeded`, `tenant_hard_quota_exceeded` |
| 500 | `server_error` | `internal_error` |
| 502 | `server_error` | `upstream_error` |
| 503 | `server_error` | `upstream_rate_limited`, `upstream_unavailable`, `dependency_unavailable` |
| 504 | `server_error` | `upstream_timeout` |

The response message is selected by the gateway from the mapped code; untrusted provider error text is not returned. Include `Retry-After` only when a valid explicit retry value is available.

## 4. SSE Streaming Proxy

### HTTP and Event Behavior

- Successful streaming responses use `Content-Type: text/event-stream; charset=utf-8`, `Cache-Control: no-cache, no-transform`, and `X-Accel-Buffering: no`.
- Provider adapters convert vendor events to the gateway's OpenAI chunk contract. Pass through events only when the upstream itself has been verified to conform to that contract. Incremental parsing must support CRLF, multiple `data:` lines, comments/heartbeats, and arbitrary network chunking; set maximum line/event sizes and reject malformed or oversized events.
- Do not assume that a network `Read` corresponds to one token/chunk. Write and flush each complete normalized SSE frame as soon as it is available. A single writer serializes events and heartbeats to prevent interleaved frames.
- Commit the downstream `200 text/event-stream` only after receiving and validating upstream response headers. Provider errors before that point still return JSON/HTTP errors. Bound startup time; after response commitment, send errors in a fixed format such as `data: {"error":{"message":"…","type":"…","code":"…"}}\n\n` and close without fabricating `[DONE]`.
- On successful upstream completion, send `data: [DONE]\n\n` once. If the request contains `stream_options.include_usage=true`, send a final usage chunk before the terminal frame when possible; the adapter is responsible for deduplicating upstream terminal markers.
- Send comment heartbeats (for example, `: keep-alive\n\n`) only after the upstream has confirmed that it accepted the stream. The heartbeat interval must be shorter than the proxy/load balancer idle timeout. Heartbeats must not reset the total request duration or masquerade as model output.

### Disconnects, Cancellation, and Resource Limits

- Use `r.Context()` throughout the Go handler. On context cancellation or write/flush failure, cancel the upstream request and stop reading. Disconnect detection depends on transport and buffering and is not instantaneous; check for cancellation in every write/read loop.
- Use `http.ResponseController.Flush()` or the flush capability corresponding to the selected Go version. A write error means the downstream cannot be written to further; do not continue consuming upstream tokens. A client disconnect does not necessarily stop provider billing.
- Separate deadlines for upstream connection, time to first byte, in-stream idle, and total duration. Set maximum request/event/response byte sizes, maximum concurrent streams, and per-tenant concurrency limits. Before releasing limits, settle the reservation using actual usage or account for uncertain usage.
- Do not set invalid or meaningless `Connection` hop-by-hop response headers for HTTP/2. HTTP/1.1 keep-alive is negotiated by the server and proxy.

### Reverse Proxy Requirements

All proxy layers must disable response buffering and compression/transformation, allow chunks to be forwarded immediately, and set read timeouts higher than the maximum permitted idle time. For Nginx, at minimum verify the ingress location has:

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

`proxy_read_timeout` is an inactivity timeout between reads from the gateway, so keep it above the configured stream idle timeout (30s by default) and heartbeat interval (15s by default). The example 6m also exceeds the default 5m total stream limit. For other limits, set it above the configured total duration with operational margin. `gzip off` disables Nginx compression at this location; configure equivalent compression exclusions in other proxy layers. Do not enable `proxy_ignore_headers X-Accel-Buffering` for this route.

Run `go test ./internal/transport/http -run TestReverseProxySSE -count=1` to verify chunk visibility and disconnect cancellation through Go's HTTP reverse proxy. Also verify that deployed Ingress/CDN/service mesh layers have not re-enabled buffering, compression, or an overly short idle timeout. Deployment acceptance should measure time to first chunk, inter-chunk intervals, heartbeat traversal, and upstream cancellation after client disconnect, not merely verify that `text/event-stream` is returned.

## 5. Identity, Keys, and Tenant Isolation

### API Key Lifecycle

- Generate high-entropy random secrets and display each key only once at creation. Use a format with a non-secret key ID for record lookup, for example `gw_<key-id>_<secret>`. Pass keys only through `Authorization: Bearer`; do not accept them in URL queries.
- PostgreSQL stores the key ID, tenant ID, status, permissions/roles, expiration, creation/rotation/revocation timestamps, and an HMAC-SHA-256 verifier of the secret. Keep the HMAC pepper separately in a KMS/secret manager. Compare verifiers in constant time. Never store plaintext keys in the database or logs.
- Grant least privilege and optional model scopes at issuance. Support a short overlap between old and new keys during rotation, then revoke the old key after client migration. Reject new requests after revocation; complete or cancel in-flight requests according to an explicit policy.
- Apply a short-lived positive cache to key metadata and use Redis invalidation notifications to reduce revocation latency. The maximum cache staleness must have a hard bound and be documented in the API/docs. Recheck PostgreSQL after cache expiry; if the database is unavailable, fail authentication closed and return a dependency failure rather than continuing to trust a stale active status. If immediate revocation is required, perform a synchronous authoritative check on the authentication path; do not rely on asynchronous cache invalidation.

The initial lifecycle service in `internal/auth` generates a 128-bit key ID and a 256-bit secret, stores only an HMAC-SHA-256 verifier, and returns the complete key only from issuance or rotation. Its positive-cache TTL is configured at construction and cannot exceed 30 seconds. A cache miss or expiry requires an authoritative store read; store errors fail authentication closed. Rotation is one atomic store operation that creates the replacement and gives the old key a bounded `ValidUntil`; revocation invalidates the local cache immediately. A multi-replica store adapter should publish invalidations (for example, through Redis) while retaining the 30-second hard staleness bound. Authentication snapshots are valid for the lifetime of the request, so revocation blocks subsequent authentications and does not cancel already-authenticated in-flight requests. PostgreSQL and Redis adapters and the administrative HTTP API are separate integrations.

### HMAC, RBAC, and Tenant Boundaries

- Use HMAC for the verifier; do not mistake it for request signing or replay protection. If signed authentication is needed, separately define a canonical request (method/path/body hash/timestamp/nonce), clock skew, and nonce replay-prevention storage. Do not conflate it with Bearer API keys.
- At minimum, RBAC distinguishes control-plane roles such as tenant admin, key manager, model operator, and usage reader. Data-plane key permissions further constrain models, rate, token budget, and concurrency.
- Give all persisted objects a `tenant_id` and explicitly scope queries by tenant. PostgreSQL Row-Level Security can provide defense in depth. Namespace cache keys, queue items, usage aggregates, audit records, and exports by tenant as well.
- Store provider credentials only as secret-manager references. Responses to permission failures, nonexistent models, and models invisible to a tenant must avoid creating a cross-tenant enumeration oracle.
- Redact Authorization, prompt/response content, and sensitive user identifiers from logs and traces by default. Prompt logging requires separate authorization, retention periods, and audit policies.

## 6. Traffic Governance and Circuit Breaking

### Distributed Rate Limits and Strict Quotas

- Each policy can constrain tenant, API key, logical model, and global provider deployment; policy configuration determines the dimensions.
- **Rate limits:** Use Redis Lua or an equivalent atomic operation for RPM/TPM token buckets; use a sliding window for rules that require a strict rolling window. Check/debit RPM before enqueueing. When dequeued and about to call the provider, reserve TPM window quota based on a conservative input estimate and the allowed maximum output; adjust to actual usage on completion, and release the reservation if canceled before the call. Make TPM reservations idempotent by request ID. If a subsequent PostgreSQL hard-quota reservation fails, compensate by releasing the TPM reservation; do not release it merely due to a timeout after the provider has accepted the request. TPM is a processing rate within a window, not a spend quota. If no output limit is provided, use the maximum configured by the tenant/model policy. When Redis fails, restricted requests fail closed by default with 503; instance-local fallback is allowed only as an explicitly marked degradation mode with a bounded overshoot.
- **Hard spend/period quotas:** PostgreSQL is the authoritative ledger. Before each potentially billable upstream call, transactionally create a persistent reservation with a unique request ID and atomically check `settled + reserved + this maximum cost <= quota`; use row locks or conditional updates to prevent concurrent overspend. The maximum cost must be based on a validated conservative upper bound for input tokens, an enforced maximum output token count, and a versioned price table. Do not claim hard spend-quota protection for requests without a reliable upper bound.
- “Hard quota” here guarantees that the gateway's billing ledger does not exceed the reservation boundary. If the provider may bill according to rules that exceed the gateway's bound, reconcile the final provider bill and configure a safety margin or provider-side spending limit. Without a provider hard limit, do not promise an absolute cap on the provider invoice.
- On completion, idempotently record actual usage/cost with the same request ID and release unused reservation. If actual usage exceeds the reservation, record a ledger invariant violation, freeze further hard-quota admission for that tenant, and alert; do not silently discard the difference. If client idempotency keys are supported, store them scoped by tenant and validate that the request body matches. They do not replace provider idempotency guarantees and do not make streaming responses safe to replay. If the process crashes, the database is temporarily unavailable, or provider execution status is unknown, retain the reservation; settle or release it only after reconciling provider usage/billing. Never automatically return potentially consumed quota merely because a TTL expires.
- Use a transactional outbox or equivalent replayable mechanism to send persistent ledger events to analytics/audit systems; consumers must be idempotent by request ID. Provider execution and the local database cannot form a distributed atomic transaction, so define a manual/automated reconciliation process for unknown states and billing discrepancies.
- When PostgreSQL is unavailable, reject new hard-quota requests; settlement writes for existing requests can be retried subject to their persisted reservation limits. Redis failover may lose acknowledged rate-limit counters, so Redis token buckets provide rate protection only within a configured accuracy and do not guarantee zero overshoot during failover. If RPM/TPM must also never be exceeded, include those limits in strongly consistent persistent admission control.

### Priority and Backpressure

- The initial queue runs bounded on each gateway instance, can schedule fairly by tenant locally, and can select by priority. When requests are load-balanced across replicas, it does not guarantee global fairness, global priority ordering, or cross-instance queue length. If these become hard requirements, build a centralized scheduler with lease, cancellation, backpressure, and failure-recovery semantics; do not call a normal Redis list a globally fair queue.
- Use a finite queue depth and request deadlines; reject with 429/503 and a suggested retry time. Remove canceled or timed-out waiters promptly. Do not occupy provider concurrency slots or hold spend reservations while waiting in the queue.
- Higher priority must not bypass hard safety limits. Set per-tenant maximum queue and concurrency sizes to prevent a single tenant from consuming all memory/upstream connections.
- Queue streaming requests only before generation begins; once an upstream call starts, it occupies a concurrency slot. For versions whose queue does not yet provide strict fairness/cancellation, return an overload error for latency-sensitive requests rather than queueing indefinitely.

### Circuit Breaking and Fallback

- Track connection failures, timeouts, 5xx, and rate-limit errors per provider deployment. Use closed, open, and half-open states with probe requests, and configure thresholds/recovery windows by error type.
- The initial circuit breaker can be maintained locally per instance, with health checks and the router quickly avoiding unhealthy replicas. This is best effort, not an accurate global quota. If globally coordinated circuit breaking is required, evaluate the complexity and dependency-failure risk of Redis coordination.
- Fail over only to explicitly configured backup deployments that satisfy data residency, model capability, tenant permission, and budget constraints. Do not automatically downgrade requests to models with different capabilities/security policies.

## 7. Model Routing, Load Balancing, and Retries

### Routing Decisions

1. Resolve the logical model to the set of deployments allowed for the tenant and their capability constraints.
2. Filter candidates by availability, region/data residency, context length, tool-calling/multimodal capabilities, and policy.
3. Assign baseline traffic across remaining replicas with weighted round-robin; use smooth weighted round-robin when the candidate set is large or weights change frequently.
4. Subject to tenant concurrency and deployment capacity, use the fewest in-flight requests as a load adjustment. In-flight counts are short-lived, instance-local state and must be combined with overload protection; do not treat them as exact global counts.
5. For models that support affinity, use salted consistent hashing/weighted rendezvous on `tenant_id + model + user/session affinity` and set an affinity TTL. If there is an explicit KV-cache key API, prefer the provider's cache-aware signal.

Session hashing alone cannot guarantee a hit in the upstream KV cache: the cache may be managed internally by the provider, shared across replicas, or evicted at any time. Affinity is only a soft hint; health, capacity, and authorization take precedence.

### Failover and Retries

- Provider adapters classify errors as “definitely not sent/not received,” “explicitly rejected and not executed” (such as some 429s), or “execution status uncertain.” Retry/fail over within bounds only when there is evidence that execution did not occur; avoid duplicate generation and billing.
- Never retry a streaming request after the first downstream byte has been sent. Even if no chunk has been sent to the client, do not blindly retry if the upstream may have accepted the request and execution status is unknown. Failover before response headers are sent must still satisfy error classification, retry budget, deadline, circuit-breaker, and idempotency conditions.
- Non-streaming requests can also have billing side effects; by default, do not automatically retry when execution status is uncertain. If the provider supports idempotency keys, use a stable gateway request ID and follow that provider's idempotency guarantees and validity period.
- Use an overall retry budget and exponential backoff/jitter. Respect upstream `Retry-After`; do not retry client 4xx, authentication errors, or policy rejections. Record the deployment, reason, and cost association for each attempt, but never record keys or prompts.

## 8. Data and Operational Boundaries

Suggested persistent objects include `tenants`, `api_keys`, `roles/permissions`, `logical_models`, `deployments`, `routing_policies`, `quotas`, `quota_reservations`, `usage_ledger`, `audit_events`, and `outbox`. The actual schema and migrations are out of scope for this phase.

- PostgreSQL stores authoritative configuration, hard-quota reservations, audit records, and the usage ledger. Configuration changes follow validation, versioning, publishing, and rollback procedures. Define HA, backup/recovery, RPO/RTO, connection-pool capacity, and admission/settlement behavior during database failures.
- Redis stores short-lived rate-limit buckets, short-lived key caches/invalidation signals, and optional coordination state; it is not a strict spend ledger. Configure ACLs, TLS, separate namespaces, eviction policies, and failover tests. Loss of rate-limit state must be monitored and must not be described as preserving strict hard quotas.
- When using a connection pool, set tenant context (for example, with `SET LOCAL`) transaction-locally within the same database transaction to prevent a reused connection from retaining the previous request's tenant identity. RLS is defense in depth; application queries must still explicitly include tenant conditions.
- Configure provider-call connection pools, TLS verification, connection/first-byte/idle timeouts, response-body limits, and concurrency limits. Inject credentials through a secret manager.
- Provider endpoints must come only from controlled management configuration; the data plane must not accept client-supplied URLs, arbitrary hosts, or redirect targets. Enforce egress allowlists/DNS/IP checks and network policies to prevent SSRF, cloud metadata access, and redirect bypasses.
- Separate the control plane from the data plane. Use a dedicated management API or controlled configuration workflow for tenant, RBAC, model deployment, key issuance/rotation/revocation, and quota changes. Administrators authenticate with enterprise identity/OIDC or equivalent strong authentication; record every change as a tamper-evident audit event. Control-plane credentials must not be reused as data-plane API keys.
- Deploy multiple stateless Go replicas; distinguish liveness from dependency readiness in health checks. Keep configuration versions compatible during rolling releases. Metric labels must not include keys, raw tenant identifiers, or high-cardinality request IDs.
- Required metrics include request/error rate, time to first byte and end-to-end latency, active streams, disconnect cancellations, Redis/PostgreSQL latency, RPM/TPM rejections, reservation-versus-actual token differences, deployment health, and retry counts. Propagate request IDs and upstream attempt IDs in traces.

## 9. Kong, APISIX, and Envoy Integration Comparison

| Component | Main extension path | Logic suitable for the edge layer | Considerations |
| --- | --- | --- | --- |
| Kong Gateway | Lua plugins/PDK; also an external Go plugin server extension path | TLS, generic authentication, coarse-grained routing, ingress rate limiting | Measure plugin lifecycle and response-filter behavior; disable buffering/aggregation of SSE response bodies |
| Apache APISIX | Lua plugins; External Plugin Runner supports external-process extensions (including multilingual implementation paths) | TLS, generic plugin policies, basic routing and observability | External runners introduce IPC/process deployment boundaries; verify runner features and streaming compatibility for each version |
| Envoy | C++ HTTP filters, Wasm filters, external processing via `ext_proc` | L4/L7 ingress, policy filtering, unified service-mesh governance | `ext_proc` body-buffering modes may break streaming; configure per-chunk processing and verify backpressure, cancellation, and timeouts |

**Recommendation:** Keep the AI gateway as an independent Go service that centrally implements OpenAI protocol adaptation, model-semantic routing, usage settlement, and SSE forwarding. The edge gateway handles TLS, network ACLs, generic rate limiting/logging, and optional coarse-grained authentication. Avoid duplicating provider credentials or complex usage-billing logic across multiple plugins. If the deployment environment requires plugins, keep them as thin adapters to the independent gateway and run an end-to-end PoC for connection pooling, fail-closed behavior, and streaming.

Before selecting a product, pin the specific product/version and verify its plugin API, external-processing semantics, license, operational model, and SSE behavior. The table compares architectural approaches; it is not a version-compatibility guarantee.

## 10. Suggested Rollout and Acceptance Criteria

1. Determine the OpenAI-compatible field scope, error mappings, usage sources, and target providers.
2. Implement the protocol and provider adapters, request IDs, basic authentication, and tenant model authorization.
3. Establish atomic Redis RPM/TPM rate limiting and PostgreSQL hard-quota reservation/settlement, then verify Redis failure behavior.
4. Complete integration validation for frame-by-frame SSE forwarding, reverse-proxy configuration, disconnect cancellation, timeouts, and concurrent backpressure.
5. Add weighted routing, least-in-flight adjustments, circuit breaking, controlled failover, and safe retries.
6. Run a streaming PoC with the actual deployment choice among Kong/APISIX/Envoy, then decide whether plugins are needed and define their responsibilities.

Release gates should include: contract tests for tools, JSON output, and usage against the target OpenAI SDK; controlled time-to-first-chunk and inter-chunk intervals under load; tests for fragmented/multi-line SSE, disconnect cancellation, upstream startup errors, and downstream write failures; shared rate limiting across at least two gateway instances; assurance that concurrent hard-quota reservations, process crashes, and PostgreSQL/Redis failovers do not breach the hard spend limit; no tenant-context leakage with pooled connections/RLS; provider endpoints cannot be manipulated by clients; keys/models/usage cannot be read across tenants; revocation latency meets its commitment; and unknown execution status does not trigger duplicate streaming generation.

## References

- [Kong Gateway plugin development](https://docs.konghq.com/gateway/latest/plugin-development/)
- [Kong Go plugin server](https://docs.konghq.com/gateway/latest/plugin-development/pluginserver/)
- [Apache APISIX plugin development](https://apisix.apache.org/docs/apisix/plugin-develop/)
- [Apache APISIX external plugin](https://apisix.apache.org/docs/apisix/external-plugin/)
- [Envoy external processing filter](https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/ext_proc_filter)
- [Envoy WebAssembly extensions](https://www.envoyproxy.io/docs/envoy/latest/intro/arch_overview/advanced/wasm)
