# PassGo Web

A web-based management interface for [Canonical Multipass](https://multipass.run/). Runs on the same machine as Multipass and provides a browser UI and REST API for managing virtual machines.

Modelled on the Proxmox/vSphere UI pattern: a tree sidebar for navigation, tabbed detail views, and a dashboard overview. Ships as a single binary with the frontend embedded — no separate web server or database required.

![PassGo Web Dashboard](screenshots/dashboard.png)

## Features

### VM Management

![VM Detail View](screenshots/vm-detail.png)

- **Create, start, stop, suspend, delete, and recover** instances from the browser
- **Clone** VMs (including from specific snapshots)
- **Resize** CPU, memory, and disk on existing VMs
- **Multi-select** VMs in the sidebar for bulk start/stop/delete operations
- **Async launch** — VM creation runs in the background with live progress tracking

### Dashboard & Monitoring
- **Host resource cards** showing CPU load, memory usage, and disk with sparkline history graphs
- **VM status counts** — total, running, stopped, suspended, deleted at a glance
- **Bulk actions** — Start All, Stop All, Purge Deleted, and Ansible Inventory download

### Web Terminal

![VM Console](screenshots/vm-console.png)

- **Browser-based shell** access to VMs via xterm.js and WebSocket
- **Persistent PTY sessions** — shell processes survive page refreshes and reconnects with 64KB scrollback replay
- **Multi-tab terminals** — open multiple independent shell sessions per VM

### Cloud-Init Templates

![Cloud-Init Editor](screenshots/cloud-init.png)

- **Built-in templates** for common setups (Docker, web server, dev essentials, etc.)
- **Custom templates** with full CRUD — create, edit, and delete your own
- **CodeMirror 6 YAML editor** with syntax highlighting, real-time validation, cloud-init key autocomplete, search (Ctrl+F), fullscreen mode, indent guides, and word wrap toggle
- Select templates when creating VMs to provision them automatically


### Ansible Integration

![Ansible](screenshots/ansible.png)


- **Playbook management** — create, edit, and store Ansible playbooks in the browser
- **Run playbooks** against VMs with target picker and SSE-streamed terminal output
- **Inventory generation** — export Ansible inventory YAML for your Multipass VMs
- **Auto-run queue** — attach playbooks to launch profiles so they run automatically after VM creation

### Launch Profiles
- **Save VM configurations** as reusable profiles (release, CPUs, memory, disk, cloud-init template, network, playbook, group assignment)
- **One-click launch** from saved profiles in the Create VM dialog
- **Save-as-profile** option when creating a VM to capture settings for reuse

### Scheduled Operations
- **Time-based automation** — schedule VM start/stop or playbook runs at specific times and days of the week
- **Execution history** — view the last 50 runs and per-VM errors. A queued playbook reports its final result in Ansible and the event log.

### VM Groups
- **Folder-based organization** — group VMs into collapsible folders in the sidebar tree
- **Group actions** — start, stop, or delete all VMs in a group from the context menu
- **Drag-and-drop assignment** — move VMs between groups
- **Group changes** — renaming updates VMs, launch profiles and schedules. Deleting a group unassigns VMs and profiles and disables its schedules. You can edit and re-enable them.

### File Transfer

![File Transfer View](screenshots/file-transfer.png)

- **Browser-based file browser** for navigating VM filesystems
- **Upload and download** files between host and VM

### Snapshots & Mounts
- **Create, restore, and delete** VM snapshots
- **Clone from snapshot** to create a new VM from a point-in-time state
- **Manage shared folders** between host and VMs

### AI Chat Assistant
- **LLM-powered management** — manage VMs using natural language through a built-in chat panel
- **Vercel AI Gateway quick setup** for multi-provider access via one OpenAI-compatible endpoint
- **Works with any OpenAI-compatible API** (OpenRouter, Ollama, etc.)
- **Native Codex/Claude Code CLI backends** that use the server user's local CLI login while PassGo still executes tools and confirmations
- **Tool-calling agent** with tools covering VM operations, cloud-init, groups, and more
- **Safety controls** — destructive operations require one-use approval of the exact pending actions in the same session. Approvals expire after five minutes. Read-only mode is also available.
- **SSE streaming** with markdown rendering

### API & Automation

![API](screenshots/api.png)

- **REST API** covering all VM, snapshot, mount, cloud-init, ansible, profile, schedule, and config operations
- **API tokens** — create persistent Bearer tokens for external automation (Postman collection included)
- **Webhooks** — receive HTTP POST notifications when events occur, with category/result filtering and optional HMAC-SHA256 signing
- **Config export/import** — back up and restore your settings, templates, and playbooks as a single JSON file

### Audit & Observability
- **Event log** — persistent audit trail of all state-changing operations with filtering by category, actor, resource, and time range
- **API call details** — expandable view of the underlying API call for each event

## Quick Start

Download the latest binary from [Releases](https://github.com/rootisgod/passgo-webui/releases), then:

```bash
chmod +x passgo-web-linux-amd64
./passgo-web-linux-amd64
```

The server starts on `http://127.0.0.1:8080`. On first run it prints a randomly generated password for `admin`. Save that password. Only its bcrypt hash is stored in `~/.passgo-web/config.json`. The `-username` and `-password` flags set the initial login when creating a new configuration. With an existing file, login and port overrides apply only until the server exits.

### Options

```
-port 9090       Listen on a specific port
-config path     Use a custom config file path
-username name   Set the login username
-password value  Set the login password
-version         Print version and exit
```

## Updating on Windows

With [Task](https://taskfile.dev/) installed, run the updater from the repository in Windows PowerShell 5.1.

```powershell
task update-binary-windows
```

This installs or updates `passgo-web.exe` in the repository root from the latest Windows x64 release. The updater checks the published SHA-256 and runs `--version` before stopping anything. An up-to-date copy keeps running.

A running standalone server restarts in the background with its original arguments and the executable's directory as its working directory. Use an absolute `-config` path if you normally launch from another directory. Close active terminal sessions before updating. A stopped or newly installed server stays stopped.

Use `BINARY` to select another installation. If a Windows service wrapper manages PassGo, also supply its registered `SERVICE_NAME` and use a PowerShell session with permission to control it.

```powershell
task update-binary-windows 'BINARY=C:\Apps\PassGo Web\passgo-web.exe' SERVICE_NAME=passgo-web
```

If the replacement or restart fails, the updater attempts to restore the previous executable and restart it if it was running.

## Building from Source

Requires Go 1.26.12+ and Node.js 20+.

```bash
npm ci --prefix frontend
npm run build:embed --prefix frontend
go build -o passgo-web ./cmd/server
```

Use `passgo-web.exe` as the output name on Windows. [Task](https://taskfile.dev/) users can run `task build` for all three steps. A clean checkout supports `go test ./...` without Node.js. A server built before the first `build:embed` serves only the API. Repeat the embed step after changing the frontend.

To test the Windows updater, run `Invoke-Pester .\scripts\update-binary-windows.Tests.ps1` in Windows PowerShell. The tests build a temporary executable and simulate downloads and service operations.

## Configuration

Config lives at `~/.passgo-web/config.json`. Key settings:

| Setting | Description |
|---------|-------------|
| `listen` | Address and port (default `127.0.0.1:8080`) |
| `cloud_init_dir` | Directory for custom cloud-init templates |
| `trust_proxy` | Trust `X-Forwarded-For` headers when behind a reverse proxy |
| `llm` | LLM chat config: `provider`, `base_url`, `api_key`, `model`, `read_only`. Defaults to Vercel AI Gateway; `AI_GATEWAY_API_KEY` may be provided server-side. Native `codex_cli` / `claude_code_cli` providers use the server user's CLI login. |
| `profiles` | Saved launch profiles |
| `schedules` | Scheduled operations |
| `webhooks` | Webhook notification endpoints |
| `api_tokens` | Hashed API tokens for external automation |
| `groups` / `vm_groups` | VM group definitions and assignments |

User cloud-init templates (`.yml` or `.yaml` files starting with `#cloud-config`) placed in the `cloud_init_dir` directory will appear in the template picker when creating VMs.

### AI Chat Providers

Open **Chat Settings** from the chat panel to choose a provider.

- **Vercel AI Gateway** is the default quick setup. It uses `https://ai-gateway.vercel.sh/v1` and can use either a saved API key or server-side `AI_GATEWAY_API_KEY`. The browser never receives the key.
- **OpenRouter/custom OpenAI-compatible** providers continue to use `base_url`, `api_key`, and `model`.
- **Ollama (local)** continues to use a local OpenAI-compatible base URL such as `http://localhost:11434/v1`.
- **ChatGPT (Codex CLI)** and **Claude Code** use the server user's existing CLI login. Run `codex login status` or `claude auth status` as the same OS user that runs PassGo Web, then select the detected login in Chat Settings. PassGo does not read CLI token files; it only checks auth status and invokes the CLI as a model backend.

Native CLI providers still route all VM actions through PassGo's existing tool executor, read-only mode, and destructive-action confirmation flow.

The reusable provider settings UI and backend support has been extracted to [iaingblack/llm-kit](https://github.com/iaingblack/llm-kit). PassGo's local boundary notes are in [docs/llm-settings-kit.md](docs/llm-settings-kit.md).

## API

Paths below are relative to `/api/v1`. Use a session cookie or `Authorization: Bearer <token>`. Login and version are public. A VM proxy rule can also authorize access to its own target using a proxy access token.

- **Dashboard** — `GET /overview` returns VMs, launches, groups, assignments, VM templates and profiles together. If Multipass is unavailable, the response includes `inventoryError` and `vms: null`. Keep the last known VM list until the next successful refresh.
- **Launch** — `POST /vms` accepts a `profile` ID. Omit `cloudInit`, `network` or `playbook` to inherit the profile value. Send `""` to clear it for this launch. The aliases `memory_mb`, `disk_gb` and `cloud_init` are accepted alongside `memoryMB`, `diskGB` and `cloudInit`. Use a `builtin:` identifier, template filename or path from the picker for cloud-init. Arbitrary host paths are rejected.
- **Playbooks** — `POST /ansible/run` takes a `playbook` filename and selected `vms` or `groups`. A successful submission returns HTTP 202 with a run `id`. Pass that ID when streaming, cancelling or clearing so a later run cannot be affected. The final `done` event includes `exit_code`, including zero on success. An empty group never selects the entire inventory.
- **Restore** — Import replaces the collections supplied in a bundle, including empty arrays and objects. Older bundles can omit collections to leave them unchanged. Review the included templates and playbooks before sharing a backup. Their contents may contain secrets.

<details>
<summary>Full API reference</summary>

| Endpoint | Method | Description |
|----------|--------|-------------|
| **Auth** | | |
| `/auth/login` | POST | Log in |
| `/auth/logout` | POST | Log out |
| `/version` | GET | Server version |
| `/overview` | GET | Dashboard inventory and launch metadata |
| **VMs** | | |
| `/vms` | GET | List all VMs |
| `/vms` | POST | Create a VM |
| `/vms/{name}` | GET | VM details |
| `/vms/{name}` | DELETE | Delete a VM |
| `/vms/{name}/start` | POST | Start |
| `/vms/{name}/stop` | POST | Stop |
| `/vms/{name}/suspend` | POST | Suspend |
| `/vms/{name}/recover` | POST | Recover deleted VM |
| `/vms/{name}/clone` | POST | Clone |
| `/vms/{name}/exec` | POST | Execute a command, e.g. `{"command":["uname","-a"]}` |
| `/vms/{name}/ssh-key` | POST | Install an SSH public key |
| `/vm-templates` | GET | List VMs marked as templates |
| `/vms/{name}/template` | PUT | Set VM template status |
| `/vms/{name}/vnc` | WebSocket | Connect to a guest VNC server |
| `/vms/{name}/files` | GET/POST | Download/upload a guest file |
| `/vms/{name}/files/ls` | GET | List a guest directory |
| `/vms/{name}/files/mkdir` | POST | Create a guest directory |
| `/vms/{name}/config` | GET/PUT | Read/resize CPU, memory, disk |
| `/vms/{name}/cloud-init/status` | GET | Cloud-init status |
| `/vms/start-all` | POST | Start all VMs |
| `/vms/stop-all` | POST | Stop all VMs |
| `/vms/purge` | POST | Purge deleted VMs |
| **Snapshots** | | |
| `/vms/{name}/snapshots` | GET/POST | List/create snapshots |
| `/vms/{name}/snapshots/{snap}/restore` | POST | Restore snapshot |
| `/vms/{name}/snapshots/{snap}` | DELETE | Delete snapshot |
| **Mounts** | | |
| `/vms/{name}/mounts` | GET/POST/DELETE | Manage mounts |
| `/vms/{name}/mounts/open` | POST | Open a mounted directory on the host |
| **Shell** | | |
| `/vms/{name}/shell/sessions` | GET/POST | List/create shell sessions |
| `/vms/{name}/shell/sessions/{id}` | DELETE | Delete session |
| `/vms/{name}/shell/{id}` | WebSocket | Interactive shell |
| **Cloud-Init** | | |
| `/cloud-init/templates` | GET/POST | List/create templates. Use `?managed=true` to include drafts and restrict custom entries to the editor directory. |
| `/cloud-init/templates/{name}` | GET/PUT/DELETE | Read/update/delete a template. GET accepts `?source=builtin` or `?source=custom` when names coincide. |
| **Ansible** | | |
| `/ansible/playbooks` | GET/POST | List/create playbooks |
| `/ansible/playbooks/{name}` | GET/PUT/DELETE | Read/update/delete a playbook |
| `/ansible/run` | POST | Start a background run |
| `/ansible/run/status` | GET | Current or most recent run |
| `/ansible/run/output?id={id}` | GET | Replay and follow run output (SSE) |
| `/ansible/run?id={id}` | DELETE | Cancel an active run |
| `/ansible/run/clear?id={id}` | POST | Clear a finished run |
| `/ansible/inventory` | GET | Generate inventory YAML |
| `/ansible/status` | GET | Check ansible-playbook installed |
| `/ansible/run/queue` | GET/DELETE | Auto-run queue |
| **Groups** | | |
| `/groups` | GET/POST | List/create groups |
| `/groups/{name}` | PUT/DELETE | Rename/delete group |
| `/groups/assign` | PUT | Assign VM to group |
| `/groups/reorder` | PUT | Reorder groups |
| **Profiles** | | |
| `/profiles` | GET/POST | List/create profiles |
| `/profiles/{id}` | PUT/DELETE | Update/delete profile |
| **Schedules** | | |
| `/schedules` | GET/POST | List/create schedules |
| `/schedules/{id}` | PUT/DELETE | Update/delete schedule |
| `/schedules/{id}/run` | POST | Run now and return the history entry. Check `result` for `success`, `partial`, `failed`, `no_targets` or `queued`. |
| `/schedules/history` | GET | Recent execution history |
| **Tokens** | | |
| `/tokens` | GET/POST | List/create API tokens |
| `/tokens/{id}` | DELETE | Revoke token |
| **Webhooks** | | |
| `/webhooks` | GET/POST | List/create webhooks |
| `/webhooks/{id}` | PUT/DELETE | Update/delete webhook |
| `/webhooks/{id}/test` | POST | Send test event |
| **Events** | | |
| `/events` | GET | Query event log (filters: category, actor, resource, since, before, limit) |
| **Chat** | | |
| `/chat` | POST | LLM chat (SSE stream) |
| `/chat/config` | GET/PUT | LLM configuration |
| `/chat/models` | GET | List available models |
| `/chat/native-auth` | GET | Detect server-side Codex/Claude CLI login status |
| **Config** | | |
| `/config/vm-defaults` | GET/PUT | Read/update launch defaults |
| `/config/export` | GET | Export settings + templates + playbooks |
| `/config/import` | POST | Import from exported bundle |
| **Other** | | |
| `/host/resources` | GET | Host CPU, memory and disk usage |
| `/host/home` | GET | Host home directory |
| `/host/files/ls` | GET | Browse host directories |
| `/images` | GET | Available VM images |
| `/networks` | GET | Available networks |
| `/launches` | GET | Active launches and failures from the last five minutes |
| `/launches/{name}` | DELETE | Dismiss a failed launch |
| **VM proxy** | | |
| `/proxy-rules` | GET/POST | List/create proxy rules |
| `/proxy-rules/{id}` | PUT/DELETE | Update/delete a proxy rule |
| `/proxy-rules/cleanup` | POST | Clean up stale rules |
| `/proxy/vms/{name}/{port}/…` | HTTP | Forward requests through a proxy rule |

</details>

A downloadable Postman collection is available from the API Tokens tab in the UI.

## Running as a Service (Ubuntu/systemd)

On Ubuntu, you can run PassGo Web as a systemd service so it starts automatically on boot. The service runs as root because Multipass requires root-level access to its daemon socket.

### 1. Install the binary

```bash
sudo cp passgo-web-linux-amd64 /usr/local/bin/passgo-web
sudo chmod +x /usr/local/bin/passgo-web
```

### 2. Create the systemd unit

```bash
sudo tee /etc/systemd/system/passgo-web.service > /dev/null <<'EOF'
[Unit]
Description=PassGo Web - Multipass Management UI
After=network.target snap.multipass.multipassd.service
Wants=snap.multipass.multipassd.service

[Service]
Type=simple
Environment=HOME=/root
ExecStart=/usr/local/bin/passgo-web
Restart=on-failure
RestartSec=5

[Install]
WantedBy=multi-user.target
EOF
```

### 3. Enable and start

```bash
sudo systemctl daemon-reload
sudo systemctl enable passgo-web
sudo systemctl start passgo-web
```

### 4. Check status and logs

```bash
systemctl status passgo-web
journalctl -u passgo-web -f
```

Config is created at `/root/.passgo-web/config.json` on first run. Retrieve the generated initial password from `journalctl -u passgo-web`. The default listener is loopback only. For remote use, place an HTTPS reverse proxy in front of it, or connect through an SSH tunnel (`ssh -L 8080:127.0.0.1:8080 <your-server>`). To deliberately expose the HTTP listener to your LAN, set `listen` to `:8080` in the config and restart the service. Set `trust_proxy` only when requests reach PassGo through your trusted reverse proxy.

### Uninstall

```bash
sudo systemctl stop passgo-web
sudo systemctl disable passgo-web
sudo rm /etc/systemd/system/passgo-web.service
sudo rm /usr/local/bin/passgo-web
sudo systemctl daemon-reload
```

### Development checks

```bash
go test -race ./...
go vet ./...
go run golang.org/x/vuln/cmd/govulncheck@v1.7.0 ./...
npm test --prefix frontend
npm audit --prefix frontend
npm run build --prefix frontend
```

### Using Task

If you have [Task](https://taskfile.dev/) installed and have built from source:

```bash
sudo task service-install    # build, install binary, enable and start
sudo task service-remove     # stop, disable, remove everything
sudo task service-restart    # restart after deploying a new build
task service-status          # show service status
task service-logs            # follow live logs
```

## Security

- Password authentication with bcrypt hashing (plaintext passwords auto-migrated on startup)
- Session-based auth for the browser UI, Bearer token auth for API access
- Login rate limiting (5/min) and API rate limiting (30/min on chat and VM creation)
- CSP security headers
- `trust_proxy` config flag to control `X-Forwarded-For` header trust
- File transfer paths validated against directory traversal
- PTY session IDs use crypto/rand
- Config export excludes login credentials, API tokens, proxy token hashes, webhook signing secrets and provider API keys. Import validates changes before publishing them and clears provider keys when their origin changes.
- SSH forwarding expiry closes both the listener and established forwarded connections without requiring UI polling
- Uploads are limited to 32 MiB per file; config imports to 10 MiB
- New installations bind to loopback and generate an unpredictable initial password

## Tech Stack

- **Backend:** Go with embedded frontend (`go:embed`), single binary
- **Frontend:** Vue 3 + Vite + Tailwind CSS + Pinia
- **Terminal:** xterm.js over WebSocket with persistent PTY sessions
- **Editor:** CodeMirror 6 with YAML syntax, linting, and autocomplete
- **Icons:** Lucide

## License

MIT
