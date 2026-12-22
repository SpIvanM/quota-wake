# AI Agent Guide

`quota-wake` is designed to be operated effortlessly by both humans and AI coding agents. Every generated `config.yaml` embeds self-contained instructions under `agent_instructions`, and the CLI provides `quota-wake help-agent` for quick machine-readable orientation.

## Embedded `agent_instructions`

When `quota-wake init` or `quota-wake setup` writes `config.yaml`, it includes:

```yaml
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
```

## Safe Workflow for AI Agents

When a user asks an agent to adjust `quota-wake` (for example: *"check `agy-0` every 6 hours"*, *"disable the `h` account"*, or *"move the daily run to 08:30"*), the agent should follow this sequence:

1. **Locate and read `config.yaml`** (default `~/.config/quota-wake/config.yaml` on Linux/WSL/macOS or `%APPDATA%\quota-wake\config.yaml` on Windows).
2. **Read `agent_instructions`** inside the file (or run `quota-wake help-agent`).
3. **Make the minimal targeted edit** in `config.yaml`:
   - Toggle a target: change `targets[].enabled`.
   - Change polling frequency: change `targets[].check_interval` (valid positive Go duration like `"6h"`, `"12h"`, `"24h"`).
   - Change global schedule: update `schedule.daily_at` (`"HH:MM"`) or `schedule.interval`.
   - Pin an `agy` model: set `targets[].model` (or leave `""` for auto-selection).
   - Override warmup prompt: update `warmup.prompt` or `targets[].prompt`.
4. **Apply schedule changes** if `schedule.*` changed:
   ```sh
   quota-wake schedule sync
   ```
5. **Verify without triggering any LLM calls:**
   ```sh
   quota-wake run --dry-run
   ```
6. **Inspect live status** if needed:
   ```sh
   quota-wake status --json
   ```

## Common Guardrails

!!! warning "Rules for automated edits"
    - **Never** add OAuth tokens, API keys, or `auth.json` contents into `config.yaml`.
    - **Never** delete `state.json` just to test — use `quota-wake run --dry-run --force` instead.
    - **Always** validate changes with `quota-wake run --dry-run` before running a live warmup.
    - Prefer `--json` flags (`scan --json`, `status --json`, `run --json`) when parsing output programmatically.
