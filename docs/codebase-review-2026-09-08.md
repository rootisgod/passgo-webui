# PassGo Web codebase review — 8 September 2026

The highest priorities are a reproducible group-operation deadlock, a reproducible Ansible process crash, expired SSH forwards accepting new connections, and inconsistent synchronization of configuration. These escaped the existing passing test suite.

This was a review of the current working tree, covering backend request handling, authentication, configuration, background jobs, Multipass execution, frontend state and polling, and the release workflow. Application code and dependency versions were not changed during that initial review. The findings and line references below describe the pre-fix snapshot. No real VMs were started, stopped, modified, or queried by the reproductions.

Priority **P1** means address promptly; **P2** means a concrete defect or hardening task to schedule. “Reproduced” identifies an isolated execution of the relevant code. “Source review” identifies a finding established from control flow without an end-to-end reproduction.

## Corrections

All 14 findings have been addressed in the working tree:

- Group and template-tag events run after releasing the config lock; mutable configuration readers receive deep snapshots. Cleanup skips stale inventory when group assignments change during the query.
- Ansible admission, queue advancement, cancellation, and both output streams share one lifecycle owner.
- SSH forwards expire independently, recheck authorization, and close established connections on expiry or revocation.
- Fresh installations bind to loopback and use a randomly generated initial password; existing credentials and bind settings are preserved.
- Cloud-init temporary files are unique and private. Ordinary Multipass commands have deadlines; chat, transfers, and Ansible preparation propagate cancellation.
- Chat approval resumes the exact stored plan, with an expiring, single-use token tied to the authenticated session. Final answers require one model completion.
- Main waits for graceful shutdown to finish. Upload and import routes enforce their documented size limits.
- Imports validate a detached candidate and stage files before publishing, roll back on failure, and clear LLM credentials when their destination changes.
- First-run configuration and reload share normalization; API and chat launches respect stored VM resource defaults.
- Vulnerable dependencies were updated, and CI now checks Go and npm dependencies and frontend polling tests.
- Polling coalesces overlapping work, large optional panels load lazily, and conflicting setup documentation has been corrected. Chat confirmation and history controls respect the active stream lifetime. Existing group and playbook naming contracts remain compatible.

Regression coverage lives alongside the relevant packages, including race, subprocess output, queue failure, import rollback, request limits, SSH expiry, and exact-plan approval tests.

## Findings

### 1. P1 — Group operations deadlock the shared configuration lock

**Reproduced.** [handlers_groups.go:52](/Users/iain/Code/Github/passgo-webui/internal/api/handlers_groups.go:52) holds `cfgMu` until the handler returns, then calls `EmitHTTPEvent`. [eventlog.go:189](/Users/iain/Code/Github/passgo-webui/internal/api/eventlog.go:189) synchronously invokes the webhook dispatcher, whose [first config read takes the same mutex](/Users/iain/Code/Github/passgo-webui/internal/api/webhooks.go:37). Go mutexes are not reentrant.

Creating, renaming, deleting, or assigning a group can therefore hang the request and all subsequent operations needing configuration. This happens with an empty webhook list: the dispatcher acquires the lock before inspecting that list. Normal server startup wires in this dispatcher whenever the event log opens successfully.

The reproduction timed out with the stack `handleCreateGroup → EmitHTTPEvent → EventLog.Emit → DispatchWebhooks → Mutex.Lock`.

**Fix:** finish the config mutation and save, unlock, then emit the event. Add a handler integration test with the actual event log and dispatcher wired together.

### 2. P1 — Ansible output handling can crash the whole server

**Reproduced.** [ansible_runner.go:140](/Users/iain/Code/Github/passgo-webui/internal/api/ansible_runner.go:140) starts separate stdout and stderr readers, but the stderr goroutine calls `cmd.Wait()` and closes their shared channel without waiting for the stdout reader. A stdout sender can still be blocked when the channel closes.

An isolated child process producing ordinary output triggered `panic: send on closed channel` at line 146. Because this occurs in a background goroutine, HTTP panic recovery does not contain it.

**Fix:** coordinate completion of both readers before closing their output channel and before final process cleanup. Check scanner and pipe errors as well. Go explicitly requires pipe reads to finish before calling `Wait`. [Go subprocess documentation](https://pkg.go.dev/os/exec#Cmd.StdoutPipe).

### 3. P1 — SSH forwarding expiry depends on unrelated API activity

**Reproduced.** [tcp_forward.go:170](/Users/iain/Code/Github/passgo-webui/internal/api/tcp_forward.go:170) continues accepting connections, and `handle` resolves the target without rechecking expiry or current authorization. Expiry is checked during reconciliation, but reconciliation/cleanup is triggered by startup and selected API actions; there is no independent expiry worker.

A short-lived rule bound only to loopback still accepted a new connection and invoked VM target resolution after `ExpiresAt`. Closing the proxy settings UI therefore does not guarantee that a temporary SSH port closes on schedule. Existing forwarded connections are also not tracked by `close`, which only closes the listener.

**Fix:** check the current rule on each accepted connection, schedule expiry independently of the UI, and define whether revocation/expiry must also terminate established connections. This finding concerns PassGo's forwarding lifetime; upstream SSH authentication still applies.

### 4. P1 — Configuration access has actual data races

**Reproduced for API token authentication; additional instances found by source review.** [middleware.go:90](/Users/iain/Code/Github/passgo-webui/internal/api/middleware.go:90) iterates API tokens without `cfgMu`, while token handlers mutate them under that lock. A concurrent authentication/config mutation probe produced race-detector warnings in `GetAPITokens` and `authMiddleware`.

Related gaps include proxy-token authorization reading live rules without locking, [VM-default updates writing and saving without any lock](/Users/iain/Code/Github/passgo-webui/internal/api/handlers_system.go:84), and [config export retaining live maps and slices after unlocking](/Users/iain/Code/Github/passgo-webui/internal/api/handlers_configbundle.go:52). Several list handlers similarly return references to mutable slices. Export and unlocked saves can race with map mutations, potentially causing a runtime fatal error rather than merely inconsistent output.

**Fix:** give configuration one owner with locked mutations and copied snapshots. Do not return live maps, slices, or pointers to mutable entries after releasing the lock. Cover concurrent read/mutate/export behavior with `go test -race`.

### 5. P1 — First-run defaults expose management with a known password

**Source review.** [config.go:716](/Users/iain/Code/Github/passgo-webui/internal/config/config.go:716) creates `admin` / `admin` credentials and listens on `:8080`, which is a wildcard bind. [main.go](/Users/iain/Code/Github/passgo-webui/cmd/server/main.go:146) serves plain HTTP. There is no required first-run password replacement. Anyone who can reach a fresh installation can sign in with the documented password and use the management API; the README's service example runs it as root.

**Fix:** require an initial password or generate a one-time random credential; default to loopback until remote access is deliberately configured. Document the intended TLS/reverse-proxy setup for remote use.

### 6. P2 — Cloud-init temporary files collide across launches

**Source review.** [handlers_vms.go:109](/Users/iain/Code/Github/passgo-webui/internal/api/handlers_vms.go:109) derives the built-in temporary filename from the template name. [copyForSnap](/Users/iain/Code/Github/passgo-webui/pkg/multipass/vms.go:18) also derives its destination from the source basename, writes it with mode `0644`, and callers remove it after use.

Two launches using the same template share files; one can remove a file the other still needs. Distinct source files with the same basename can overwrite each other's provisioning content. On systems falling back to shared `/tmp`, predictable names also permit pre-created symlinks, and world-readable copies may expose secrets included in cloud-init.

**Fix:** allocate a unique file for every operation using `CreateTemp` in a directory Multipass can access, use the narrowest workable permissions, and clean up only that operation's file.

### 7. P2 — The Ansible queue does not reserve the running slot atomically

**Reproduced.** [ansible_runner.go:208](/Users/iain/Code/Github/passgo-webui/internal/api/ansible_runner.go:208) checks for an idle runner, unlocks, and calls `startFunc` before a run is reserved. Two simultaneous enqueue calls both enter the start callback; the reproduction observed two starts and zero queued entries. The manual run endpoint has a comparable check-then-start gap.

Runs can execute concurrently and overwrite `current`, making cancellation and output refer to only one of them. Startup failures also return without advancing the remaining queue.

**Fix:** centralize admission in the runner, reserve a starting/running slot under one lock, and process queued work through a single worker. Every completion path, including preparation and process-start failure, must release the slot and advance the queue.

### 8. P2 — Bulk destructive chat confirmations can alternate indefinitely

**Reproduced with a local fake model.** [llm_agent.go:175](/Users/iain/Code/Github/passgo-webui/internal/api/llm_agent.go:175) checks a bulk approval, then independently requires approval for each destructive tool. [chatStore.js:345](/Users/iain/Code/Github/passgo-webui/frontend/src/stores/chatStore.js:345) sends only the latest confirmation ID and keeps only one pending confirmation.

For a model returning two deletions: approving the bulk requests two individual approvals; approving an individual on the next retry requests bulk approval again. Earlier approval IDs are lost. Retrying also asks the model to regenerate the operation rather than resuming the exact pending plan.

**Fix:** retain a pending plan on the server with its exact arguments and one-time approval scope. A bulk approval should authorize exactly its displayed members; resume that plan without regenerating it.

### 9. P2 — Graceful shutdown can end before cleanup completes

**Source review.** [main.go:134](/Users/iain/Code/Github/passgo-webui/cmd/server/main.go:134) runs `Shutdown` and application cleanup in a goroutine, while `main` returns as soon as `ListenAndServe` returns `ErrServerClosed`. The process can exit before requests drain or `srv.Shutdown()` completes.

**Fix:** keep `main` alive until shutdown and application cleanup signal completion. Explicitly handle long-lived connections and background jobs. [Go's shutdown documentation](https://pkg.go.dev/net/http#Server.Shutdown) calls out this requirement.

### 10. P2 — Upload and import size policies are ineffective/inconsistent

**Both reproduced.** [handleUploadFile](/Users/iain/Code/Github/passgo-webui/internal/api/handlers_transfers.go:48) calls `ParseMultipartForm(32 << 20)` under a “32MB limit” comment, but the argument controls memory buffering, not total upload size. Larger files spill to disk, and the global middleware exempts multipart bodies. The actual handler accepted 33 MiB with a fake Multipass executable that discarded the data. [Go multipart documentation](https://pkg.go.dev/net/http#Request.ParseMultipartForm).

Conversely, [config import](/Users/iain/Code/Github/passgo-webui/internal/api/handlers_configbundle.go:149) sets a 10 MiB limit inside a pre-existing 1 MiB global limit. The inner wrapper cannot raise the outer limit. A valid 1,048,777-byte import was rejected, so a sufficiently large export cannot be restored even though it is below the handler's intended maximum.

**Fix:** define route-specific body limits once; enforce total upload bytes with `MaxBytesReader` or a bounded streaming reader, and return HTTP 413 for oversized bodies.

### 11. P2 — A rejected import can still change live configuration

**Reproduced.** [handlers_configbundle.go:166](/Users/iain/Code/Github/passgo-webui/internal/api/handlers_configbundle.go:166) assigns groups and other fields before validating all proxy rules. Importing changed groups plus an invalid proxy rule returned HTTP 400 while leaving the changed groups in memory. A subsequent successful save could persist them.

Other imported collections bypass their normal validation, and failed template/playbook writes are logged while the overall response still reports success.

**Fix:** validate into an independent candidate configuration, stage file changes, and publish the new state only once the operation succeeds. Return explicit failed-file details if partial import is an intentional feature.

### 12. P2 — Import can send an existing LLM key to a different provider

**Source review.** [handlers_configbundle.go:217](/Users/iain/Code/Github/passgo-webui/internal/api/handlers_configbundle.go:217) imports a replacement `BaseURL` while deliberately keeping the existing API key. The regular chat settings endpoint clears the key on a host change, but import bypasses that protection.

Importing a bundle from another installation, or a malicious bundle, can cause later model/chat requests to send the old credential to the imported endpoint. This requires an authenticated import and a subsequent provider request; it is not an unauthenticated exploit.

**Fix:** apply the same endpoint validation and credential-ownership rules to import and ordinary settings updates. Preserve credentials only when their provider endpoint remains compatible.

### 13. P2 — First boot has different defaults from subsequent boots

**Reproduced.** [CreateDefault](/Users/iain/Code/Github/passgo-webui/internal/config/config.go:716) leaves `PlaybooksDir` empty and `VMDefaults` nil. [Load](/Users/iain/Code/Github/passgo-webui/internal/config/config.go:605) populates both, but startup uses `CreateDefault`'s return value directly without normalization.

The first process therefore has incomplete settings. Playbook creation attempts `MkdirAll("")` and fails, while filename resolution for reads/deletes points into the process working directory. Subsequent starts instead use the user config directory. These operations therefore behave differently before and after the first restart.

**Fix:** share one normalization/defaulting function between fresh creation and loading. Test the resulting configurations for equivalent operational defaults.

### 14. P2 — Dependency updates are needed; exploitability varies

**Scanner findings, with source inspection of relevant call sites.** `npm audit` reported six affected packages: four high, one moderate, one low. Packages were `browserslist`, `dompurify`, `js-yaml`, `nanoid`, `postcss`, and `postcss-selector-parser`. The scanner reported fixes available for all six. These are package/advisory counts, not six demonstrated exploitable application vulnerabilities.

The clearest frontend concern is `js-yaml@4.1.1`: both editors call `YAML.load` synchronously on editable content. The maintainer documents CPU exhaustion from crafted merge aliases; the inference for this app is that opening/pasting such YAML can stall the browser UI. [Maintainer advisory](https://github.com/nodeca/js-yaml/security/advisories/GHSA-h67p-54hq-rp68). Several other findings concern build tooling or DOMPurify modes that the inspected string-sanitization call does not use; this review did not establish exploitation of those paths.

`govulncheck` reported [GO-2026-5018](https://pkg.go.dev/vuln/GO-2026-5018) for `golang.org/x/crypto@v0.49.0`, with a call trace through [validateSSHPublicKey](/Users/iain/Code/Github/passgo-webui/internal/api/handlers_ssh_keys.go:57) to `ssh.ParseAuthorizedKey`. The reported fix is `v0.52.0`. Reachability is established by the scanner, but practical exploitability of this application's parsing-only use was not demonstrated; the advisory describes expensive signature verification. It also reported vulnerabilities in imported/required code that it did not find called.

**Fix:** update dependencies within supported ranges, rerun the audits and existing checks, and consider running YAML validation in a worker with input/time bounds. Add dependency scanning to CI.

## Further improvements

- **Bound subprocess execution and prevent overlapping polling.** [defaultRunner](/Users/iain/Code/Github/passgo-webui/pkg/multipass/client.go:36) uses `exec.Command` without cancellation or a deadline. The scheduler executes VM operations synchronously, and [group listing](/Users/iain/Code/Github/passgo-webui/internal/api/handlers_groups.go:14) holds `cfgMu` while querying Multipass. A hung CLI call can stall scheduling/config access. Meanwhile [usePolling](/Users/iain/Code/Github/passgo-webui/frontend/src/composables/usePolling.js:9) starts another callback every three seconds without waiting for the previous call. Pass contexts through the client, keep CLI I/O outside config locks, and allow only one refresh at a time.
- **Apply saved VM defaults in the API.** [handleCreateVM](/Users/iain/Code/Github/passgo-webui/internal/api/handlers_vms.go:48) claims `defaults → profile → request` resolution, but does not apply `cfg.VMDefaults`. The browser supplies defaults; API callers omitting sizes fall back to hardcoded Multipass client constants. Put launch-option resolution in one shared function used by API and AI entry points.
- **Avoid generating final chat answers twice.** [llm_agent.go:129](/Users/iain/Code/Github/passgo-webui/internal/api/llm_agent.go:129) receives a complete final answer, discards it, and requests a second streamed completion. This adds latency/cost, may produce a different answer, and the displayed usage excludes the second completion. Stream the original model response or display the already generated text.
- **Load heavy UI features on demand.** The production build's main JavaScript chunk is about 1.23 MB before gzip, about 353 KB after gzip. Vite warns about its size. Editors, terminal tooling, and infrequently opened panels are candidates for lazy loading; noVNC already uses a dynamic import.
- **Correct contradictory project documentation.** README says Go 1.22+, while `go.mod` requires 1.26.1. CLAUDE.md contains conflicting Tailwind and dependency guidance from different generated sections. Keep one authoritative set of current build requirements and conventions.

## Verification and limits

Baseline checks passed: `go test ./...`, `go vet ./...`, `go test -race ./...`, and `npm run build --prefix frontend`. The build emitted a large-chunk warning and a stale browser-data warning. There is no frontend test script in `package.json`.

Additional isolated probes reproduced the group deadlock, Ansible panic, token/config race, expired SSH listener, concurrent Ansible admission, bulk confirmation cycle, upload/import limits, rejected-import mutation, and first-boot defaults. Probes used temporary directories, fake Multipass commands or an injected runner, and a loopback fake LLM. They were supplied with Go's overlay mechanism so application source and its checked-in tests remained unchanged.

The temporary reproduction source and overlay are at `/tmp/passgo-review.CyYKDN/review_test.go` and `/tmp/passgo-review.CyYKDN/overlay.json`. They intentionally demonstrate current failures; the crash/deadlock/race probes are run separately:

```sh
go test -overlay=/tmp/passgo-review.CyYKDN/overlay.json ./internal/api -run '^TestReviewGroupDeadlock$' -timeout=2s
go test -overlay=/tmp/passgo-review.CyYKDN/overlay.json ./internal/api -run '^TestReviewAnsibleOutputClose$'
go test -race -overlay=/tmp/passgo-review.CyYKDN/overlay.json ./internal/api -run '^TestReviewAuthConfigRace$'
```

Raw dependency reports are `/tmp/passgo-review.CyYKDN/npm-audit.json` and `/tmp/passgo-review.CyYKDN/govulncheck.txt`. The latest govulncheck tool selected Go 1.26.8 to run; its result should not be treated as a complete vulnerability assessment of every Go toolchain that might build this project.

This review did not exercise a real Multipass installation, interactive browser flows, Linux/Windows runtime behavior, or a deployed service. It is not a claim that every possible issue or dependency exploit has been found.
