# CLI Reference

```text
Usage: quota-wake <command> [flags]
```

## Subcommands

### `setup`

One-step onboarding command invoked automatically by `install.sh` and `install.ps1`. Scans the environment, writes `config.yaml` with embedded `agent_instructions` (unless already present), and installs/syncs the OS scheduler.

```sh
quota-wake setup [--config <path>] [--dry-run] [--force]
```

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
- **Windows:** Task Scheduler (`schtasks`).

```sh
quota-wake schedule <install|sync|status|remove> [--config <path>]
```

| Subcommand | Description |
| :--- | :--- |
| `install` | Install or enable the scheduled job. |
| `sync` | Re-apply `schedule.daily_at` / `schedule.interval` from `config.yaml`. |
| `status` | Show whether the scheduled job is active. |
| `remove` | Disable and remove the scheduled job. |

---

### `self-update`

Checks GitHub Releases for a newer version of `quota-wake`, verifies the SHA-256 checksum against `checksums.txt`, and atomically replaces the current binary.

```sh
quota-wake self-update [--check]
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--check` | `false` | Only check whether an update is available without installing it. |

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
