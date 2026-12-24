# Copilot Agent & PR Minimal Diff Guidelines (Go)

## 1. Core Principle: Minimal Diff
- **No Opportunistic Refactoring**: Only modify functions and lines directly related to the current issue or task. Do not rename unrelated variables, reorder functions, split unrequested packages, or alter unrelated comments.
- **Limit Scope of Changes**: Touch as few files as possible per PR. If modifying more than 3 non-test files, explicitly justify the reason in your plan or PR description.
- **Preserve Existing Style**: Strictly adhere to the existing naming conventions, error-wrapping patterns (e.g., `fmt.Errorf` vs. `errors.Wrap`), and logging formats in the current file. Do not introduce new styles.
- **File Naming**: Use simple, descriptive, lowercase filenames. Separate multiple words in a filename with underscores before the extension (for example, `pr_minimal_diff_guard.yml`); avoid spaces, hyphens, and camel/Pascal case. Keep extensions lowercase. This applies to file names, not directory names. Preserve exact filenames required by tools or repository conventions (such as `AGENTS.md`, `.github/copilot-instructions.md`, `.github/pull_request_template.md`, `go.mod`, and `go.sum`) as exceptions. Before renaming any other existing file, update all references and verify that tooling and discovery still work.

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


## 6. GitHub Issue and Pull Request Guidelines

Follow these rules when preparing or creating Issues and Pull Requests, regardless of whether you use the GitHub CLI, GitHub tools, or another interface.

### 1. Pre-flight Checks and Confirmation
- Confirm the intended target repository before creating anything. In a fork or when the target is ambiguous, explicitly select the intended repository; for `gh`, use `-R <owner>/<repo>`.
- Before specifying labels, check that each label exists in the target repository. With `gh`, run `gh label list` for that repository; with another interface, inspect the target repository's labels there.
- Before executing any create command or equivalent action, show the user a preview of the proposed **title**, **labels** (or none), and complete **body**. Wait for explicit confirmation; do not create the Issue or PR before receiving it.
- Remove secrets, tokens, database connection strings, and local machine absolute paths from all submitted content. Do not invent affected paths, reproduction details, test results, or acceptance criteria.

### 2. Issue Content
- Use a concise Conventional Commits-style title (for example, `feat: ...`, `fix: ...`, or `chore: ...`).
- Write the body in Markdown. Cover **Context / Problem Description**, **Affected Modules / Paths** when known, and **Steps to Reproduce** for bugs or **Acceptance Criteria** for features. Adapt the sections to the issue type without omitting information needed to understand or act on it.
- If the repository has an applicable Issue template, inspect and follow it.

### 3. Pull Request Content
- Follow the PR title format in Section 10.
- Before drafting a PR body, inspect `.github/pull_request_template.md` and `.github/PULL_REQUEST_TEMPLATE/` if present. Use the applicable template and preserve its headings, comments, checklist items, and ordering; replace placeholders with accurate details rather than substituting a generic body.
- Include concise validation evidence: exact commands and their results, or clearly state which relevant checks were not run and why. Keep the template's existing sections and checklists intact.

### 4. `gh` CLI Rules
- Never pass a multi-line body directly through `--body`. Write it to a temporary file outside the repository, use `--body-file`, and clean it up even if the command fails. Use a quoted heredoc delimiter so Markdown, quotes, and code blocks are preserved literally. For example:
  ```bash
  # Assume title and repo contain the confirmed title and target repository.
  body_file="$(mktemp "$TMPDIR/ai-gateway-issue.XXXXXX")"
  trap 'rm -f "$body_file"' EXIT
  cat > "$body_file" <<'EOF'
  <Complete Issue body>
  EOF
  gh issue create --title "$title" --body-file "$body_file" -R "$repo"
  ```
- For PRs, use the same temporary-file pattern with `gh pr create --title "$title" --body-file "$body_file"`; use `-R "$repo"` when needed to target the correct repository.
- Add `--label` only after verifying the requested label exists. Omit the option when no label is requested.


## 7. Go formatting

- Use `gofmt` as the canonical Go formatter. When a change adds or removes imports, use `goimports` to organize imports; verify the result is `gofmt`-formatted.
- Run formatters only on Go files modified for the current task. Do not format the whole repository or untouched files.
- Do not change `go.mod` or `go.sum` just to install or run a formatter. If a required formatter is unavailable, report that instead of changing dependencies.


## 8. What to include in commits

Do not commit binaries, whether they are produced by the main build or byproducts of investigations.

## 9. Commit Message Format

Commit messages must be prefixed with the package(s) they modify, followed by a short lowercase description:

```
<package(s)>: description
```

Examples:
- `docs: add architecture design document for AI gateway`
- `.github: add Copilot Agent & PR Minimal Diff Guidelines and Pull Request template`
- `cmd/gateway: add new flag to enable experimental feature`

Use comma-separated package names when multiple areas are affected. Keep the description concise.

## 10. Pull Request Title Format

PR titles follow the same convention as commit messages:

```
<list of modified paths>: description
```

Examples:
- `docs: add architecture design document for AI gateway`
- `.github: add Copilot Agent & PR Minimal Diff Guidelines and Pull Request template`
- `cmd/gateway: add new flag to enable experimental feature`

Use the top-level package paths, comma-separated if multiple areas are affected. Only mention the directories with functional changes, interface changes that trickle all over the codebase should not generate an exhaustive list. The description should be a short, lowercase summary of the change.
