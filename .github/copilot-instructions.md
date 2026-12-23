# Copilot Agent & PR Minimal Diff Guidelines (Go)

## 1. Core Principle: Minimal Diff
- **No Opportunistic Refactoring**: Only modify functions and lines directly related to the current issue or task. Do not rename unrelated variables, reorder functions, split unrequested packages, or alter unrelated comments.
- **Limit Scope of Changes**: Touch as few files as possible per PR. If modifying more than 3 non-test files, explicitly justify the reason in your plan or PR description.
- **Preserve Existing Style**: Strictly adhere to the existing naming conventions, error-wrapping patterns (e.g., `fmt.Errorf` vs. `errors.Wrap`), and logging formats in the current file. Do not introduce new styles.

## 2. Go Language Guardrails
- **Do Not Touch Dependencies**: Unless explicitly instructed to add a new library, **never modify `go.mod` or `go.sum`**, and do not run `go mod tidy` or `go get -u`.
- **No Global Formatting**: Only run `gofmt` or `goimports` on the specific blocks of code you modified. Never format the entire repository or untouched files.
- **Protect Exported Signatures**: Unless explicitly requested, do not alter existing exported struct fields, function signatures, or interface definitions.
- **Targeted Unit Tests Only**: Only add `*_test.go` test cases for newly added or modified logic (prefer Table-Driven Tests). Do not rewrite existing unrelated tests.

## 3. PR Delivery Standards
- **Plan Before Coding**: Before making any edits, list the target files to be modified along with a brief summary of changes for each file.
- **Self-Check Diff**: Before submitting the PR, inspect `git diff --stat` to ensure no temporary debug code, stray blank lines, or unrelated file changes are included.

## 4. Framework & Layered Architecture Constraints (Gin & gRPC)

### General Layering Rules
- **Strict Unidirectional Dependency**: Follow the `Transport (Handler / gRPC Server) -> Service (Usecase) -> Repository (DAO)` call chain. **Cross-layer calls are strictly prohibited** (e.g., never access DB or Redis clients directly inside a Gin Handler or gRPC Server).
- **Do Not Modify Global Components**: Unless explicitly requested, do not alter global Middleware, Interceptors, global error code definitions, or route registration entry points.

### Gin (HTTP) Specific Constraints
- **Keep Handlers Thin**: Gin Handlers (`*gin.Context`) must only handle request binding (`ShouldBind*`), invoking Service layer methods, and returning standardized responses. **Never write business logic inside a Handler**.
- **Backward Compatibility**: Do not change existing HTTP endpoint paths, HTTP methods, or the `json` / `binding` struct tags of existing request/response payloads.

### gRPC Specific Constraints
- **Lock Contract Files**: **Never modify any `.proto` files**, and do not manually edit or regenerate `*.pb.go` or `*_grpc.pb.go` files unless the task explicitly requires an RPC contract change.
- **Isolate Server Implementation**: Within `pb.Unimplemented*Server` methods, only perform conversions between Protobuf messages and internal domain models, invoke the Service layer, and maintain existing `codes.*` status code conventions.

## 5. Database & GORM Specific Constraints

### Schema & Migration Lock
- **No Unauthorized Schema Changes**: Unless explicitly requested, **never modify any GORM Model struct fields or their `gorm:"..."` tags** (e.g., column names, indexes, primary keys, or foreign keys).
- **No Auto-Migrations**: Never add or call `db.AutoMigrate(...)` in the codebase, and do not modify existing SQL migration files.

### Query & Transaction Safety Guardrails
- **No Unconditioned Writes**: All `Update`, `Updates`, and `Delete` operations **must explicitly include a `Where` clause**. Never rely on implicit model primary keys or write logic that could trigger full-table updates/deletes.
- **Propagate Context**: All database queries must propagate the request context via `db.WithContext(ctx)`. Never use a bare `db` instance without context.
- **Follow Existing Query Patterns**: Strictly follow the existing query-building conventions in the Repository layer (e.g., `Scopes`, `gorm.ErrRecordNotFound` mapping). Do not mix raw SQL (`db.Raw`) with chained GORM methods in the same file.
- **Prevent N+1 & Over-Fetching**: Prefer using `Select` to specify required columns on list queries (avoid `SELECT *`), and never execute individual GORM queries inside a loop.
