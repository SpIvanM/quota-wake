<p align="right">
  <a href="README.md">English</a> | <strong>Русский</strong>
</p>

<p align="center">
  <img src="docs/assets/logo.svg" alt="quota-wake logo" width="112" height="112">
</p>

<h1 align="center">quota-wake</h1>

<p align="center">
  Единый Go CLI-бинарник для проверки квот AI CLI (<code>agy</code>, <code>codex</code>) и отправки минимального прогрева <strong>только</strong> тогда, когда окно квоты заполнено строго на 100%.
</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-blue.svg" alt="MIT License"></a>
  <a href="https://github.com/SpIvanM/quota-wake/actions/workflows/ci.yml"><img src="https://github.com/SpIvanM/quota-wake/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/SpIvanM/quota-wake/releases"><img src="https://img.shields.io/github/v/release/SpIvanM/quota-wake" alt="Release"></a>
  <a href="https://spivanm.github.io/quota-wake/ru/"><img src="https://img.shields.io/badge/docs-MkDocs%20Material-526CFE?logo=materialformkdocs&logoColor=white" alt="Docs"></a>
</p>

---

Многие AI coding CLI запускают таймер скользящего или недельного сброса квоты только после **первого запроса** в новом окне. `quota-wake` находит все ваши CLI-аккаунты на Linux, WSL, macOS и Windows, проверяет их последовательно по расписанию и отправляет один минимальный пинг строго при остатке квоты **100%** — не тратя токены в уже активных окнах.

## Быстрая установка

### Linux / WSL / macOS

```sh
curl -fsSL https://raw.githubusercontent.com/SpIvanM/quota-wake/main/scripts/install.sh | sh
```

### Windows (PowerShell)

```powershell
irm https://raw.githubusercontent.com/SpIvanM/quota-wake/main/scripts/install.ps1 | iex
```

Оба установщика скачивают статический релизный бинарник, проверяют его контрольную сумму SHA-256 и запускают `quota-wake setup` для обнаружения окружения, создания `config.yaml` со встроенным разделом `agent_instructions` и регистрации ежедневного расписания.

## Как это работает

```mermaid
flowchart TD
    A[Загрузка config.yaml и run.lock] --> B[Следующий включённый target]
    B --> C{check_interval истёк?}
    C -- Нет --> D[Пропуск: interval]
    C -- Да --> E[Последовательная проверка квоты]
    E -- Ошибка --> F[Лог ошибки и продолжение]
    E -- "< 100% остаток" --> G[Пропуск: already_active]
    E -- "100% остаток" --> H{--dry-run?}
    H -- Да --> I[Отчёт WOULD_WARMUP]
    H -- Нет --> J[Минимальный промпт прогрева]
    J --> K[Запись результата в state.json]
    D --> L{Ещё targets?}
    F --> L
    G --> L
    I --> L
    K --> L
    L -- Да --> B
    L -- Нет --> M[Снятие блокировки и отчёт]
```

### Ключевые гарантии

- **Прогрев строго при 100%:** LLM никогда не вызывается, если не выполняется `!disabled && remaining_fraction >= 0.999` (`agy`) или `used_percent == 0` (`codex`).
- **Последовательное выполнение:** цели проверяются по одной, чтобы избежать гонок auth/proxy; ошибка на одной цели никогда не останавливает остальные.
- **Гигиена секретов:** токены из `auth.json` и заголовки OAuth никогда не логируются, не выводятся и не записываются в `state.json` или `config.yaml`.
- **Ноль зависимостей времени выполнения:** статический бинарник `CGO_ENABLED=0` для Linux, Windows и macOS.

## Поддерживаемые провайдеры

| Провайдер | Обнаружение и окружения | Проверка квоты | Вызов прогрева |
| :--- | :--- | :--- | :--- |
| **`agy`** (Antigravity CLI) | `agy`, `agy-0..9`, многопользовательский Linux/WSL (`sudo -n -u`), мост WSL↔Windows | `agy usage --json` по группам квот | Защищённый `agy -p --mode plan --disable-slash-commands --sandbox` в пустом временном каталоге |
| **`codex`** (OpenAI Codex CLI) | Локальный `codex`, многопользовательский Linux/WSL, мост Windows/WSL | Эндпоинт `wham/usage` (через `auth.json`) с резервным чтением последнего JSONL сессии | Защищённый `codex exec -s read-only --ephemeral --skip-git-repo-check --ignore-user-config --ignore-rules --no-subagents --disable ... -C <tmp>` |

## Конфигурация

`quota-wake init` / `quota-wake setup` записывает прокомментированный YAML-файл (`~/.config/quota-wake/config.yaml` на Linux/macOS, `%APPDATA%\quota-wake\config.yaml` на Windows) со встроенным разделом `agent_instructions`, чтобы AI-агенты могли безопасно обновлять расписание:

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

## Команды CLI

| Команда | Описание |
| :--- | :--- |
| `quota-wake setup` | Просканировать окружение, создать `config.yaml` и установить/синхронизировать системное расписание |
| `quota-wake scan` | Найти локальные, `sudo`, WSL и Windows CLI-цели |
| `quota-wake init` | Просканировать окружение и создать `config.yaml` с `agent_instructions` |
| `quota-wake status` | Показать текущий статус квот без запуска прогрева |
| `quota-wake run` | Последовательно проверить квоты и прогреть цели строго при 100% |
| `quota-wake schedule` | Синхронизировать, проверить или удалить задание планировщика ОС (`systemd`, `cron`, `launchd`, `schtasks`) |
| `quota-wake self-update` | Обновить бинарник из GitHub Releases с проверкой SHA-256 |
| `quota-wake help-agent` | Вывести краткие инструкции для AI-агентов, управляющих `quota-wake` |
| `quota-wake version` | Показать версию |

## Документация

Полная документация, справочник конфигурации, описание провайдеров и руководства для AI-агентов доступны на **[spivanm.github.io/quota-wake/ru/](https://spivanm.github.io/quota-wake/ru/)**.

## Лицензия

[MIT](LICENSE) © 2026 SpIvanM
