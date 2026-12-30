# Провайдеры

`quota-wake` абстрагирует каждый AI CLI за интерфейсом `provider.Provider` (`internal/provider/provider.go`), обеспечивая единообразную нормализацию квот, строгую проверку 100% и последовательное выполнение.

## Antigravity CLI (`agy`)

### Обнаружение

Сканер (`internal/discovery`) определяет:

- Основной бинарник `agy` в `PATH` и стандартных пользовательских каталогах.
- Многопрофильные обёртки от `agy-0` до `agy-9` (например, `~/.local/bin/agy-0`).
- Многопользовательские аккаунты Linux/WSL в `/home/*` (настраиваются с `env: sudo`).
- Кросс-ОС мосты: дистрибутивы WSL из Windows (`env: wsl`) и бинарники Windows из WSL (`env: windows`).

Дублирующиеся цели, указывающие на одно и то же окружение аккаунта/бинарника, автоматически дедуплицируются.

### Проверка квоты и правило 100%

- Выполняет `agy usage --json`.
- Разбирает каждую группу квот и её корзины (`remaining_fraction`, `disabled`, `window`, `reset_time`).
- Корзина подходит для прогрева **только** когда:

  ```text
  !disabled && remaining_fraction >= 0.99999
  ```

- Если корзина отключена или остаток ниже 99,999%, она помечается как уже активная и пропускается.

### Выполнение прогрева

- Выбирает модель из группы со 100% остатком квоты (или использует `targets[].model`, если она закреплена в `config.yaml`).
- Вызывает минимальный защищённый промпт в изолированном пустом временном каталоге (без `AGENTS.md`, `.gemini` и проектных правил):

  ```sh
  agy -p "<prompt>" --output-format text --print-timeout 45s --mode plan --disable-slash-commands --sandbox [--model <model>]
  ```

- `--mode plan` запускает режим планирования (только чтение), `--disable-slash-commands` отключает расширение slash-команд и скиллов в print-режиме, а `--sandbox` включает ограничения песочницы терминала.
- Никогда не логирует токены аутентификации или сырые заголовки.

---

## OpenAI Codex CLI (`codex`)

### Обнаружение

Сканер определяет:

- Локальный исполняемый файл `codex` в `PATH` и стандартных путях установки.
- Многопользовательские аккаунты Linux/WSL с установленным Codex или `~/.codex`.
- Кросс-ОС мосты Windows/WSL.

### Проверка квоты и правило 100%

1. **Основной источник (`wham/usage`):** читает `auth.json` цели во время выполнения (токены хранятся строго в памяти и никогда не логируются) и запрашивает `https://chatgpt.com/backend-api/wham/usage`.
2. **Резервный источник (JSONL сессии):** если запрос к API не удался или недоступен, `quota-wake` переходит к разбору самого свежего файла `~/.codex/sessions/**/*.jsonl` для получения снимков окон лимитов.
3. Окно подходит для прогрева **только** когда:

   ```text
   used_percent == 0
   ```

### Выполнение прогрева

- Запускает минимальный защищённый эфемерный вызов в изолированном пустом временном каталоге (без `AGENTS.md`, проектного конфига `.codex` и правил):

  ```sh
  codex exec -s read-only --ephemeral --skip-git-repo-check \
    --ignore-user-config --ignore-rules --no-subagents \
    --disable shell_tool --disable apps --disable plugins \
    --disable hooks --disable multi_agent \
    -C <empty-temp-dir> "<prompt>"
  ```

- `-s read-only` включает песочницу только для чтения, `--ignore-user-config` пропускает `$CODEX_HOME/config.toml` (авторизация при этом остаётся из `CODEX_HOME`), `--ignore-rules` отключает политики `.rules`, `--no-subagents` отключает инструменты субагентов, а `--disable` выключает `shell_tool`, `apps`, `plugins`, `hooks` и `multi_agent`.
- Ограничен параметром `warmup.timeout` (по умолчанию `45s`).

---

## Среды выполнения (`env`)

| Значение `env` | Как выполняются команды | Рабочий каталог прогрева | Типичный сценарий |
| :--- | :--- | :--- | :--- |
| `local` | Прямой запуск от текущего пользователя | Пустой `os.MkdirTemp("", "quota-wake-warmup-*")` (удаляется при выходе) | Стандартная однопользовательская установка |
| `sudo` | `sudo -n -u <user> ...` | Новый `mktemp -d /tmp/quota-wake-warmup.XXXXXX` внутри обёртки `sh -c` (удаляется по `trap`) | Вторичные аккаунты Linux/WSL |
| `wsl` | `wsl.exe -d <distro> -u <user> ...` | Новый `mktemp -d /tmp/quota-wake-warmup.XXXXXX` внутри обёртки `sh -c` (удаляется по `trap`) | Нативная Windows вызывает CLI внутри WSL |
| `windows` | Interop-запуск `.exe`/`.cmd` | Пустой `os.MkdirTemp` на нативной Windows или `cd /d %TEMP%` через `cmd.exe /c` из WSL | WSL вызывает CLI на стороне Windows |

---

## Добавление нового провайдера

Каждый провайдер реализует три метода в `internal/provider`:

```go
type Provider interface {
    Type() string
    CheckQuota(ctx context.Context, target config.TargetConfig) (QuotaStatus, error)
    Warmup(ctx context.Context, target config.TargetConfig, group string, prompt string) (WarmupResult, error)
}
```

Чтобы добавить новый CLI-бэкенд:

1. Определите константу провайдера в `internal/config/config.go` и обновите валидацию.
2. Добавьте правила обнаружения в `internal/discovery/discovery.go`.
3. Реализуйте `Provider` в `internal/provider/<name>.go`, обеспечив строгую проверку остатка 100% и отсутствие утечек токенов.
4. Напишите модульные тесты, покрывающие `< 100%` (LLM не должен вызываться), `100%` (должен сработать один раз), ошибки авторизации и редактирование секретов.
5. Подключите провайдер в `internal/runner`.
