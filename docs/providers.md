# Providers

`quota-wake` abstracts each AI CLI behind the `provider.Provider` interface (`internal/provider/provider.go`), allowing consistent quota normalization, strict 100% gating, and sequential execution.

## Antigravity CLI (`agy`)

### Discovery

The scanner (`internal/discovery`) detects:

- Primary `agy` binary on `PATH` and standard user directories.
- Multi-profile wrappers `agy-0` through `agy-9` (e.g. `~/.local/bin/agy-0`).
- Multi-user Linux/WSL accounts under `/home/*` (configured with `env: sudo`).
- Cross-OS bridges: WSL distributions from Windows (`env: wsl`) and Windows binaries from WSL (`env: windows`).

Duplicate targets resolving to the same underlying account/binary environment are deduplicated automatically.

### Quota Check & 100% Rule

- Executes `agy usage --json`.
- Parses each quota group and its buckets (`remaining_fraction`, `disabled`, `window`, `reset_time`).
- A bucket qualifies for warmup **only** when:

  ```text
  !disabled && remaining_fraction >= 0.99999
  ```

- If a bucket is disabled or below 99.999% remaining, it is marked as already active and skipped.

### Warmup Execution

- Selects a model from the 100% quota group (or uses `targets[].model` if pinned in `config.yaml`).
- Invokes a minimal hardened prompt in an isolated empty temporary directory (no `AGENTS.md`, `.gemini`, or project rules):

  ```sh
  agy -p "<prompt>" --output-format text --print-timeout 45s --mode plan --disable-slash-commands --sandbox [--model <model>]
  ```

- `--mode plan` runs read-only planning mode, `--disable-slash-commands` disables slash command and skill expansion in print mode, and `--sandbox` enables terminal sandbox restrictions.
- Never logs authentication tokens or raw headers.

---

## OpenAI Codex CLI (`codex`)

### Discovery

The scanner detects:

- Local `codex` executable on `PATH` and standard install paths.
- Multi-user Linux/WSL accounts with Codex installations or `~/.codex`.
- Cross-OS Windows/WSL bridges.

### Quota Check & 100% Rule

1. **Primary source (`wham/usage`):** Reads the target's `auth.json` at runtime (tokens are kept strictly in memory and never logged) and queries `https://chatgpt.com/backend-api/wham/usage`.
2. **Fallback source (session JSONL):** If the API request fails or is unavailable, `quota-wake` falls back to parsing the most recent `~/.codex/sessions/**/*.jsonl` file for rate-limit window snapshots.
3. A window qualifies for warmup **only** when:

   ```text
   used_percent == 0
   ```

### Warmup Execution

- Runs a minimal hardened ephemeral invocation in an isolated empty temporary directory (no `AGENTS.md`, `.codex` project config, or rules):

  ```sh
  codex exec -s read-only --ephemeral --skip-git-repo-check \
    --ignore-user-config --ignore-rules --no-subagents \
    --disable shell_tool --disable apps --disable plugins \
    --disable hooks --disable multi_agent \
    -C <empty-temp-dir> "<prompt>"
  ```

- `-s read-only` enforces the read-only sandbox, `--ignore-user-config` skips `$CODEX_HOME/config.toml` (while keeping auth from `CODEX_HOME`), `--ignore-rules` skips `.rules` exec policies, `--no-subagents` disables subagent tools, and `--disable` turns off `shell_tool`, `apps`, `plugins`, `hooks`, and `multi_agent`.
- Bounded by `warmup.timeout` (default `45s`).

---

## Execution Environments (`env`)

| `env` Value | How Commands Run | Warmup Working Directory | Typical Use Case |
| :--- | :--- | :--- | :--- |
| `local` | Direct OS exec as current user | Empty `os.MkdirTemp("", "quota-wake-warmup-*")` (removed on exit) | Default single-user setup |
| `sudo` | `sudo -n -u <user> ...` | Fresh `mktemp -d /tmp/quota-wake-warmup.XXXXXX` inside `sh -c` wrapper (removed via `trap`) | Secondary Linux/WSL accounts |
| `wsl` | `wsl.exe -d <distro> -u <user> ...` | Fresh `mktemp -d /tmp/quota-wake-warmup.XXXXXX` inside `sh -c` wrapper (removed via `trap`) | Native Windows calling WSL CLIs |
| `windows` | Interop execution of `.exe`/`.cmd` | Empty `os.MkdirTemp` on native Windows, or `cd /d %TEMP%` via `cmd.exe /c` from WSL | WSL calling Windows CLIs |

---

## Adding a New Provider

Every provider implements three methods in `internal/provider`:

```go
type Provider interface {
    Type() string
    CheckQuota(ctx context.Context, target config.TargetConfig) (QuotaStatus, error)
    Warmup(ctx context.Context, target config.TargetConfig, group string, prompt string) (WarmupResult, error)
}
```

To add a new CLI backend:

1. Define a provider constant in `internal/config/config.go` and update validation.
2. Add discovery rules in `internal/discovery/discovery.go`.
3. Implement `Provider` in `internal/provider/<name>.go` enforcing strict 100% remaining checks and zero token leakage.
4. Register unit tests covering `< 100%` (must not call LLM), `100%` (must trigger once), auth errors, and secret redaction.
5. Wire the provider into `internal/runner`.
