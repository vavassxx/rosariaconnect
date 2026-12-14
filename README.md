# RosariaConnect

**RosariaConnect** — открытая Proof-of-Work L1-сеть с UTXO-реестром, нативной монетой **`RSRIA`** (рабочий тикер), пользовательскими нативными активами (**RNA**) и встроенным E2EE-мессенджером — **без смарт-контрактов и виртуальных машин**.

Ядро (`Core`) отвечает только за консенсус, UTXO, эмиссию, базовые переводы/активы и P2P-сеть. Внешние сервисы (мессенджер, индексаторы, боты) подключаются через версионированный Core API (`v1`).

**Статус:** кодовые этапы `S0`–`S19` из [ROADMAP.md](ROADMAP.md) выполнены; реализованы RNA, LAN-режим (`192.168.x.x`), десктопный TUI с фоновым демоном и Android-клиент с Keep-Awake нодой и релеем.

---

## Что есть в проекте простыми словами

- **L1-блокчейн без VM:** быстрый и предсказуемый протокол на чистом Go (без `cgo`), одинаково работающий на Linux, macOS и Android.
- **Пользовательские нативные активы (RNA):** выпуск собственных токенов/фантиков прямо на уровне UTXO (`ASSET_CREATE`, `ASSET_MINT`, `ASSET_BURN`, передача/отзыв прав эмиссии) с обязательной регистрационной комиссией в `RSRIA`.
- **Майнинг на CPU (`Argon2id 16 MiB`):** честный майнинг на ноутбуках и телефонах с адаптацией сложности `LWMA-120`; в локальной сети `regtest` используется мгновенный `SHA256d`.
- **Награды за инфраструктуру:** опциональное распределение доли награды блока оператору узла (`2%`) и оператору релея (`1%`).
- **E2EE-мессенджер:** сквозное шифрование (`X25519 + XChaCha20-Poly1305`) поверх отдельной P2P-сети и store-and-forward релеев (сообщения не засоряют блокчейн).
- **Работа в локальной сети (`192.168.x.x`):** автоматическое обнаружение пиров в Wi-Fi / LAN и флаг `--lan` для запуска узла на ноутбуке на всю комнату или общежитие.
- **Три клиента на выбор:**
  - `rosaria-tui` — интерактивный терминальный клиент для Linux/macOS с фоновым демоном и уведомлениями.
  - Android-приложение (`clients/android`) — 4-вкладочный минималистичный интерфейс, CPU-майнер, E2EE-чат, уведомления и Keep-Awake нода+релей.
  - `rosaria-wallet` — скриптовый CLI для автоматизации.

---

## Быстрый старт (за 2 минуты)

Подробное пошаговое руководство для новичков и опытных участников — в **[docs/GETTING_STARTED.md](docs/GETTING_STARTED.md)**.

```bash
git clone https://github.com/vavassxx/rosariaconnect.git
cd rosariaconnect

# Сборка всех программ (чистый Go, cgo не нужен)
go build -o ./bin/rosariad ./cmd/rosariad
go build -o ./bin/rosaria-wallet ./cmd/rosaria-wallet
go build -o ./bin/rosaria-tui ./cmd/rosaria-tui

# Запуск узла в локальной сети 192.168.x.x (другие устройства найдут его сами!)
./bin/rosariad node --devnet --lan --db ./data/lan_devnet.db
```

---

## Структура репозитория

| Путь | Назначение |
|---|---|
| [cmd/rosariad](cmd/rosariad) | Узел сети, майнер (`--node-pub`, `--relay-pub`), `--lan` режим, Core API (`v1`) и `/metrics` |
| [cmd/rosaria-tui](cmd/rosaria-tui) | Интерактивный TUI-клиент с фоновым демоном и системными уведомлениями (Linux / macOS) |
| [cmd/rosaria-wallet](cmd/rosaria-wallet) | CLI-кошелёк и E2EE-мессенджер (`chat-relay`, `chat-send`, `chat-fetch`, `chat-settle`) |
| [clients/android](clients/android) | Android-клиент (Kotlin + AAR из [pkg/mobile](pkg/mobile)) с Keep-Awake нодой и релеем |
| [internal/types](internal/types), [internal/codec](internal/codec) | Транзакции, блоки, RNA-активы и канонический Protobuf wire-профиль |
| [internal/ledger](internal/ledger), [internal/storage](internal/storage) | UTXO-валидация, RNA-учёт, SQLite-хранилище (без cgo) и реорганизация цепи |
| [internal/p2p](internal/p2p), [internal/api](internal/api) | libp2p-сеть, LAN-обнаружение (`19779/udp`), хаос-стенд, JSON-RPC / WebSocket / `/metrics` |
| [internal/pow](internal/pow), [internal/daa](internal/daa), [internal/economics](internal/economics) | Argon2id/SHA256d PoW, LWMA-120 DAA, кривая эмиссии и распределение наград |
| [internal/wallet](internal/wallet), [internal/messenger](internal/messenger) | Кошелёк, E2EE-мессенджер и биллинг-ваучеры |
| [sdk/go](sdk/go), [sdk/rust](sdk/rust), [examples/service_echo](examples/service_echo) | SDK для внешних сервисов |
| [deploy/testnet](deploy/testnet) | Скрипты `run-lan-node.sh` и `run-local-testnet.sh` + пресеты |

---

## Документация

- [docs/GETTING_STARTED.md](docs/GETTING_STARTED.md) — понятное руководство по старту для всех ролей
- [docs/SPEC.md](docs/SPEC.md) — полная техническая спецификация протокола (включая §7.6 RNA)
- [DECISIONS.md](DECISIONS.md) — зафиксированные решения, параметры и аудит лицензий
- [ROADMAP.md](ROADMAP.md) — план этапов (`S0`–`S19`) и дальнейшие вехи
- [AGENTS.md](AGENTS.md) — правила разработки и инварианты

---

## Лицензия

[GNU General Public License v3.0](LICENSE).
