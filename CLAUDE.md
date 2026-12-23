<!-- GSD:project-start source:PROJECT.md -->
## Project

**PassGo Web**

A web-based management interface for Canonical's Multipass, modelled on the Proxmox/vSphere UI pattern. Runs on the same machine as Multipass and exposes both a browser UI and a REST API for managing virtual machine instances. A homelab tool — functional, stable, and simple.

**Core Value:** A clean, familiar tree-based web interface that covers 90%+ of what Multipass can do, with an API complete enough for external automation.

### Constraints

- **Tech stack:** Go 1.26.12+ backend, Vue 3 + Vite + Tailwind CSS v3 frontend, no additional UI component library
- **Dependencies (backend):** `github.com/creack/pty` for PTY, `github.com/coder/websocket` for WebSocket, optionally `github.com/go-chi/chi/v5` if routing gets complex
- **Dependencies (frontend):** Vue 3, Pinia, xterm.js + addons, lucide-vue-next, @tailwindcss/forms, CodeMirror 6 (@codemirror/lang-yaml, @codemirror/lint, @codemirror/view, @codemirror/state, @codemirror/search, @codemirror/autocomplete), @replit/codemirror-indentation-markers, js-yaml
- The executable embeds `all:frontend` from `cmd/server`. `npm run build:embed --prefix frontend` generates `cmd/server/frontend/dist`. Without its `index.html` the server serves the API only.
- **Config:** `~/.passgo-web/config.json` with bcrypt-hashed password
- **No Vue Router:** Single-page app driven by tree selection, not URL routing
<!-- GSD:project-end -->

<!-- GSD:stack-start source:research/STACK.md -->
## Current stack

- Go 1.26.12+ as specified by `go.mod`.
- Standard-library HTTP routing, coder/websocket, creack/pty (Unix), and conpty (Windows).
- Vue 3, Vite 6, Tailwind CSS 3, Pinia 2, lucide-vue-next, xterm.js, and CodeMirror 6.
- `frontend/package.json` and its lockfile are authoritative for frontend versions.
- Keep the current stack; version migrations require a concrete project need.
- One executable embeds the Vite production build; no database or Vue Router.
- CI runs Go race tests, vet, govulncheck, frontend tests/build, and npm audit.
<!-- GSD:stack-end -->

<!-- GSD:conventions-start source:CONVENTIONS.md -->
## Conventions

### Backend (Go)
- Put Multipass CLI interactions in `pkg/multipass` client methods. Text and binary calls share the context-aware `runCommand` runner. Keep binary data out of string buffers.
- **Name validation is mandatory before subprocess calls.** `pkg/multipass/constants.go` exports `ValidateVMName`, `ValidateGroupName`, `ValidateProfileID`, `ValidatePlaybookFilename`. Every `Client` method that passes a name to `exec.Command` validates first — this is what prevents flag injection like `DELETE /api/v1/vms/--all` from becoming `multipass delete --all`. Handlers also call `validVMName(w, r, "name")` (in `middleware.go`) for cleaner 400 errors at the HTTP boundary. Any new `multipass` call must follow this pattern.
- **Config saves must use `s.configPath` / `srv.configPath`, never `config.DefaultConfigPath()`.** The path is stored on `Server` so `-config /other/path.json` is honored. Only `cmd/server/main.go` calls `DefaultConfigPath()` as the flag default.
- `config.Save` is atomic: writes to `.config-*.tmp` in the same dir, fsyncs, then renames. A crash mid-save leaves the old file intact.
- API handlers are grouped by domain: `handlers_vms.go`, `handlers_system.go`, `handlers_cloudinit.go`, `handlers_groups.go`, `handlers_shell.go`, `handlers_chat.go`
- Response helpers: `writeJSON(w, status, v)`, `writeError(w, status, msg)`, `writeMessage(w, msg)` in `responses.go`
- Path parameters via Go 1.22+ `r.PathValue("name")`
- Use the shared YAML helpers in `pkg/multipass/yaml_files.go` for user templates and playbooks. `filesMu` serializes mutations and bundle operations. Acquire it before `cfgMu` whenever both are needed.
- Use `startLaunch` for create and clone operations, including chat. It reserves a destination name, tracks failures and waits for cancelled work at shutdown.
- Persistent PTY sessions via `ptyStore` (keyed by `vmName:sessionID`): shell processes survive WebSocket disconnects, 64KB scrollback ring buffer replays on reconnect, 30-min TTL reaper cleans idle sessions
- Platform-specific PTY code split via build tags: `pty_store_unix.go` (creack/pty) and `pty_store_windows.go` (conpty)
- Read mutable config through `configSnapshot()`. For writes use `updateConfig` to edit a private copy under `cfgMu`, save it, then publish. Startup credentials, listener, directories and proxy trust stay immutable. Emit events after releasing `cfgMu` because webhooks read configuration synchronously.
- Embedded assets use `//go:embed` in `cmd/server/main.go` and are passed to `api.NewServer()`
- The agent in `llm_agent.go` refreshes the system prompt before model calls and forwards the generated response via SSE. The 50-call budget includes reads and writes. Confirmations store exact arguments under opaque, session-bound, single-use tokens for five minutes.
- `llm_client.go` supports OpenAI-compatible `/v1/chat/completions` endpoints. The agent delivers the final answer from the tool loop without making a second completion request.
- Register tools in `llm_tools.go` and classify them in `readOnlyTools` or `destructiveTools` as appropriate.
- `llm_executor.go` shares launch, group and YAML operations with REST handlers. Results distinguish failed calls for audit and SSE output. Tool arguments and results can include secrets and must stay out of logs.
- LLM config in `config.go`: `LLMConfig` struct with `base_url`, `api_key`, `model`, `read_only` fields, nested under `Config.LLM`
- Launch profiles in `config.go`: `Profile` struct with id, name, release, cpus, memory_mb, disk_gb, cloud_init, network, playbook, group. Stored as `profiles` array in config.json. CRUD methods on Config, protected by `cfgMu` mutex.
- `POST /vms` resolves VM defaults, then profile settings, then explicit overrides. Empty `cloudInit`, `network` and `playbook` fields clear inherited values. Successful launches apply the profile group and enqueue any playbook.
- The Ansible runner reserves one slot before preparation and advances the queue on completion or failure. Keep targets explicit. Use the returned run ID for output, cancellation and clearing. Readers have independent cursors into a bounded replay buffer.
- Config export/import in `handlers_configbundle.go`: bundles config.json fields + cloud-init templates + playbooks into a single JSON file. Export strips password and LLM API key. Import validates a cloned candidate, stages files with rollback, and preserves host-specific fields. Provider keys remain only when the origin (scheme, host, port) matches; native provider imports clear keys. **When adding new persistent config fields, user-managed file directories, or new sections to config.json, update `handleExportConfig` and `handleImportConfig` to include them in the bundle.**
- Scheduled operations in `scheduler.go`: background goroutine ticks every 30s, checks enabled schedules against current time/weekday, fires start/stop VM or enqueues playbook runs. Schedules stored as `[]Schedule` in config.json. CRUD handlers in `handlers_schedule.go`. `lastFire` map prevents double-fire within same minute.
- API tokens in `handlers_tokens.go`: persistent Bearer tokens stored as SHA-256 hashes in config.json (`APITokens []APIToken`). Token format: `pgo_` + 32 hex bytes. Raw token shown once at creation, never stored. Auth middleware checks Bearer tokens against both session store and API token hashes. CRUD handlers protected by `cfgMu`. Config export excludes tokens.
- Security: `trust_proxy` config flag (default false) gates trust of `X-Forwarded-For` and `X-Forwarded-Proto` headers. `clientIPFromRequest()` in middleware.go is the canonical IP extraction function. Login rate limiter (5/min) + API rate limiter (30/min on chat/VM creation) both use it, and both have janitor goroutines that sweep stale IPs every 5 min (`sessionStore` reaps expired tokens on the same cadence). CSP header set in `securityHeadersMiddleware`. Plaintext passwords auto-migrated to bcrypt on startup; only bcrypt comparison supported at runtime. PTY session IDs use crypto/rand. File transfer paths validated against traversal (`validateRemotePath`). Content-Disposition filenames sanitized. Chat agent loop has 5-minute context timeout. HTTP server has `ReadHeaderTimeout=10s`, `ReadTimeout=60s`, `IdleTimeout=120s` and no `WriteTimeout` (SSE/WebSocket need long writes; per-request timeouts handle those). Graceful shutdown: SIGTERM/SIGINT calls `httpSrv.Shutdown(30s ctx)` before `srv.Shutdown()`.

- Event log (`eventlog.go`): append-only JSONL file at `$(dirname configPath)/events.jsonl`. `EventLog` struct with in-memory cache (200 events) for fast recent queries. 10k line cap with rotation triggered both at startup AND inline in `Emit` (via `rotateLocked`) so long-running processes stay bounded. Write errors are logged, not swallowed; failed writes do not increment `count`. `EmitEvent(category, action, actor, resource, result, detail)` is nil-safe. All state-changing handlers emit events. Categories: "vm", "schedule", "ansible", "llm", "config", "webhook". Actors: "user", "scheduler", "llm_agent", "system".
- Webhook notifications (`webhooks.go`, `handlers_webhooks.go`): fire HTTP POST to user-configured URLs when events match category/result filters. `WebhookDispatcher` interface wired into `EventLog.Emit()` via `SetDispatcher()`. Dispatch runs in goroutines (fire-and-forget, 10s timeout). Loop prevention: events with `category == "webhook"` never trigger further webhooks. Optional HMAC-SHA256 signing via `X-PassGo-Signature` header. Config: `Webhook` struct with id, name, url, enabled, categories, results, secret, created_at. Stored as `webhooks` array in config.json. Config export excludes secret field.

### Frontend (Vue 3)
- All components use `<script setup>` composition API
- State management via Pinia stores (`vmStore.js`, `toastStore.js`, `chatStore.js`)
- API calls centralized in `api/client.js` using a single `request()` helper. **401 handling is centralised**: on any 401, `client.js` dispatches a `passgo:unauthorized` window event; `App.vue` listens, clears `store.authenticated`, and shows a toast. Individual callers should NOT re-implement logout on 401.
- Styling: Tailwind utility classes with CSS custom properties (`var(--bg-primary)`, etc.) defined in `assets/main.css`
- Modals use `<Teleport to="body">`
- CodeMirror components must render outside Vue `<Transition>` to avoid DOM conflicts
- Both CodeMirror editors (CloudInitEditor, PlaybookEditor) share a dark theme from `editorTheme.js` and support: search (Ctrl+F), fullscreen toggle (with exit bar), indent guides (`@replit/codemirror-indentation-markers`), word wrap toggle (via `Compartment` reconfigure), and keyboard shortcut hints (`KeyboardShortcuts.vue`). CloudInitEditor also has autocomplete for top-level cloud-init keys from `CLOUD_INIT_KEYS` dictionary.
- Icons from `lucide-vue-next`, passed as raw components to ActionButton via `markRaw()`
- Polling via `usePolling`/`createPollingLoop` (waits 3s after completion, coalesces refreshes, pauses when hidden). Callbacks must return their request promise.
- Metrics history buffered in `useMetricsHistory.js` (reactive store, recorded on each poll)
- Sparkline component (`Sparkline.vue`) uses SVG viewBox for responsive width
- Context menu (`ContextMenu.vue`) is reusable: positioned dropdown with click-outside/Escape close
- Multi-VM selection via `selectedVms` array in vmStore, bulk actions use `Promise.allSettled`
- Tabs that run `multipass exec` (Files) must guard against stopped VMs to prevent auto-start
- Console supports multiple tabs per VM: each tab is an independent PTY session via `ConsoleTerminal.vue`, managed by `VmConsoleTab.vue` as a tab container; all terminals stay mounted (using `invisible` class) so WebSocket connections persist when switching tabs
- VM groups in sidebar: collapsible folder nodes with state badges, group context menu (start/stop/delete all, rename, delete group), "Move to Group..." in VM context menu
- `useWebSocket.js` composable is a factory (not singleton) — each terminal instance creates its own
- LLM chat panel (`ChatPanel.vue`): right-side blade, slides in/out, SSE streaming via fetch ReadableStream. Chat history persisted to localStorage. Markdown rendering via `useMarkdown.js` — uses `marked` for parsing + `DOMPurify` for sanitisation (LLM output is untrusted; don't roll your own escaping). Any new `v-html` site that renders untrusted content must go through `renderMarkdown()` or an equivalent DOMPurify pass.
- `chatStore.js` keeps text, tool and error blocks in display order. Mutate the reactive message obtained from `this.messages` so Vue observes streamed updates. `readEvents.js` handles split UTF-8 and SSE records.
- For `confirm_required` events, show the action in the confirmation banner and return the opaque `confirm_id` in `confirmed_tools` only after approval.
- Chat settings modal with searchable model dropdown fetched from provider's `/models` endpoint. "Connect" button saves key + fetches models. Read-only mode toggle restricts LLM to informational tools only.
- Auto-refresh: `tool_done` events for state-changing tools trigger `vmStore.fetchVMs()` immediately
<!-- GSD:conventions-end -->

### CI / Release gating
- One workflow: `.github/workflows/release.yml`. Three jobs:
  - `test` runs `go vet ./...`, `task test-race` and `govulncheck` on a clean checkout.
  - `build` tests and audits the frontend, builds the embed directory, then cross-compiles Linux and macOS for amd64/arm64 and Windows for amd64. Linux binaries use UPX.
  - `release` — `needs: [test, build]`, gated on `push` to `main`. Tests or build failing blocks the release.
- `test` and `build` run in parallel on every PR and push.
- The tracked `cmd/server/frontend/README.md` keeps `go:embed` valid before a UI build. Serve files only from the generated `dist` directory.
- Zone-abbrev parsing (`parseMultipassCreated` in `pkg/multipass/snapshots.go`): Go's `time.Parse` with `"MST"` layout tokens resolves abbreviations from the host's local tzdata. On UTC hosts (CI runners, typical Linux servers) unknown abbrevs like "BST" get offset 0, silently dropping the hour adjustment. The parser consults a `knownZoneOffsets` table and rewrites the instant when Parse returns a fabricated zero-offset zone. Any new code parsing timestamps from multipass output should use the same pattern, not `time.Parse` directly.

<!-- GSD:architecture-start source:ARCHITECTURE.md -->
## Architecture

### API Endpoints
```
Auth (public):     POST /auth/login, GET /version
Auth (protected):  POST /auth/logout
Dashboard:         GET /overview (inventory, launches, groups, templates, profiles)
VMs (protected):   GET/POST /vms, GET /vms/{name}, POST /vms/{name}/start|stop|suspend|recover|clone
                   DELETE /vms/{name}, POST /vms/start-all|stop-all|purge, POST /vms/{name}/exec
                   GET/PUT /vms/{name}/config (read/resize CPU, memory, disk)
                   GET /vms/{name}/cloud-init/status
Snapshots:         GET/POST /vms/{name}/snapshots, POST .../restore, DELETE .../{snap}
Mounts:            GET/POST/DELETE /vms/{name}/mounts
                   POST /vms/{name}/mounts/open (open source_path on host in native file manager)
VM files:          GET /vms/{name}/files/ls?path (NUL-delimited guest listing via find)
                   GET /vms/{name}/files?path (download), POST /vms/{name}/files (upload)
                   POST /vms/{name}/files/mkdir (sudo mkdir -p)
Cloud-Init:        GET/POST /cloud-init/templates (list all, create custom template)
                   GET/PUT/DELETE /cloud-init/templates/{name}
Launches:          GET /launches, DELETE /launches/{name} (async launch tracking)
Host:              GET /host/resources (CPU, memory, disk)
                   GET /host/home (resolved $HOME for the host file browser)
                   GET /host/files/ls?path (directory listing via os.ReadDir, defaults to $HOME)
Networks:          GET /networks
Shell sessions:    POST /vms/{name}/shell/sessions (create), GET .../sessions (list),
                   DELETE .../sessions/{sessionId} (delete), WS /vms/{name}/shell/{sessionId}
Groups:            GET /groups, POST /groups, PUT /groups/{name} (rename),
                   DELETE /groups/{name}, PUT /groups/assign, PUT /groups/reorder
Profiles:         GET/POST /profiles, PUT/DELETE /profiles/{id} (launch profile CRUD)
Schedules:        GET/POST /schedules, PUT/DELETE /schedules/{id} (scheduled operations CRUD)
                   POST /schedules/{id}/run, GET /schedules/history (last 50 runs)
Ansible:          GET /ansible/inventory (generate inventory YAML, ?vm= filter, ?user=, ?ssh_key= override)
                   GET /ansible/status (check ansible-playbook installed + version)
                   GET/POST /ansible/playbooks, GET/PUT/DELETE /ansible/playbooks/{name}
                   POST /ansible/run (202 with id), GET /ansible/run/status
                   GET /ansible/run/output?id= (SSE), DELETE /ansible/run?id=, POST /ansible/run/clear?id=
                   GET /ansible/run/queue, DELETE /ansible/run/queue (auto-run queue)
API Tokens:       GET/POST /tokens, DELETE /tokens/{id} (persistent Bearer token CRUD)
Webhooks:         GET/POST /webhooks, PUT/DELETE /webhooks/{id}, POST /webhooks/{id}/test
Event Log:        GET /events?category=&actor=&resource=&since=&limit=&before= (audit trail query)
Chat / LLM:       POST /chat (SSE streaming), GET/PUT /chat/config, GET /chat/models
Config Bundle:    GET /config/export (JSON download of settings + templates + playbooks)
                   POST /config/import (validate, preserve local credentials for matching destinations)
```

### Frontend Component Tree
```
App.vue
├── LoginPage.vue
├── AppHeader.vue
├── TreeSidebar.vue (host node, Cloud-Init, Ansible, Profiles, Schedules, API Tokens, Settings nodes, group folders, VM list, context menus, multi-select + bulk actions)
│   ├── ContextMenu.vue (reusable right-click menu)
│   ├── CloneVmModal.vue
│   ├── ConfirmModal.vue
│   ├── GroupNameModal.vue (create/rename group)
│   └── MoveToGroupModal.vue (assign VM to group)
├── CloudInitPanel.vue (outside Transition — CodeMirror conflict, cloud-init reference link)
│   └── CloudInitEditor.vue (CodeMirror 6 + js-yaml linter + cloud-init key/type validation + autocomplete)
├── AnsiblePanel.vue (playbook library, multi-VM target picker, output and run controls)
│   └── PlaybookEditor.vue (CodeMirror 6 YAML editor, no cloud-init validation)
├── ProfilesPanel.vue (launch profile management — create/edit/delete profiles)
├── SchedulesPanel.vue (scheduled operations — start/stop VMs, run playbooks on time + day schedule)
├── ApiTokensPanel.vue (two tabs: token CRUD + API quick-reference guide)
├── WebhooksPanel.vue (webhook CRUD — category/result filters, enable/disable, test button)
├── EventLogPanel.vue (persistent audit trail — filterable by category/actor/resource/time)
├── HostPanel.vue (dashboard cards, launch progress/failures)
│   └── CreateVmModal.vue (profile dropdown, playbook auto-run selector, save-as-profile)
├── VmDetailPanel.vue (tabbed)
│   ├── VmSummaryTab.vue + CloudInitStatus.vue + Sparkline.vue (resource timeline graphs)
│   ├── VmConsoleTab.vue (multi-tab container: tab bar + N ConsoleTerminal instances)
│   │   └── ConsoleTerminal.vue (single xterm.js + WebSocket session, power-on guard)
│   ├── VmSnapshotsTab.vue (clone from snapshot support)
│   ├── VmMountsTab.vue (Open on Host button + Browse Host… / Browse VM… pickers via PathBrowserModal)
│   ├── VmTransferTab.vue (file browser, power-on guard — shares `useFileList` composable with PathBrowserModal)
│   ├── VmConfigTab.vue
│   └── AnsiblePanel.vue (same component, scoped to the selected VM)
│       └── PlaybookEditor.vue
├── ChatPanel.vue (right-side blade, SSE streaming, confirmation banner)
│   ├── ChatMessage.vue (user/assistant bubbles, markdown rendering, tool status)
│   └── ChatSettingsModal.vue (provider presets, API key + Connect, model dropdown, read-only toggle)
├── StatusBar.vue
└── Toast.vue
```

### Async VM Launch Flow
1. POST /vms → returns 202 immediately, goroutine runs `multipass launch`
2. Launch tracker stores {name, status, error} in memory
3. The frontend polls GET /overview and GET /host/resources three seconds after each completed refresh.
4. Tree shows spinner for launches not yet in VM list; HostPanel shows progress banner
5. VMs appearing in multipass list with unknown state + active launch → tagged as "Creating"
6. Success clears the entry. Failures stay visible for five minutes or until dismissed.
<!-- GSD:architecture-end -->




<!-- GSD:profile-start -->
## Developer Profile

> Profile not yet configured. Run `/gsd:profile-user` to generate your developer profile.
> This section is managed by `generate-claude-profile` -- do not edit manually.
<!-- GSD:profile-end -->
