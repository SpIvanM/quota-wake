# CLI Reference

```text
Usage: quota-wake <command> [flags]
```

## Subcommands

### `setup`

One-step onboarding command invoked automatically by `install.sh` and `install.ps1`. Scans the environment, writes `config.yaml` with embedded `agent_instructions` (unless already present), and installs/syncs the OS scheduler.

```sh
quota-wake setup [--config <path>] [--force] [--keep-config] [--dry-run]
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--config` | OS default | Explicit path to `config.yaml`. |
| `--force` | `false` | Overwrite an existing `config.yaml`. |
| `--keep-config` | `false` | Keep existing `config.yaml` and only sync the scheduler. |
| `--dry-run` | `false` | Preview config and scheduler actions without mutating the system. |

---

### `scan`

Discovers local, `sudo`, WSL, and Windows CLI targets without writing any files or calling any LLM.

```sh
quota-wake scan [--json]
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--json` | `false` | Output discovered targets as formatted JSON. |

---

### `init`

Scans the environment and generates `config.yaml` with defaults and embedded `agent_instructions`.

```sh
quota-wake init [--config <path>] [--force] [--dry-run]
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--config` | OS default | Explicit path to `config.yaml`. |
| `--force` | `false` | Overwrite an existing `config.yaml`. |
| `--dry-run` | `false` | Print generated YAML to stdout without writing a file. |

---

### `status`

Checks live quota status sequentially for configured targets **without** triggering any warmup calls.

```sh
quota-wake status [--config <path>] [--target <id>] [--json]
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--config` | OS default | Explicit path to `config.yaml`. |
| `--target` | `""` | Filter to a single target ID. |
| `--json` | `false` | Output report as JSON. |

---

### `run`

Acquires `run.lock`, checks enabled targets sequentially, respects per-target `check_interval` via `state.json`, and sends a minimal warmup **strictly** when a quota window is at 100%.

```sh
quota-wake run [--config <path>] [--dry-run] [--force] [--target <id>] [--json]
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--config` | OS default | Explicit path to `config.yaml`. |
| `--dry-run` | `false` | Simulate warmups (`WOULD_WARMUP`) without invoking LLMs or saving `state.json`. |
| `--force` | `false` | Ignore per-target `check_interval` for this run. |
| `--target` | `""` | Filter to a single target ID. |
| `--json` | `false` | Output run report as JSON. |

---

### `schedule`

Idempotently manages the system scheduler based on `schedule.daily_at` or `schedule.interval` in `config.yaml`:

- **Linux / WSL:** `systemd` user timer (with `cron` fallback when systemd is unavailable).
- **macOS:** `launchd` LaunchAgent.
- **Windows:** Task Scheduler (`schtasks`).

```sh
quota-wake schedule <sync|status|uninstall> [--config <path>] [--dry-run]
```

| Subcommand | Description |
| :--- | :--- |
| `sync` | Install or re-apply `schedule.daily_at` / `schedule.interval` from `config.yaml`. |
| `status` | Show whether the scheduled job is active. |
| `uninstall` | Disable and remove the scheduled job. |

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--config` | OS default | Explicit path to `config.yaml`. |
| `--dry-run` | `false` | Preview scheduler changes without mutating the OS. |

---

### `self-update`

Checks GitHub Releases for a newer version of `quota-wake`, verifies the SHA-256 checksum against `checksums.txt`, and atomically replaces the current binary.

```sh
quota-wake self-update [--config <path>] [--check] [--version <tag>] [--repo <owner/repo>]
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--config` | OS default | Explicit path to `config.yaml` (used to read `auto_update.repo`). |
| `--check` | `false` | Only check whether an update is available without installing it. |
| `--version` | `""` | Install a specific release tag (e.g. `v0.2.0`). |
| `--repo` | `auto_update.repo` | Override the GitHub `owner/repo` source. |

---

### `help-agent`

Prints concise, structured guidance for AI coding agents inspecting or editing `quota-wake` configuration and schedules.

```sh
quota-wake help-agent
```

---

### `version`

Prints the installed `quota-wake` version string.

```sh
quota-wake version
quota-wake --version
quota-wake -v
```
