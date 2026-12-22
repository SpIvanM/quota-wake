# Installation

`quota-wake` ships as a single static binary (`CGO_ENABLED=0`) for **Linux**, **WSL**, **macOS**, and **Windows** with zero runtime dependencies.

## One-Command Install

=== "Linux / WSL / macOS"

    ```sh
    curl -fsSL https://raw.githubusercontent.com/SpIvanM/quota-wake/main/scripts/install.sh | sh
    ```

    What `install.sh` does:

    1. Detects your OS and CPU architecture (`linux`/`darwin`, `amd64`/`arm64`).
    2. Downloads the release archive and `checksums.txt` from [GitHub Releases](https://github.com/SpIvanM/quota-wake/releases).
    3. Verifies the SHA-256 checksum.
    4. Installs `quota-wake` into `~/.local/bin` (or `/usr/local/bin` if appropriate).
    5. Runs `quota-wake setup` to discover targets, create `config.yaml`, and activate the daily schedule.

=== "Windows (PowerShell)"

    ```powershell
    irm https://raw.githubusercontent.com/SpIvanM/quota-wake/main/scripts/install.ps1 | iex
    ```

    What `install.ps1` does:

    1. Detects your Windows architecture (`amd64`/`arm64`).
    2. Downloads the release archive and `checksums.txt` from [GitHub Releases](https://github.com/SpIvanM/quota-wake/releases).
    3. Verifies the SHA-256 checksum using `Get-FileHash`.
    4. Installs `quota-wake.exe` to your local user binary directory and ensures it is on `PATH`.
    5. Runs `quota-wake setup` to discover Windows and WSL targets, create `config.yaml`, and register a Windows Task Scheduler job.

!!! tip "Dry-run setup first"
    If you prefer to review the generated configuration before writing files or registering a scheduled task, download the binary and run:

    ```sh
    quota-wake init --dry-run
    quota-wake setup --dry-run
    ```

## Platform Notes

### WSL & Multi-User Linux

When running inside WSL (or a multi-user Linux host):

- `quota-wake` discovers local binaries (`agy`, `agy-0..9`, `codex`) for the current user.
- Other users under `/home/*` can be discovered as `env: sudo` targets (invoked via `sudo -n -u <user>`).
- For `systemd` user timers in WSL, ensure systemd is enabled in `/etc/wsl.conf`; otherwise `quota-wake schedule` automatically falls back to `cron`.

### Windows ↔ WSL Interop

When running natively on Windows, `quota-wake` can also invoke targets inside installed WSL distributions via `wsl.exe` (`env: wsl`). When running inside WSL, it can detect Windows-side binaries via interop (`env: windows`).

## Building from Source

Requires **Go 1.24+** (repo CI builds with Go 1.27):

```sh
git clone https://github.com/SpIvanM/quota-wake.git
cd quota-wake
CGO_ENABLED=0 go build -o quota-wake ./cmd/quota-wake
```

Run the test suite and checks:

```sh
go test -race ./...
go vet ./...
```

## Self-Update

Keep `quota-wake` up to date directly from GitHub Releases:

```sh
# Check for updates without replacing the binary
quota-wake self-update --check

# Download, verify SHA-256, and atomically replace the current binary
quota-wake self-update
```

`self-update` verifies the downloaded binary against the release `checksums.txt` before performing an atomic swap. If verification fails, the existing binary is left untouched.

You can also enable automatic update checks in `config.yaml` — see [Configuration](configuration.md#auto-update).
