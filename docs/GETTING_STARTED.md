# Getting Started — RosariaConnect

Это руководство разделено по ролям участников сети. Выберите нужный раздел:

1. [Обычный пользователь (Кошелёк на Linux/macOS и Android)](#1-обычный-пользователь-кошелёк-на-linuxmacos-и-android)
2. [Пользователь E2EE-мессенджера и оператор relay-узла](#2-пользователь-e2ee-мессенджера-и-оператор-relay-узла)
3. [Майнер (PoW Argon2id / regtest)](#3-майнер-pow-argon2id--regtest)
4. [Оператор узла (Full / Pruned / Seed Node + телеметрия)](#4-оператор-узла-full--pruned--seed-node--телеметрия)
5. [Разработчик модульных сервисов (Core API v1 и Go/Rust SDK)](#5-разработчик-модульных-сервисов-core-api-v1-и-gorust-sdk)
6. [Контрибьютор / разработчик Core](#6-контрибьютор--разработчик-core)

---

## Общие понятия: сети и единицы измерения

- **Сети:**
  - `regtest` — локальная сеть для мгновенной разработки и тестов (`SHA256d` PoW).
  - `devnet` / `testnet` — тестовая сеть с `Argon2id` (`16 MiB, t=1, p=1`) и DAA `LWMA-120` (в `rosariad` включается флагом `--devnet`, в `rosaria-wallet` — `--net testnet`).
  - `mainnet` — зарезервированный профиль основной сети (запуск после полевого прогона testnet и закрытия операционных вех из [ROADMAP.md](../ROADMAP.md)).
- **Суммы:** внутри протокола все суммы задаются в целых базовых единицах (`1 RSRIA = 10^12` базовых единиц).

### Сборка бинарников из исходников

```bash
git clone https://github.com/vavassxx/rosariaconnect.git
cd rosariaconnect
go build -o ./bin/rosariad ./cmd/rosariad
go build -o ./bin/rosaria-wallet ./cmd/rosaria-wallet
```

---

## 1. Обычный пользователь (Кошелёк на Linux/macOS и Android)

### Вариант A: Десктопный CLI-кошелёк (`rosaria-wallet`)

1. **Создайте зашифрованный кошелёк** (пароль защищает seed через Argon2id + AEAD):
   ```bash
   ./bin/rosaria-wallet init --wallet ./my.wallet --pass "strong-passphrase" --net testnet
   ```
   *(Сохраните выведенный `seed` в надёжном месте. Для восстановления используйте `rosaria-wallet restore --wallet ./my.wallet --seed "<hex>" --pass "..." --net testnet`.)*

2. **Узнайте свой адрес (публичный ключ):**
   ```bash
   ./bin/rosaria-wallet address --wallet ./my.wallet --pass "strong-passphrase"
   ```

3. **Проверьте баланс по базе локального узла:**
   ```bash
   ./bin/rosaria-wallet balance --wallet ./my.wallet --pass "strong-passphrase" --db ./data/node.db
   ```

4. **Отправьте перевод (`TRANSFER`) или сожгите монеты (`BURN`):**
   ```bash
   # Перевод получателю (суммы в базовых единицах)
   ./bin/rosaria-wallet send --wallet ./my.wallet --pass "strong-passphrase" --db ./data/node.db \
     --to <RECIPIENT_PUBKEY_HEX> --amount 1000000000000 --fee 1000

   # Сжигание с опциональной памяткой
   ./bin/rosaria-wallet burn --wallet ./my.wallet --pass "strong-passphrase" --db ./data/node.db \
     --amount 500000000000 --fee 1000 --memo "proof-of-burn"
   ```

5. **Проверьте статус подтверждения транзакции:**
   ```bash
   ./bin/rosaria-wallet status --wallet ./my.wallet --pass "strong-passphrase" --db ./data/node.db --txid <TXID_HEX>
   ```

### Вариант B: Android-клиент

- Готовый Debug APK собирается в GitHub Actions CI (артефакт джобы `build-android`) либо локально через `gomobile` + Gradle:
  ```bash
  # 1. Сборка Go-библиотеки (.aar) для Android
  gomobile bind -target=android -androidapi=26 -o ./clients/android/app/libs/rosaria.aar ./pkg/mobile

  # 2. Сборка APK
  cd clients/android && ./gradlew assembleDebug
  ```
- В приложении доступны: создание/восстановление кошелька, просмотр адреса и баланса, переводы и сжигание, подключение к сети `devnet`/`regtest`, системные/внутренние уведомления и встроенный управляемый CPU-майнер (с лимитом потоков и термопаузой).

### Вариант C: Интерактивный TUI-клиент с фоновым демоном (`rosaria-tui`, Linux / macOS)

```bash
go build -o ./bin/rosaria-tui ./cmd/rosaria-tui
./bin/rosaria-tui
```

- При запуске автоматически поднимает отвязанный фоновый процесс (`--daemon`, переживает закрытие терминала), синхронизирует цепь/чат, поддерживает фоновый майнинг и отправляет системные уведомления (`notify-send` на Linux, `osascript` на macOS) + центр уведомлений внутри TUI.
- Клавиша `q` отключает интерфейс, оставляя фоновый сервис работать; для полной остановки используйте `Stop BG Daemon` в настройках или `./bin/rosaria-tui --stop`.

- Готовый Debug APK собирается в GitHub Actions CI (артефакт джобы `build-android`) либо локально через `gomobile` + Gradle:
  ```bash
  # 1. Сборка Go-библиотеки (.aar) для Android
  gomobile bind -target=android -androidapi=26 -o ./clients/android/app/libs/rosaria.aar ./pkg/mobile

  # 2. Сборка APK
  cd clients/android && ./gradlew assembleDebug
  ```
- В приложении доступны: создание/восстановление кошелька, просмотр адреса и баланса, переводы и сжигание, подключение к сети `devnet`/`regtest` и встроенный управляемый CPU-майнер (с лимитом потоков и термопаузой).

---

## 2. Пользователь E2EE-мессенджера и оператор relay-узла

E2EE-мессенджер работает вне консенсусного слоя (off-chain), используя ключи кошелька для сквозного шифрования (`X25519 + HKDF-SHA256 + XChaCha20-Poly1305`) и store-and-forward релеи, с возможностью последующего батчевого расчёта на L1.

### Для оператора relay-узла

Запустите независимый store-and-forward релей:
```bash
./bin/rosaria-wallet chat-relay --listen 0.0.0.0:19888
```

### Для пользователей мессенджера

1. **Отправка E2EE-сообщения** (получатель указывается по сжатому публичному ключу `33` байта в hex):
   ```bash
   ./bin/rosaria-wallet chat-send \
     --wallet ./alice.wallet --pass "alice-pass" \
     --relay http://127.0.0.1:19888 \
     --to <BOB_PUBKEY_HEX> \
     --text "Привет, RosariaConnect!"
   ```

2. **Получение и расшифровка входящих сообщений:**
   ```bash
   ./bin/rosaria-wallet chat-fetch \
     --wallet ./bob.wallet --pass "bob-pass" \
     --relay http://127.0.0.1:19888
   ```

3. **Расчёт квитанций доставки на L1 (опционально):**
   ```bash
   ./bin/rosaria-wallet chat-settle \
     --wallet ./bob.wallet --pass "bob-pass" \
     --db ./data/node.db \
     --receipts ./receipts.json \
     --fee 1000
   ```

---

## 3. Майнер (PoW Argon2id / regtest)

В RosariaConnect PoW на `devnet`/`testnet` использует **Argon2id** (`16 MiB, t=1, p=1`), а на `regtest` — быстрый `SHA256d`.

1. **Сгенерируйте ключ для получения награды за блок:**
   ```bash
   ./bin/rosariad keygen
   ```
   Сохраните `pub` (адрес майнера) и `priv`.

2. **Добудьте блок в локальной БД узла:**
   ```bash
   # В devnet (Argon2id + LWMA-120 DAA):
   ./bin/rosariad mine --db ./data/node.db --pub <MINER_PUBKEY_HEX> --devnet

   # В regtest (мгновенный SHA256d):
   ./bin/rosariad mine --db ./data/regtest.db --pub <MINER_PUBKEY_HEX>
   ```
   Если есть подписанные транзакции в hex, их можно включить через `--txs <hex1>,<hex2>`.

3. **Мобильный / многопоточный майнинг:** в [pkg/mobile](../pkg/mobile) и Android-клиенте встроена поддержка `pow.SolveContext` с параметрами `Threads` и `ThrottlePause` для контроля нагрева и расхода батареи.

---

## 4. Оператор узла (Full / Pruned / Seed Node + телеметрия)

### Одиночный узел

1. **Запуск bootstrap / seed-узла в `devnet`:**
   ```bash
   ./bin/rosariad node \
     --devnet \
     --db ./data/node1.db \
     --listen /ip4/0.0.0.0/tcp/19777 \
     --rpc-addr 127.0.0.1:19778
   ```
   После старта узел выведет JSON с `network_id`, своими multiaddr (`addrs`), адресом RPC и начальными метриками.

2. **Подключение второго узла к существующему:**
   ```bash
   ./bin/rosariad node \
     --devnet \
     --db ./data/node2.db \
     --listen /ip4/0.0.0.0/tcp/19787 \
     --bootstrap /ip4/127.0.0.1/tcp/19777/p2p/<NODE1_PEER_ID> \
     --rpc-addr 127.0.0.1:19788
   ```

3. **Режим с прунингом (`--prune-keep`):**
   Чтобы хранить только последние `N` тел блоков (сохраняя заголовки и полный UTXO-набор), добавьте `--prune-keep 1000`. По умолчанию `0` — полный архивный режим.

### Локальный 3-узловой стенд

Для быстрого развёртывания локальной сети из 3 узлов используйте готовый скрипт и пресеты в [deploy/testnet/](../deploy/testnet/):
```bash
./deploy/testnet/run-local-testnet.sh
```

### Телеметрия, мониторинг и безопасность RPC

- **Prometheus `/metrics`:** доступен на том же адресе, что и Core API (например, `http://127.0.0.1:19778/metrics`).
  Экспортируются метрики цепи (`rosaria_chain_height`, `rosaria_chain_bits`, `rosaria_utxo_count`, `rosaria_mempool_size`), P2P (`rosaria_p2p_peers`, `rosaria_p2p_banned_peers`, `rosaria_p2p_blocks_received_total`, `rosaria_p2p_txs_received_total`), энергопрофилирования PoW (`rosaria_pow_hashes_total`, `rosaria_pow_hash_duration_seconds_total`) и памяти/горутин.
- **Авторизация:** при привязке `--rpc-addr` к не-loopback адресу (например, `0.0.0.0:19778`) обязательно задайте `--rpc-token <SECRET>`. Все запросы к `/v1/rpc`, `/v1/ws` и `/metrics` в этом режиме требуют заголовок `Authorization: Bearer <SECRET>`.

---

## 5. Разработчик модульных сервисов (Core API v1 и Go/Rust SDK)

Внешние сервисы не имеют доступа к приватным ключам узла и взаимодействуют с Core через JSON-RPC 2.0 (`/v1/rpc`) и WebSocket (`/v1/ws`) по TCP или Unix domain socket (`unix:///tmp/rosaria.sock`).

### Доступные методы Core API (`v1`)

- `GetNetworkInfo`, `GetTip`, `GetBlock`, `GetTx`
- `GetBalance`, `GetUTXOs`, `EstimateFee`
- `SubmitTransaction` (требует `--rpc-write=true`)
- `GetHeaderProof` / `GetTxInclusionProof` (для light-клиентов)
- WebSocket `/v1/ws?topic=blocks|services|all` — события о новых блоках и сервисных транзакциях (`SERVICE_ANNOUNCEMENT`, `SERVICE_UPDATE`).

### Быстрый пример на Go SDK

Запустите узел (`rosariad node ...`) и выполните пример [examples/service_echo/main.go](../examples/service_echo/main.go):
```bash
go run ./examples/service_echo --endpoint http://127.0.0.1:19778
```

В коде проекта:
```go
client := rosaria.NewClient("http://127.0.0.1:19778", "")
info, err := client.GetNetworkInfo(ctx)
fee, err := client.EstimateFee(ctx, 350)
```

### Rust SDK

Клиент находится в [sdk/rust](../sdk/rust) (`rosaria-sdk`):
```bash
cd sdk/rust && cargo test
```

---

## 6. Контрибьютор / разработчик Core

Перед внесением изменений ознакомьтесь с [AGENTS.md](../AGENTS.md) и [DECISIONS.md](../DECISIONS.md).

### Ключевые правила
- Рабочая ветка разработки — `dev` (прямые коммиты в `master` запрещены).
- Чистый Go без `cgo` (для переносимости на Linux, macOS и Android).
- В консенсусе запрещены `float32`/`float64`; сериализация консенсусных структур — только через канонический Protobuf wire-профиль.
- Допустимы только зависимости, совместимые с **GPL-3.0**.

### Локальные проверки перед коммитом

```bash
# Форматирование и статический анализ
gofmt -l .
go vet ./...

# Полный набор тестов с детектором гонок
go test -race -count=1 ./...

# Многоузловой P2P хаос-стенд (partition, long fork reorg, spam, crash recovery)
go test -race -v -run TestChaos ./internal/p2p

# Fuzz-тесты (пример для кодека, P2P и E2EE-конвертов)
go test -fuzz=FuzzTxUnmarshalCanonical -fuzztime=5s ./internal/types
go test -fuzz=FuzzReadFrameAndDecodeBatch -fuzztime=5s ./internal/p2p
go test -fuzz=FuzzEnvelopeDecrypt -fuzztime=5s ./internal/messenger
```
