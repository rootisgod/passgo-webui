# PassGo Web code review, 23 December 2026

Reviewed the Windows and Unix builds, Go server, Multipass client, Vue dashboard, automation and backup paths from revision `855478a`. The findings below are fixed in this working tree. Severity reflects the impact before each fix.

## Highest impact

| Finding | Change | Regression test |
| --- | --- | --- |
| **High** — An empty Ansible group could expand to every running VM. | [Resolve selected targets before admission](../internal/api/handlers_ansible_run.go#L89). Reject empty selections, exclude templates and scope stream and control requests by run ID. | [Empty target selection](../internal/api/handlers_ansible_test.go#L16) |
| **High** — A failed disk write could leave configuration changes active and a later save could persist them. | [Save a private copy before publishing changes](../internal/api/config_updates.go#L13). Keep startup overrides out of persisted credentials. | [Failed saves](../internal/api/config_updates_test.go#L15) and [temporary login](../internal/config/config_test.go#L562) |
| **High** — A malformed or stale VM inventory could remove group assignments and template protection. | [Check inventory completeness and compare metadata before cleanup](../internal/api/inventory.go#L40). The dashboard retains its last successful inventory during outages. | [Partial responses](../internal/api/inventory_test.go#L56) |
| **High** — A failed download could look like a valid empty or truncated file. | [Delay success until data arrives and abort interrupted responses](../internal/api/handlers_transfers.go#L26). Guest listings preserve spaces in filenames. | [Partial download](../internal/api/handlers_transfers_test.go#L44) |
| **High** — Some chat actions bypassed template protections. | [Apply protection checks in the tool executor](../internal/api/llm_executor.go). Require confirmation for group deletion and check the entire batch against the tool budget before execution. | [Protected actions](../internal/api/llm_actions_test.go#L16) and [batch limits](../internal/api/llm_actions_test.go#L77) |

## Other fixes

- **VM launches** — Create and clone now [reserve the destination](../internal/api/launches.go#L60) together. [Launch options](../internal/api/handlers_vms.go#L57) distinguish inherited values from explicitly cleared options. Cloud-init references must identify a built-in or a discovered template.
- **Schedules** — [Slow jobs](../internal/api/scheduler.go#L81) no longer block the next scheduled minute. Manual runs return the recorded outcome. [Deleting a group](../internal/config/groups.go#L52) detaches its profiles and disables its schedules so reusing the name cannot restart them automatically.
- **Backups and editors** — [Exports](../internal/api/handlers_configbundle.go#L72) report unreadable libraries. Explicit empty collections clear old settings. Local credentials stay local. User-authored YAML and webhook URLs may still contain secrets. [Concurrent writes](../internal/api/yaml_files.go#L36) use the same rules for REST and chat.
- **Dashboard** — [One overview request](../internal/api/inventory.go#L24) and a host metrics request replace six refresh calls. [Windows metrics](../pkg/multipass/host_windows.go#L67) use native APIs. CPU usage appears after a second sample.
- **Build** — Go tests work before the frontend is built. Use Go 1.26.12 or later and `task build` for the embedded UI. See the [build and API notes](../README.md#building-from-source).

## Verification

- Windows `task test-all` on a clean copy passed 215 top-level Go tests and 19 frontend tests. Windows skipped the symlink test due to local privileges. That test passed on Linux. Linux `go test -race -count=1 ./...` passed all five packages.
- `go vet`, Staticcheck, `go mod verify`, `go mod tidy -diff`, `govulncheck`, `npm audit` and both Vite builds passed. The standalone and embedded outputs matched byte for byte.
- `task build-all` produced Linux and macOS amd64 and arm64 binaries and a Windows amd64 binary. Only the Windows binary was exercised in a browser.
- The browser run used isolated settings, local Multipass and Ansible command substitutes, and a simulated chat stream. It covered login, profile overrides, launching, playbook output, guest files, template editing, schedules, export, chat cancellation, outage recovery and logout. Three process starts verified saved settings and temporary login overrides. Live guest operations and external model providers remain unverified.
