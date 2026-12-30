# AGENTS.md — quota-wake

Single-binary Go CLI (`CGO_ENABLED=0`) that checks AI CLI quotas (`agy`, `codex`) and triggers a minimal warmup **only** when a quota window is strictly at 100% remaining.

## Build, Lint & Test
```bash
export PATH="$HOME/.local/share/mise/installs/go/1.27.4/bin:$HOME/.local/share/mise/installs/golangci-lint/2.15.0/golangci-lint-2.15.0-linux-amd64:$PATH"
CGO_ENABLED=0 go build ./cmd/quota-wake
go test -race ./...
go vet ./...
golangci-lint run
```

## Module Layout
- `cmd/quota-wake/` — CLI entrypoint (`scan`, `init`, `status`, `run`, `version`).
- `internal/config/` — YAML schema, defaults, validation, OS paths, `agent_instructions`.
- `internal/discovery/` — Cross-OS target discovery (`agy`, `agy-0..9`, `codex`, `/home/*`, WSL/Windows bridges) with deduplication.
- `internal/provider/` — `Provider` interface, `CmdRunner`, `agy` and `codex` implementations.
- `internal/runner/` — Sequential execution, lockfile, `state.json`, interval skip, error isolation, table/JSON rendering.

## Non-Negotiable Invariants
1. **100%-only warmup:** Never invoke an LLM unless `!disabled && remaining_fraction >= 0.99999` (`agy`) or `used_percent == 0` (`codex`).
2. **Sequential execution:** Run targets one at a time; an error on one target never aborts the remaining targets.
3. **Secret hygiene:** Never log, print, or serialize tokens from `auth.json` or OAuth headers.
4. **No CGO / zero runtime deps:** Keep builds static with `CGO_ENABLED=0`.

## Docs & Delivery Map
- `docs/` (just-in-time): `00-idea/`, `01-concept/`, `02-intent/`, `03-hla/`, `04-adr/`, `05-diagram/`, `06-roadmap/`.
- `.work/` (by epic/story): `plan.md`, `ts.md`, `*-review-vN.md`, `e2e-qa-vN.md`.
