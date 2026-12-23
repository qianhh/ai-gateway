## 1. Summary of Changes
<!-- Describe the core problem solved by this PR in 1–2 sentences. Avoid unrelated details. -->
- 

## 2. Minimal Change Manifest (Required)
<!-- List every modified file and the reason for the change to prove no opportunistic refactoring occurred. -->
- `path/to/file.go`: Reason for modification...

## 3. Minimal Diff Self-Check
- [ ] **No Unrelated Edits**: Did not rename unrelated variables, reorder untouched functions, or format untouched files.
- [ ] **Dependency Isolation**: Did not modify `go.mod` or `go.sum` (if required, `[deps]` is added to the PR title).
- [ ] **Contract Isolation**: Did not modify `.proto`, `*.pb.go`, or existing exported signatures (if required, `[proto]` is added to the PR title).
- [ ] **Database Safety**: Did not alter database schemas (Model tags), migration scripts, or introduce unconditioned write queries.
- [ ] **Targeted Tests**: Added `*_test.go` unit tests strictly for the newly added or modified business logic.
