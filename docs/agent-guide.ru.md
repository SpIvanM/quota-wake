# Руководство для AI-агентов

`quota-wake` спроектирован так, чтобы им могли легко управлять как люди, так и AI coding-агенты. Каждый сгенерированный `config.yaml` содержит самодостаточные инструкции в разделе `agent_instructions`, а CLI предоставляет команду `quota-wake help-agent` для быстрой машиночитаемой ориентации.

## Встроенный раздел `agent_instructions`

Когда `quota-wake init` или `quota-wake setup` создаёт `config.yaml`, он включает:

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

## Безопасный рабочий процесс для AI-агентов

Когда пользователь просит агента настроить `quota-wake` (например: *«проверять `agy-0` каждые 6 часов»*, *«отключить аккаунт `h`»* или *«перенести ежедневный запуск на 08:30»*), агент должен выполнить следующую последовательность:

1. **Найти и прочитать `config.yaml`** (по умолчанию `~/.config/quota-wake/config.yaml` на Linux/WSL/macOS или `%APPDATA%\quota-wake\config.yaml` на Windows).
2. **Прочитать `agent_instructions`** внутри файла (или выполнить `quota-wake help-agent`).
3. **Внести минимальную точечную правку** в `config.yaml`:
   - Включить/выключить цель: изменить `targets[].enabled`.
   - Изменить частоту проверки: изменить `targets[].check_interval` (корректная положительная длительность Go, например `"6h"`, `"12h"`, `"24h"`).
   - Изменить глобальное расписание: обновить `schedule.daily_at` (`"HH:MM"`) или `schedule.interval`.
   - Закрепить модель `agy`: задать `targets[].model` (или оставить `""` для автовыбора).
   - Переопределить промпт прогрева: обновить `warmup.prompt` или `targets[].prompt`.
4. **Применить изменения расписания**, если менялся блок `schedule.*`:
   ```sh
   quota-wake schedule sync
   ```
5. **Проверить без вызова LLM:**
   ```sh
   quota-wake run --dry-run
   ```
6. **Проверить текущий статус**, если требуется:
   ```sh
   quota-wake status --json
   ```

## Общие ограничения

!!! warning "Правила автоматизированного редактирования"
    - **Никогда** не добавляйте токены OAuth, API-ключи или содержимое `auth.json` в `config.yaml`.
    - **Никогда** не удаляйте `state.json` ради теста — вместо этого используйте `quota-wake run --dry-run --force`.
    - **Всегда** проверяйте изменения командой `quota-wake run --dry-run` перед реальным прогревом.
    - Предпочитайте флаги `--json` (`scan --json`, `status --json`, `run --json`) при программном разборе вывода.
