# Справочник CLI

```text
Usage: quota-wake <command> [flags]
```

## Подкоманды

### `setup`

Команда первичной настройки в один шаг, автоматически вызываемая из `install.sh` и `install.ps1`. Сканирует окружение, создаёт `config.yaml` со встроенным `agent_instructions` (если файл ещё не существует) и устанавливает/синхронизирует планировщик ОС.

```sh
quota-wake setup [--config <path>] [--force] [--keep-config] [--dry-run]
```

| Флаг | По умолчанию | Описание |
| :--- | :--- | :--- |
| `--config` | по умолчанию для ОС | Явный путь к `config.yaml`. |
| `--force` | `false` | Перезаписать существующий `config.yaml`. |
| `--keep-config` | `false` | Сохранить существующий `config.yaml` и только синхронизировать планировщик. |
| `--dry-run` | `false` | Предпросмотр действий с конфигом и планировщиком без изменения системы. |

---

### `scan`

Обнаруживает локальные, `sudo`, WSL и Windows CLI-цели без записи файлов и без вызова LLM.

```sh
quota-wake scan [--json]
```

| Флаг | По умолчанию | Описание |
| :--- | :--- | :--- |
| `--json` | `false` | Вывести обнаруженные цели в формате JSON. |

---

### `init`

Сканирует окружение и генерирует `config.yaml` с настройками по умолчанию и встроенным `agent_instructions`.

```sh
quota-wake init [--config <path>] [--force] [--dry-run]
```

| Флаг | По умолчанию | Описание |
| :--- | :--- | :--- |
| `--config` | по умолчанию для ОС | Явный путь к `config.yaml`. |
| `--force` | `false` | Перезаписать существующий `config.yaml`. |
| `--dry-run` | `false` | Вывести сгенерированный YAML в stdout без записи файла. |

---

### `status`

Последовательно проверяет текущий статус квот для настроенных целей **без** запуска прогрева.

```sh
quota-wake status [--config <path>] [--target <id>] [--json]
```

| Флаг | По умолчанию | Описание |
| :--- | :--- | :--- |
| `--config` | по умолчанию для ОС | Явный путь к `config.yaml`. |
| `--target` | `""` | Фильтр по одному ID цели. |
| `--json` | `false` | Вывести отчёт в формате JSON. |

---

### `run`

Захватывает `run.lock`, последовательно проверяет включённые цели, соблюдает `check_interval` каждой цели по `state.json` и отправляет минимальный прогрев **строго** при остатке окна квоты 100%.

```sh
quota-wake run [--config <path>] [--dry-run] [--force] [--target <id>] [--json]
```

| Флаг | По умолчанию | Описание |
| :--- | :--- | :--- |
| `--config` | по умолчанию для ОС | Явный путь к `config.yaml`. |
| `--dry-run` | `false` | Смоделировать прогрев (`WOULD_WARMUP`) без вызова LLM и без записи `state.json`. |
| `--force` | `false` | Игнорировать `check_interval` целей для этого запуска. |
| `--target` | `""` | Фильтр по одному ID цели. |
| `--json` | `false` | Вывести отчёт о запуске в формате JSON. |

---

### `schedule`

Идемпотентно управляет системным планировщиком на основе `schedule.daily_at` или `schedule.interval` из `config.yaml`:

- **Linux / WSL:** пользовательский таймер `systemd` (с откатом на `cron`, если systemd недоступен).
- **macOS:** LaunchAgent `launchd`.
- **Windows:** Планировщик заданий (`schtasks`).

```sh
quota-wake schedule <sync|status|uninstall> [--config <path>] [--dry-run]
```

| Подкоманда | Описание |
| :--- | :--- |
| `sync` | Установить или повторно применить `schedule.daily_at` / `schedule.interval` из `config.yaml`. |
| `status` | Показать, активно ли запланированное задание. |
| `uninstall` | Отключить и удалить запланированное задание. |

| Флаг | По умолчанию | Описание |
| :--- | :--- | :--- |
| `--config` | по умолчанию для ОС | Явный путь к `config.yaml`. |
| `--dry-run` | `false` | Предпросмотр изменений планировщика без изменения ОС. |

---

### `self-update`

Проверяет GitHub Releases на наличие более новой версии `quota-wake`, сверяет контрольную сумму SHA-256 с `checksums.txt` и атомарно заменяет текущий бинарник.

```sh
quota-wake self-update [--config <path>] [--check] [--version <tag>] [--repo <owner/repo>]
```

| Флаг | По умолчанию | Описание |
| :--- | :--- | :--- |
| `--config` | по умолчанию для ОС | Явный путь к `config.yaml` (используется для чтения `auto_update.repo`). |
| `--check` | `false` | Только проверить наличие обновления без установки. |
| `--version` | `""` | Установить конкретный тег релиза (например, `v0.2.0`). |
| `--repo` | `auto_update.repo` | Переопределить источник GitHub `owner/repo`. |

---

### `help-agent`

Выводит краткое структурированное руководство для AI coding-агентов, просматривающих или редактирующих конфигурацию и расписание `quota-wake`.

```sh
quota-wake help-agent
```

---

### `version`

Выводит строку установленной версии `quota-wake`.

```sh
quota-wake version
quota-wake --version
quota-wake -v
```
