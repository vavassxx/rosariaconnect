# Getting Started — RosariaConnect (Руководство для всех участников)

Добро пожаловать! Здесь собраны простые, пошаговые инструкции для каждого, кто хочет попробовать RosariaConnect — от полного новичка до разработчика.

---

## Словарь новичка (за 30 секунд)

- **`RSRIA`** — основная монета сети. Внутри кода суммы хранятся в **базовых единицах**: `1 RSRIA = 1 000 000 000 000` базовых единиц (12 знаков после запятой). В TUI и на Android можно вводить привычные числа вроде `1.5`.
- **`devnet`** — реальная тестовая сеть (`Argon2id` PoW + адаптация сложности `LWMA-120`). Используйте её для обычных тестов, майнинга с друзьями и на телефоне.
- **`regtest`** — мгновенная локальная сеть для автотестов разработчика (`SHA256d` PoW).
- **`Seed`** — секретный ключ (64+ hex-символа), из которого восстанавливается ваш кошелёк. **Никому его не показывайте и сохраните резервную копию.**
- **`RNA` (Rosaria Native Assets)** — пользовательские токены/фантики поверх UTXO без смарт-контрактов.
- **Узел (Node)** — хранит историю блоков и проверяет переводы. **Релей (Relay)** — временный почтовый ящик для зашифрованных сообщений мессенджера.

---

## Быстрый сценарий №1: Поднять сеть на ноутбуке в общаге (`192.168.x.x`) и майнить всей компанией

Этот сценарий работает в обычном домашнем/общежитском Wi-Fi без белого IP и без регистрации где-либо.

### Шаг 1. Соберите программы на ноутбуке
Нужен только установленный **Go** (скачать с `go.dev`):
```bash
git clone https://github.com/vavassxx/rosariaconnect.git
cd rosariaconnect

go build -o ./bin/rosariad ./cmd/rosariad
go build -o ./bin/rosaria-tui ./cmd/rosaria-tui
go build -o ./bin/rosaria-wallet ./cmd/rosaria-wallet
```

### Шаг 2. Запустите главный узел в режиме `--lan`
```bash
./deploy/testnet/run-lan-node.sh
# или напрямую:
./bin/rosariad node --devnet --lan --db ./data/lan_devnet.db
```
После запуска в терминале появится JSON примерно такого вида:
- `lan_addrs`: адрес вида `/ip4/192.168.1.42/tcp/19777/p2p/12D3KooW...`
- `rpc_addr`: `0.0.0.0:19778`
- `rpc_token`: автоматически сгенерированный секретный токен доступа к API.

> **Удобно:** узлы в одной сети `192.168.x.x` находят друг друга **автоматически** (по UDP-маякам на порт `19779`), даже если не вводить `--bootstrap` вручную!

### Шаг 3. Подключитесь с других ноутбуков или телефонов
- **С другого ноутбука (Linux / macOS):**
  Запустите `./bin/rosaria-tui`, создайте кошелёк (режим `Devnet`), откройте вкладку `5:Settings` и введите `RPC Endpoint` вида `http://192.168.1.42:19778` и `RPC Token` из шага 2.
- **С Android-телефона:**
  Установите APK (из раздела Actions -> `build-android` на GitHub или соберите локально), создайте кошелёк (`Devnet`), на вкладке **Network** укажите `http://192.168.1.42:19778` (и в `Settings` включите `Pro Mode`, чтобы вставить `Bearer Token`, если используете удалённый RPC).

---

## Инструкции по ролям

### 1. Обычный пользователь (Кошелёк и переводы)

#### Вариант A: Интерактивный TUI (`rosaria-tui` — Linux и macOS) — *рекомендуется для ПК*
```bash
./bin/rosaria-tui
```
- **Как пользоваться:** `Tab` / `↑` / `↓` — переход между полями, `Enter` — редактировать поле или нажать кнопку, `1`–`5` — переключение вкладок (`Wallet`, `Chat`, `Network`, `Alerts`, `Settings`).
- **Живёт в фоне:** при запуске автоматически стартует фоновый демон (`● BG pid=...`). Если нажать `q` или **закрыть окно терминала**, демон продолжит работать, синхронизироваться, майнить (если включено) и присылать **системные уведомления** (`notify-send` на Linux / `osascript` на macOS).
- **Полностью остановить фон:** кнопка `Stop BG Daemon` в `5:Settings` или команда `./bin/rosaria-tui --stop`.

#### Вариант B: Android-клиент
- Скачайте Debug APK из артефакта `build-android` в GitHub Actions или соберите локально:
  ```bash
  gomobile bind -target=android -androidapi=26 -o ./clients/android/app/libs/rosaria.aar ./pkg/mobile
  cd clients/android && ./gradlew assembleDebug
  ```
- При первом входе нажмите **Generate Seed**, **сохраните/скопируйте seed**, задайте пароль и нажмите **Initialize**.
- На вкладке **Wallet**: видите баланс в `RSRIA`, можете скопировать адрес нажатием, отправить перевод (`Send RSRIA`) или добровольно сжечь монеты (`Burn RSRIA`).
- На вкладке **Settings**: переключатель **Pro / Developer Mode** скрывает сложные поля (ручные комиссии, Bearer-токены, диагностику) от новичков и открывает их опытным пользователям. Там же — лента уведомлений и экспорт зашифрованного бэкапа.

#### Вариант C: Скриптовый CLI (`rosaria-wallet`)
```bash
# Создать кошелёк
./bin/rosaria-wallet init --wallet ./my.wallet --pass "secret" --net testnet

# Узнать адрес
./bin/rosaria-wallet address --wallet ./my.wallet --pass "secret"

# Проверить баланс по локальной БД
./bin/rosaria-wallet balance --wallet ./my.wallet --pass "secret" --db ./data/lan_devnet.db

# Перевести (суммы в базовых единицах: 1 RSRIA = 1000000000000)
./bin/rosaria-wallet send --wallet ./my.wallet --pass "secret" --db ./data/lan_devnet.db \
  --to <PUBKEY_HEX> --amount 1000000000000 --fee 1000
```

---

### 2. Пользователь E2EE-мессенджера и оператор relay-узла

Сообщения шифруются на устройстве (`X25519 + XChaCha20-Poly1305`) и передаются через независимые релеи.

1. **Запустить релей на ноутбуке/сервере:**
   ```bash
   ./bin/rosaria-wallet chat-relay --listen /ip4/0.0.0.0/tcp/19888
   ```
   *(На Android можно также запустить встроенный **Node + Relay (Keep-Awake)** на вкладке `Network` — сервис держит `WakeLock` и не выгружается системой в локальной Wi-Fi сети.)*
2. **Общаться через TUI / Android / CLI:**
   - На вкладке **Chat** скопируйте свой `Messenger PubKey` и передайте собеседнику.
   - Укажите адрес релея (например, `/ip4/192.168.1.42/tcp/19888/p2p/<RELAY_PEER_ID>`), ключ получателя и текст сообщения.
   - Через CLI:
     ```bash
     ./bin/rosaria-wallet chat-send --wallet ./alice.wallet --pass "p1" --relay <MULTIADDR> --to <BOB_CHAT_PUB> --text "Привет!"
     ./bin/rosaria-wallet chat-fetch --wallet ./bob.wallet --pass "p2" --relay <MULTIADDR>
     ```

---

### 3. Майнер (`Argon2id` на devnet / `SHA256d` на regtest)

- **В TUI или на Android:** вкладка **Network** → кнопка **Mine Next Block** (или **Toggle Auto-Mine** в TUI для фонового майнинга).
- **В CLI (с поддержкой наград за держание ноды `2%` и релея `1%`):**
  ```bash
  ./bin/rosariad keygen   # сгенерирует priv и pub
  ./bin/rosariad mine --devnet --db ./data/lan_devnet.db --pub <MINER_PUB> \
    --node-pub <OPTIONAL_NODE_PUB> --relay-pub <OPTIONAL_RELAY_PUB>
  ```

---

### 4. Оператор узла и телеметрия (`/metrics`)

- **Запуск локального 3-узлового стенда:**
  ```bash
  ./deploy/testnet/run-local-testnet.sh
  ```
- **Прунинг истории** (хранить только последние `N` тел блоков, сохраняя весь баланс/UTXO): добавьте `--prune-keep 1000`.
- **Prometheus-метрики:** доступны на Core API по пути `/metrics` (например, `http://127.0.0.1:19778/metrics`): высота цепи, число UTXO, размер mempool, пиры, баны, число вычисленных PoW-хешей, CPU-время PoW и память.

---

### 5. Разработчик сервисов и пользовательских активов (SDK + RNA)

- **Core API (`v1`):** JSON-RPC 2.0 на `/v1/rpc` и WebSocket на `/v1/ws` (по TCP или `unix:///tmp/rosaria.sock`). Приватные ключи никогда не хранятся на узле.
- **Go SDK пример:**
  ```bash
  go run ./examples/service_echo --endpoint http://127.0.0.1:19778
  ```
- **Протокол подключения кошелька к сервисам (`rosaria://`):**
  Сервисы могут открывать или передавать ссылки формата `rosaria://` (поддерживается парсером `internal/uri` и deep-link обработчиком Android-клиента):
  - `rosaria://connect?name=MyApp&rpc=http://192.168.1.42:19778&relay=/ip4/...&scope=read|sign` — подключить узел/релей сервиса к кошельку.
  - `rosaria://pay?to=<PUBKEY_HEX>&amount=1.5&fee=1000&memo=order42` — открыть экран перевода с предзаполненными полями (поддерживается опциональный `&asset=<ASSET_ID_HEX>` для RNA).
  - `rosaria://chat?to=<MESSENGER_PUB_HEX>&relay=/ip4/...&text=Hi` — открыть E2EE-чат с контактом.
  - `rosaria://sign?challenge=<NONCE>&callback=https://...` — подписать off-chain challenge основным ключом кошелька (без траты средств).
- **Rust SDK:** находится в [sdk/rust](../sdk/rust) (`cargo test`).
- **Пользовательские нативные активы (RNA):** протокол поддерживает `ASSET_CREATE` (с обязательной регистрационной комиссией в `RSRIA`, на `devnet`/`regtest` — от `100 RSRIA`), `ASSET_MINT`, `ASSET_BURN`, `ASSET_AUTH_TRANSFER` и `ASSET_AUTH_REVOKE` на уровне UTXO (`AssetID = 0` зарезервирован для `RSRIA`). Детали — в [docs/SPEC.md §7.6](SPEC.md).

---

### 6. Контрибьютор Core

Перед коммитом в ветку `dev` убедитесь, что проходят все проверки (см. [AGENTS.md](../AGENTS.md)):
```bash
gofmt -l .
go vet ./...
go test -race -count=1 ./...

# Хаос-стенд P2P (partition, long fork reorg, spam, crash recovery)
go test -race -v -run TestChaos ./internal/p2p

# Fuzz-тесты
go test -fuzz=FuzzTxUnmarshalCanonical -fuzztime=5s ./internal/types
go test -fuzz=FuzzReadFrameAndDecodeBatch -fuzztime=5s ./internal/p2p
go test -fuzz=FuzzEnvelopeDecrypt -fuzztime=5s ./internal/messenger
```
