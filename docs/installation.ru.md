# Установка

`quota-wake` поставляется в виде единого статического бинарника (`CGO_ENABLED=0`) для **Linux**, **WSL**, **macOS** и **Windows** без зависимостей времени выполнения.

## Установка одной командой

=== "Linux / WSL / macOS"

    ```sh
    curl -fsSL https://raw.githubusercontent.com/SpIvanM/quota-wake/main/scripts/install.sh | sh
    ```

    Что делает `install.sh`:

    1. Определяет ОС и архитектуру процессора (`linux`/`darwin`, `amd64`/`arm64`).
    2. Скачивает релизный архив и `checksums.txt` из [GitHub Releases](https://github.com/SpIvanM/quota-wake/releases).
    3. Проверяет контрольную сумму SHA-256.
    4. Устанавливает `quota-wake` в `~/.local/bin` (или `/usr/local/bin`, если уместно).
    5. Запускает `quota-wake setup` для обнаружения целей, создания `config.yaml` и активации ежедневного расписания.

=== "Windows (PowerShell)"

    ```powershell
    irm https://raw.githubusercontent.com/SpIvanM/quota-wake/main/scripts/install.ps1 | iex
    ```

    Что делает `install.ps1`:

    1. Определяет архитектуру Windows (`amd64`/`arm64`).
    2. Скачивает релизный архив и `checksums.txt` из [GitHub Releases](https://github.com/SpIvanM/quota-wake/releases).
    3. Проверяет контрольную сумму SHA-256 с помощью `Get-FileHash`.
    4. Устанавливает `quota-wake.exe` в локальный пользовательский каталог бинарников и проверяет, что он добавлен в `PATH`.
    5. Запускает `quota-wake setup` для обнаружения Windows- и WSL-целей, создания `config.yaml` и регистрации задания в Планировщике заданий Windows.

!!! tip "Сначала пробный запуск setup"
    Если вы хотите проверить сгенерированную конфигурацию до записи файлов и регистрации задания в планировщике, скачайте бинарник и выполните:

    ```sh
    quota-wake init --dry-run
    quota-wake setup --dry-run
    ```

## Особенности платформ

### WSL и многопользовательский Linux

При запуске внутри WSL (или многопользовательского Linux-хоста):

- `quota-wake` обнаруживает локальные бинарники (`agy`, `agy-0..9`, `codex`) для текущего пользователя.
- Другие пользователи в `/home/*` могут быть обнаружены как цели `env: sudo` (вызываются через `sudo -n -u <user>`).
- Для пользовательских таймеров `systemd` в WSL убедитесь, что systemd включён в `/etc/wsl.conf`; иначе `quota-wake schedule` автоматически переключится на `cron`.

### Взаимодействие Windows ↔ WSL

При нативном запуске в Windows `quota-wake` также умеет вызывать цели внутри установленных дистрибутивов WSL через `wsl.exe` (`env: wsl`). При запуске внутри WSL он может обнаруживать бинарники на стороне Windows через interop (`env: windows`).

## Сборка из исходников

Требуется **Go 1.24+** (CI репозитория собирает с Go 1.27):

```sh
git clone https://github.com/SpIvanM/quota-wake.git
cd quota-wake
CGO_ENABLED=0 go build -o quota-wake ./cmd/quota-wake
```

Запуск тестов и проверок:

```sh
go test -race ./...
go vet ./...
```

## Самообновление

Поддерживайте актуальную версию `quota-wake` напрямую из GitHub Releases:

```sh
# Проверить наличие обновлений без замены бинарника
quota-wake self-update --check

# Скачать, проверить SHA-256 и атомарно заменить текущий бинарник
quota-wake self-update
```

`self-update` проверяет скачанный бинарник по файлу `checksums.txt` из релиза перед атомарной заменой. Если проверка не прошла, существующий бинарник остаётся нетронутым.

Вы также можете включить автоматическую проверку обновлений в `config.yaml` — см. [Конфигурация](configuration.md#auto-update).
