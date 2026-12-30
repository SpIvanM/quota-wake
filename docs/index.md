# quota-wake

<p align="center">
  <img src="assets/logo.svg" alt="quota-wake logo" width="120" height="120">
</p>

**quota-wake** is a single-binary Go CLI (`CGO_ENABLED=0`) that checks AI coding CLI quotas (`agy`, `codex`) and triggers a minimal warmup **only** when a quota window is strictly at **100% remaining**.

Many AI CLI subscriptions start the rolling or weekly quota reset countdown only after the **first request** in a fresh window. `quota-wake` discovers every profile on your machine (local, `sudo` multi-user, WSL distros, Windows bridges), checks them sequentially on a schedule, and wakes up untouched 100% timers automatically — without burning tokens on active windows.

## Quickstart

=== "Linux / WSL / macOS"

    ```sh
    curl -fsSL https://raw.githubusercontent.com/SpIvanM/quota-wake/main/scripts/install.sh | sh
    ```

=== "Windows (PowerShell)"

    ```powershell
    irm https://raw.githubusercontent.com/SpIvanM/quota-wake/main/scripts/install.ps1 | iex
    ```

The installer downloads the latest static binary from GitHub Releases, verifies its SHA-256 checksum, and runs `quota-wake setup` to:

1. Scan your environment for `agy`, `agy-0..9`, multi-user WSL/Linux accounts, Windows targets, and `codex`.
2. Generate `config.yaml` with safe defaults and embedded `agent_instructions`.
3. Install and sync the OS scheduler (`systemd` timer / `cron` / Windows Task Scheduler).

Verify at any time without invoking any LLM:

```sh
quota-wake status
quota-wake run --dry-run
```

## How It Works

```mermaid
flowchart TD
    A[Load config.yaml & run.lock] --> B[Next enabled target]
    B --> C{check_interval elapsed?}
    C -- No --> D[Skip: interval]
    C -- Yes --> E[Check quota]
    E -- Error --> F[Record error & continue]
    E -- "< 100% remaining" --> G[Skip: already_active]
    E -- "100% remaining" --> H{--dry-run?}
    H -- Yes --> I[WOULD_WARMUP]
    H -- No --> J[Minimal warmup prompt]
    J --> K[Update state.json]
    D --> L{More targets?}
    F --> L
    G --> L
    I --> L
    K --> L
    L -- Yes --> B
    L -- No --> M[Release lock & report]
```

## Non-Negotiable Guarantees

!!! info "Strict 100%-only invariant"
    An LLM warmup call is **never** sent unless a quota bucket/window is strictly untouched:

    - **`agy`:** `!disabled && remaining_fraction >= 0.99999`
    - **`codex`:** `used_percent == 0`

    Any window below 100% is skipped immediately with `already_active`.

- **Sequential execution:** Targets are processed one at a time to prevent `auth.json` or proxy race conditions. An error on one target never stops the remaining targets.
- **Secret hygiene:** OAuth tokens and `auth.json` secrets are never logged, printed, or serialized into `state.json` or `config.yaml`.
- **Single static binary:** Built with `CGO_ENABLED=0` and zero runtime dependencies.

## Next Steps

- [Installation](installation.md) — OS-specific installation, building from source, and `self-update`.
- [Configuration](configuration.md) — Full YAML schema, schedules, per-target intervals, and `auto_update`.
- [Providers](providers.md) — Deep dive into `agy`, `codex`, multi-user/WSL bridges, and extending providers.
- [AI Agent Guide](agent-guide.md) — How coding agents read `agent_instructions` and safely modify configs.
- [CLI Reference](cli-reference.md) — Complete subcommand and flag documentation.
