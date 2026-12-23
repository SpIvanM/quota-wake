<p align="right">
  <strong>English</strong> | <a href="README.ru.md">Русский</a>
</p>

<p align="center">
  <img src="docs/assets/logo.svg" alt="quota-wake logo" width="112" height="112">
</p>

<h1 align="center">quota-wake</h1>

<p align="center">
  Single-binary Go CLI that checks AI CLI quotas (<code>agy</code>, <code>codex</code>) and sends a minimal warmup <strong>only</strong> when a quota window is strictly at 100% remaining.
</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-blue.svg" alt="MIT License"></a>
  <a href="https://github.com/SpIvanM/quota-wake/actions/workflows/ci.yml"><img src="https://github.com/SpIvanM/quota-wake/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/SpIvanM/quota-wake/releases"><img src="https://img.shields.io/github/v/release/SpIvanM/quota-wake" alt="Release"></a>
  <a href="https://spivanm.github.io/quota-wake/"><img src="https://img.shields.io/badge/docs-MkDocs%20Material-526CFE?logo=materialformkdocs&logoColor=white" alt="Docs"></a>
</p>

---

Many AI coding CLIs start their rolling/weekly quota reset timer only after the **first request** in a fresh window. `quota-wake` discovers all of your CLI accounts across Linux, WSL, macOS, and Windows, checks them sequentially on a schedule, and triggers a single minimal ping strictly when remaining quota is **100%** — never wasting tokens on active windows.

## Quick Install

### Linux / WSL / macOS

```sh
curl -fsSL https://raw.githubusercontent.com/SpIvanM/quota-wake/main/scripts/install.sh | sh
```

### Windows (PowerShell)

```powershell
irm https://raw.githubusercontent.com/SpIvanM/quota-wake/main/scripts/install.ps1 | iex
```

Both installers download the static release binary, verify its SHA-256 checksum, and run `quota-wake setup` to discover your environment, write `config.yaml` with embedded `agent_instructions`, and register a daily schedule.

## How It Works

```mermaid
flowchart TD
    A[Load config.yaml & acquire run.lock] --> B[Next enabled target]
    B --> C{check_interval elapsed?}
    C -- No --> D[Skip: interval]
    C -- Yes --> E[Check quota sequentially]
    E -- Error --> F[Log error & continue]
    E -- "< 100% remaining" --> G[Skip: already_active]
    E -- "100% remaining" --> H{--dry-run?}
    H -- Yes --> I[Report WOULD_WARMUP]
    H -- No --> J[Send minimal warmup prompt]
    J --> K[Record result in state.json]
    D --> L{More targets?}
    F --> L
    G --> L
    I --> L
    K --> L
    L -- Yes --> B
    L -- No --> M[Release lock & print report]
```

### Non-Negotiable Guarantees

- **Strict 100%-only warmup:** Never invokes an LLM unless `!disabled && remaining_fraction >= 0.999` (`agy`) or `used_percent == 0` (`codex`).
- **Sequential execution:** Targets run one at a time to avoid auth/proxy races; an error on one target never aborts the rest.
- **Secret hygiene:** Tokens from `auth.json` or OAuth headers are never logged, printed, or written to `state.json` or `config.yaml`.
- **Zero runtime dependencies:** Static `CGO_ENABLED=0` binary for Linux, Windows, and macOS.

## Supported Providers

| Provider | Discovery & Environments | Quota Check | Warmup Invocation |
| :--- | :--- | :--- | :--- |
| **`agy`** (Antigravity CLI) | `agy`, `agy-0..9`, multi-user Linux/WSL (`sudo -n -u`), WSL↔Windows bridge | `agy usage --json` per quota group | Hardened `agy -p --mode plan --disable-slash-commands --sandbox` in an empty temp dir |
| **`codex`** (OpenAI Codex CLI) | Local `codex`, multi-user Linux/WSL, Windows/WSL bridge | `wham/usage` endpoint (via `auth.json`) with latest session JSONL fallback | Hardened `codex exec -s read-only --ephemeral --skip-git-repo-check --ignore-user-config --ignore-rules --no-subagents --disable ... -C <tmp>` |

## Configuration

`quota-wake init` / `quota-wake setup` writes a commented YAML file (`~/.config/quota-wake/config.yaml` on Linux/macOS, `%APPDATA%\quota-wake\config.yaml` on Windows) containing embedded `agent_instructions` so AI coding agents can update schedules safely:

```yaml
version: 1
agent_instructions: |
  How to edit this config safely:
  - Enable/disable a target: set targets[].enabled to true or false.
  - Change how often a target is checked: set targets[].check_interval (Go duration, e.g. "6h", "12h", "24h").
  - Change the global daily run time: set schedule.daily_at ("HH:MM", 24-hour local time) or schedule.interval (e.g. "12h").
  - Change the warmup prompt: set warmup.prompt globally or targets[].prompt per target.
  - Pin a model for an agy target: set targets[].model (leave empty to auto-select from the 100% quota group).
  - Never put OAuth tokens or auth.json secrets into this file.
  - After editing, apply schedule changes and verify with:
      quota-wake schedule sync
      quota-wake run --dry-run
schedule:
  daily_at: "09:00"
warmup:
  prompt: "Do not read any files or skills and just say `Hello!` in response"
  timeout: 45s
targets:
  - id: agy-local
    provider: agy
    env: local
    binary: agy
    check_interval: 24h
    enabled: true
  - id: codex-local
    provider: codex
    env: local
    binary: codex
    check_interval: 24h
    enabled: true
```

## CLI Commands

| Command | Description |
| :--- | :--- |
| `quota-wake setup` | Scan environment, generate `config.yaml`, and install/sync the system schedule |
| `quota-wake scan` | Discover local, `sudo`, WSL, and Windows CLI targets |
| `quota-wake init` | Scan environment and generate `config.yaml` with `agent_instructions` |
| `quota-wake status` | Show live quota status without triggering warmups |
| `quota-wake run` | Check quotas sequentially and warm up targets strictly at 100% |
| `quota-wake schedule` | Sync, inspect, or uninstall the OS scheduler (`systemd`, `cron`, `launchd`, `schtasks`) |
| `quota-wake self-update` | Update the binary from GitHub Releases with SHA-256 verification |
| `quota-wake help-agent` | Print concise instructions for AI coding agents managing `quota-wake` |
| `quota-wake version` | Print version information |

## Documentation

Full documentation, configuration reference, provider details, and AI agent workflows are available at **[spivanm.github.io/quota-wake](https://spivanm.github.io/quota-wake/)**.

## License

[MIT](LICENSE) © 2026 SpIvanM
