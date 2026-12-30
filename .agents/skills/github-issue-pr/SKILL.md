---
name: github-issue-pr
description: Prepare repository-compliant GitHub Issues and pull requests, and create them only after the user confirms the full preview.
---

# GitHub Issue and Pull Request Workflow

Use this skill whenever preparing or creating a GitHub Issue or pull request for this repository, regardless of whether the GitHub CLI, GitHub tools, or another interface is used.

## Before creating anything

- Confirm the intended target repository. If the repository is a fork or the target is ambiguous, select the intended repository explicitly; with `gh`, pass `-R <owner>/<repo>`.
- Check that every proposed label exists in the target repository. With `gh`, use `gh label list -R <owner>/<repo>`. Omit labels when none are requested.
- Remove secrets, tokens, database connection strings, and local absolute paths from submitted content. Do not invent affected paths, reproduction details, test results, or acceptance criteria.
- Before running any create command or equivalent action, show the user the proposed title, labels (or none), and complete body. Wait for explicit confirmation. Do not create the Issue or PR before that confirmation.

## Issues

- Use a concise Conventional Commits-style title, such as `feat(scope): ...`, `fix(scope): ...`, or `chore(scope): ...`.
- Write the body in Markdown. Cover the context/problem and affected modules or paths when known. For bugs, include reproduction steps and expected versus actual behavior. For features, include the goal and acceptance criteria. Adapt sections to the Issue type while retaining the information needed to act on it.
- Inspect and follow the repository Issue template under `.github/ISSUE_TEMPLATE/`. Adapt its sections to the Issue type while retaining the information needed to understand and act on the request.

## Pull requests

- Follow the PR title format described under **Commit contents and titles** below.
- Before drafting the body, inspect `.github/pull_request_template.md` and `.github/PULL_REQUEST_TEMPLATE/` if present. Use the applicable template and preserve its headings, comments, checklist items, and ordering; replace placeholders with accurate details.
- Include concise validation evidence with exact commands and results. Clearly state which relevant checks were not run and why. Keep the template's existing sections and checklists intact.

## GitHub CLI body files

- Never pass a multi-line Issue or PR body directly through `--body`. Write the complete Markdown body to a temporary file outside the repository and pass it with `--body-file`.
- Use a quoted heredoc delimiter so Markdown, quotes, and code blocks remain literal. Set a cleanup trap so the temporary file is removed if the command succeeds or fails.
- For example, create an Issue with `gh issue create --title "$title" --body-file "$body_file" -R "$repo"`. For a PR, use `gh pr create --title "$title" --body-file "$body_file" -R "$repo"`.

## Commit contents and titles

- Do not commit binaries, whether they are produced by the main build or byproducts of investigations.
- Use `<scope>: <short lowercase description>` for commit messages and PR titles. For commit messages, scope is the package or packages being modified. For PR titles, scope is the top-level path or paths being modified; separate multiple paths with commas and avoid listing every affected directory for broad interface changes.
