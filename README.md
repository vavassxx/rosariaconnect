# RosariaConnect

**RosariaConnect** — открытая инфраструктурная Proof-of-Work L1-сеть с UTXO-реестром, нативным активом `RSRIA` (рабочий тикер) и внешними модульными сервисами без смарт-контрактов и универсальных виртуальных машин.

Ядро сети (`Core`) отвечает исключительно за консенсус, UTXO, эмиссию, базовые транзакции и P2P-транспорт. Прикладные сервисы (начиная с E2EE-мессенджера со store-and-forward релеями) работают как внешние приложения поверх версионированного Core API (`v1`).

**Статус:** кодовые этапы `S0`–`S19` из [ROADMAP.md](ROADMAP.md) выполнены (`regtest`/`devnet` готовы к локальному запуску и тестированию; впереди — публичный полевой testnet и операционные вехи перед mainnet).

---

## Ключевые особенности

- **Минималистичное ядро без VM:** никаких смарт-контрактов и WASM/WASI.
- **Детерминированный консенсус:** целые базовые единицы с делимостью `10^-12` (запрет `float32`/`float64`), канонический wire-профиль Protobuf (`decode -> re-encode -> bytes.Equal`) и доменное разделение хешей/подписей по `network_id` и версии схемы.
- **Криптография:** `secp256k1` + `EC-Schnorr-DCRv0` (`dcrec/secp256k1/v4`), E2EE-конверты мессенджера на `X25519 + HKDF-SHA256 + XChaCha20-Poly1305` + `Argon2id` для шифрования кошелька.
- **PoW и сложность:** `Argon2id` (`16 MiB, t=1, p=1`) + адаптация сложности `LWMA-120` на `devnet`/`testnet`; быстрый `SHA256d` на `regtest`.
- **P2P-сеть:** `libp2p` (чистый Go, без cgo), защита от спама/DoS, peer scoring и автобан, синхронизация заголовков/блоков и реорганизация на самую тяжёлую цепь.
- **Клиенты и SDK:** CLI-нода (`rosariad`), десктопный кошелёк + E2EE-мессенджер (`rosaria-wallet`), Android-клиент (`clients/android`), а также Go и Rust SDK.
- **Наблюдаемость и устойчивость:** Prometheus-телеметрия `GET /metrics`, fuzz-тесты кодека/P2P/конвертов и многоузловой хаос-стенд.

---

## Быстрый старт

Подробное пошаговое руководство для каждого типа участников (пользователь кошелька, пользователь/оператор мессенджера, майнер, оператор узла, разработчик сервисов и контрибьютор) вынесено в **[docs/GETTING_STARTED.md](docs/GETTING_STARTED.md)**.

Минимальная сборка и проверка из исходников (требуется Go, `CGO_ENABLED=0` поддерживается):

```bash
git clone https://github.com/vavassxx/rosariaconnect.git
cd rosariaconnect

# Сборка демона узла, CLI-кошелька и TUI-клиента
go build -o ./bin/rosariad ./cmd/rosariad
go build -o ./bin/rosaria-wallet ./cmd/rosaria-wallet
go build -o ./bin/rosaria-tui ./cmd/rosaria-tui

# Запуск полного набора тестов с race detector
go test -race ./...
```

---

## Структура репозитория

| Путь | Назначение |
|---|---|
| [cmd/rosariad](cmd/rosariad) | Узел сети, майнер, P2P-демон, Core API (`v1`) и `/metrics` |
| [cmd/rosaria-wallet](cmd/rosaria-wallet) | CLI-кошелёк и E2EE-мессенджер (`chat-relay`, `chat-send`, `chat-fetch`, `chat-settle`) |
| [cmd/rosaria-tui](cmd/rosaria-tui) | Интерактивный TUI-клиент с фоновым демоном и уведомлениями для Linux / macOS |
| [clients/android](clients/android) | Android-приложение (Kotlin + AAR из [pkg/mobile](pkg/mobile)) |
| [internal/types](internal/types), [internal/codec](internal/codec) | Базовые типы, Merkle-дерево, канонический Protobuf wire-профиль |
| [internal/crypto](internal/crypto), [internal/pow](internal/pow), [internal/daa](internal/daa) | Schnorr-подписи, Argon2id/SHA256d PoW, LWMA-120 DAA |
| [internal/storage](internal/storage), [internal/ledger](internal/ledger), [internal/mempool](internal/mempool) | SQLite-хранилище (без cgo), UTXO, реорганизация, пул транзакций, прунинг |
| [internal/p2p](internal/p2p), [internal/api](internal/api) | libp2p-сеть, sync/gossip, хаос-стенд и HTTP JSON-RPC 2.0 / WebSocket / `/metrics` |
| [internal/wallet](internal/wallet), [internal/light](internal/light), [internal/messenger](internal/messenger) | Кошелёк, SPV/light-клиент, E2EE-мессенджер и биллинг-квитанции |
| [sdk/go](sdk/go), [sdk/rust](sdk/rust), [examples/service_echo](examples/service_echo) | Официальные SDK для внешних модульных сервисов |
| [deploy/testnet](deploy/testnet) | Пресеты и скрипт запуска локального 3-узлового `devnet` |

---

## Документация

- [docs/GETTING_STARTED.md](docs/GETTING_STARTED.md) — руководство по старту для всех ролей участников
- [docs/SPEC.md](docs/SPEC.md) — техническая концепция и спецификация протокола
- [DECISIONS.md](DECISIONS.md) — зафиксированные архитектурные решения, реестр зависимостей и аудит лицензий
- [ROADMAP.md](ROADMAP.md) — план этапов реализации (`S0`–`S19`) и операционные вехи
- [AGENTS.md](AGENTS.md) — рабочие правила разработки, инварианты и требования CI

---

## Лицензия

Проект распространяется под лицензией [GNU General Public License v3.0](LICENSE).
