# AI Gateway

AI Gateway is a design project for a multi-tenant Go AI gateway. It aims to provide a unified, OpenAI-compatible model interface and handle upstream provider integration, streaming responses, authentication, traffic governance, routing, and failure management.

> The HTTP runtime currently provides health checks and the validated Chat Completions request boundary. Authentication, rate limiting, and provider execution are not yet integrated.

## Goals

- Provide an OpenAI-compatible API for text chat and tool-calling use cases.
- Support tenant-scoped API keys, RBAC, and model access controls.
- Normalize requests and responses across model providers.
- Support JSON and Server-Sent Events (SSE) streaming.
- Improve reliability and cost control with rate limits, quotas, circuit breakers, and retries.
- Support stateless horizontal scaling, using PostgreSQL for configuration and billing ledgers and Redis for short-lived coordination.

## Initial API Scope

- `POST /v1/chat/completions`
- `GET /v1/models`
- Text messages, common sampling parameters, and streaming responses.
- Normalized tool-calling support; the gateway forwards tool calls but does not execute client tools.
- Multimodal fields such as images, audio, and video are not supported initially.

See the architecture documents for specific field constraints, error formats, streaming behavior, and disconnect handling.

## Key Capabilities

- **Unified provider integration:** Isolate provider-specific protocols behind adapters.
- **Tenant isolation:** Scope API keys, RBAC, model permissions, and quotas by tenant.
- **Traffic governance:** Use Redis for distributed RPM/TPM rate limits and PostgreSQL reservations for hard quotas.
- **Model routing:** Select deployments based on capabilities, region, health, capacity, and weight.
- **Failure handling:** Distinguish confirmed failures from uncertain execution states to avoid unsafe retries.
- **Observability:** Track latency, traffic, rate limits, quotas, disconnects, and upstream retries.

## Architecture Documentation

- [中文架构设计](docs/architecture_zh.md)
- [English Architecture](docs/architecture.md)

The documents cover request processing, the OpenAI-compatible contract, SSE proxying, tenant isolation, rate limits and quotas, routing and retries, data boundaries, and edge proxy integration.

## HTTP Runtime

The HTTP transport uses Gin and is organized under `internal/transport/http`.

Run the gateway with:

```bash
go run ./cmd/gateway
```

Server settings:

| Environment variable | Default | Description |
| --- | --- | --- |
| `GATEWAY_ADDR` | `:8080` | HTTP listen address in `host:port` format |
| `GATEWAY_SHUTDOWN_TIMEOUT` | `30s` | Maximum duration to drain in-flight requests during shutdown |
| `GATEWAY_MAX_REQUEST_BODY_BYTES` | `1048576` | Maximum accepted request body size in bytes |
| `GATEWAY_READ_TIMEOUT` | `30s` | Maximum duration for reading the entire request |
| `GATEWAY_WRITE_TIMEOUT` | `30s` | Maximum duration for writing the response |
| `GATEWAY_IDLE_TIMEOUT` | `60s` | Maximum duration to wait for the next keep-alive request |
| `GATEWAY_READ_HEADER_TIMEOUT` | `5s` | Maximum duration for reading request headers |
| `GATEWAY_MAX_HEADER_BYTES` | `1048576` | Maximum accepted request header size in bytes |
| `GATEWAY_UPSTREAM_CONNECT_TIMEOUT` | `10s` | Maximum duration for starting an upstream stream |
| `GATEWAY_STREAM_FIRST_BYTE_TIMEOUT` | `30s` | Maximum duration to receive the first upstream stream event |
| `GATEWAY_STREAM_IDLE_TIMEOUT` | `30s` | Maximum duration between upstream stream events |
| `GATEWAY_STREAM_TOTAL_TIMEOUT` | `5m` | Maximum duration of one streaming response |
| `GATEWAY_MAX_STREAM_RESPONSE_BYTES` | `16777216` | Maximum downstream SSE response size in bytes |
| `GATEWAY_MAX_CONCURRENT_STREAMS` | `128` | Maximum concurrent streaming responses |
| `GATEWAY_OIDC_ISSUER` | unset | OIDC issuer URL for administrator login; configure with audience and redirect URL |
| `GATEWAY_OIDC_AUDIENCE` | unset | OIDC client ID and required administrator token audience |
| `GATEWAY_OIDC_REDIRECT_URL` | unset | Registered callback URL, normally `https://<gateway>/admin/v1/auth/callback` |
| `GATEWAY_OIDC_SPA_CALLBACK_URL` | unset | Fixed SPA callback URL for OIDC success and failure redirects; required when OIDC is enabled and its origin is the only origin allowed for credentialed admin CORS |
| `GATEWAY_OIDC_SUBJECT_CLAIM` | `sub` | Verified claim used as administrator subject |
| `GATEWAY_OIDC_TENANT_CLAIM` | `tenant_id` | Verified claim used as administrator tenant ID |
| `GATEWAY_OIDC_ROLES_CLAIM` | `roles` | Verified claim containing gateway administrator roles |
| `GATEWAY_REDIS_URL` | unset | Redis URL (`redis://` or `rediss://`) used for shared OIDC login transactions and administrator sessions; required when OIDC is enabled |

Endpoints:

- `GET /healthz`: liveness check; remains successful while the process is running.
- `GET /readyz`: readiness check; returns `503` once shutdown starts or while any explicitly registered dependency is unavailable. Register dependencies with `Server.RegisterDependency(name)` and update them with `Server.SetDependencyReady(name, ready)`; a newly registered dependency starts unavailable.
- `POST /v1/chat/completions`: validates the documented initial request fields and returns a stable JSON error when validation fails. Requests cannot be completed until a chat completion executor is configured.
- `GET /v1/models`: returns the OpenAI-compatible model-list shape for the authenticated tenant and API key. The response contains only logical models allowed by the key's model scope.
- `GET /admin/v1/auth/login` and `/admin/v1/auth/callback`: start OIDC authorization code login with PKCE. The callback sets an `HttpOnly`, `Secure`, `SameSite=Lax` session cookie and redirects with `303` to the fixed `GATEWAY_OIDC_SPA_CALLBACK_URL`; failures redirect there with only `error=oidc_callback_failed`. `GET /admin/v1/auth/session` returns the authenticated administrator's `subject`, `tenant_id`, and `roles`, or `401` when the credential is missing or invalid. Credentialed cross-origin admin requests are allowed only from the configured SPA origin. `POST /admin/v1/auth/logout` revokes the server-side session and clears the cookie. Administrator APIs accept that cookie or an OIDC JWT supplied as `Authorization: Bearer <jwt>`; logout does not revoke stateless bearer tokens.

On `SIGINT` or `SIGTERM`, the server stops accepting new connections and drains in-flight requests within `GATEWAY_SHUTDOWN_TIMEOUT`.
