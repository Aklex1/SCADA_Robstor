# ROBSTOR SCADA

Диспетчеризация здания: 16 этаж (ресторан, кухня, офис) и 1 этаж (кофейня Robstor).
Управление освещением, отоплением, климатом, вентиляцией, шторами; аварии, журнал, наработка, сценарии, Telegram-бот.

| Папка | Что внутри |
|---|---|
| `backend/` | Go 1.23: API, WebSocket, драйверы (Home Assistant, JetHub MQTT, кухня), сценарии, аварии, бот |
| `frontend/` | React 18 + Vite: интерфейс (собирается в `frontend/dist`, отдаётся бэкендом) |
| `config/plant.yaml` | Базовая модель объекта (этажи → локации → сегменты → приборы). Изменения из UI хранятся в БД поверх него |
| `jethub/` | Modbus↔MQTT мост для JetHub отопления (`/opt/modbus-relay/mqtt_bridge.py`) |
| `docs/` | Автоматизация-сторож для Home Assistant (`sensor.scada_heartbeat`) |
| `Dockerfile`, `docker-compose.yml` | Сборка и запуск на Linux-сервере |
| `run-scada.cmd`, `start-local.cmd` | Запуск на текущем Windows-ПК |

Фронтенд и бэкенд — в одном репозитории и одном образе: они меняются вместе (API ↔ UI), версия всегда согласована.

## Что НЕ хранится в git

| Что | Где | Как переносить |
|---|---|---|
| База PostgreSQL (пользователи, контроллеры, приборы из UI, сценарии, журнал, наработка) | Windows: служба `ROBSTOR-PostgreSQL`, `.tools\pgdata` | ежедневная копия `backups\<дата>\scada.dump` → `pg_restore` |
| `secret.key` — ключ шифрования токенов/паролей контроллеров | `C:\SCADA\secret.key` | вручную (scp/флешка), **никогда в git**; без него токены из БД не расшифруются |
| `.env` / `secrets.env` | корень | на сервере создаётся свой `.env` (пример ниже) |
| `backups/`, `logs/`, `.tools/` | корень | не переносятся |

## Перенос на Linux-сервер

Требования к серверу: Docker + Docker Compose; сетевой доступ к контроллерам:

| Контроллер | Адрес | Порты |
|---|---|---|
| Home Assistant ресторан / офис / ресепшен / кофейня | 172.16.50.28 / .27 / .25 / .168 | 8123 |
| JetHub отопления | 172.16.55.82 | 1883 (MQTT) |
| JetHub кухни | 172.16.55.135 | 1883 (MQTT), 5000 (HTTP) |

1. **Клонировать.** SSH Gitea — порт **5031**, не 22. Серверу нужен свой ключ: `ssh-keygen -t ed25519`, открытую часть
   добавить в TS.scada → Настройки → Ключи развёртывания (для `git pull` достаточно доступа на чтение).
   ```bash
   git clone ssh://git@git.robstor.com:5031/tsst/TS.scada.git /opt/scada && cd /opt/scada
   ```
2. **Создать `.env`** для compose (рядом с `docker-compose.yml`):
   ```bash
   DB_PASSWORD=<надёжный пароль БД>
   ```
3. **Перенести ключ** с Windows-ПК: `C:\SCADA\backups\<последняя дата>\secret.key` → `/opt/scada/data/secret.key`, затем
   `sudo chown -R 1000:1000 data && chmod 600 data/secret.key` (в контейнере SCADA работает от uid 1000).
4. **Поднять БД и восстановить копию** (`scada.dump` из той же папки копии):
   ```bash
   docker compose up -d db
   docker compose exec -T db pg_restore -U scada -d scada --clean --if-exists --no-owner < scada.dump
   ```
5. **Остановить SCADA на Windows-ПК** — две SCADA не должны одновременно управлять одними приборами
   (PowerShell от администратора):
   ```powershell
   Disable-ScheduledTask "ROBSTOR SCADA"; Stop-ScheduledTask "ROBSTOR SCADA"; taskkill /IM scada.exe /F
   ```
   Для точного переноса журнала: сначала остановить, затем сделать свежую копию (`pg_dump`) и восстановить её.
6. **Запустить**
   ```bash
   docker compose up -d --build
   curl http://localhost:8090/api/health
   ```
   Интерфейс: `http://<сервер>:8090`, пользователи и пароли — прежние (из БД).
7. **После проверки** на Windows-ПК можно отключить службу `ROBSTOR-PostgreSQL`.

На сервере работают автоматически: перезапуск контейнеров (`restart: unless-stopped`), ежедневная копия в `./data/backups`
(`pg_dump` + `secret.key`, 14 дней), «сигнал жизни» `sensor.scada_heartbeat` во все Home Assistant.
Папку `./data/backups` стоит регулярно копировать на другой носитель.

## Обновление

```bash
cd /opt/scada && git pull && docker compose up -d --build
```

## Текущий Windows-ПК (до переезда)

- БД: служба `ROBSTOR-PostgreSQL` (автозапуск).
- SCADA: задача Планировщика `ROBSTOR SCADA` → `run-scada.cmd` (при старте Windows, от SYSTEM, перезапуск через 10 с), лог `logs\scada.log`.
- Сборка: `backend` → `.tools\scada-next.exe` (Go из `.tools\go`), `frontend` → `npx vite build`.
  Обновление: переименовать `scada.exe` → `scada-old.exe`, `scada-next.exe` → `scada.exe`, завершить процесс `scada.exe` — обёртка запустит новый.

## Разработка

```bash
cd backend && go test ./... && go build ./cmd/scada
cd frontend && npm ci && npx vite build
```
