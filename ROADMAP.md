# План реализации (ROADMAP.md)

После каждого этапа с кодом выполняются `gofmt -l .` (пусто), `go vet ./...`, `go test ./...`, коммит и push в `dev`, затем остановка до подтверждения пользователя.

- [x] **S0 — Инициализация репозитория и документации (Bootstrap)**
  - Цель: создать git-репозиторий с ветками `master` и `dev`, перенести спецификацию в `docs/SPEC.md`, оформить `README.md`, `LICENSE` (GPL-3.0), `.gitignore`, `AGENTS.md`, `DECISIONS.md`, `ROADMAP.md`, настроить публичный GitHub-репозиторий `vavassxx/rosariaconnect`.
  - Критерий готовности: ветки `master` и `dev` запушены на `origin`, документация этапа 0 зафиксирована.
  - Заметки: выполнен 2026-12-13; правила Ponytail зафиксированы в `AGENTS.md`, так как плагин отсутствует в среде агента.

- [x] **S1 — Базовые типы, канонический кодек и криптография**
  - Цель: инициализировать `go.mod` (`github.com/vavassxx/rosariaconnect`), описать `.proto`-схемы в `proto/`, реализовать `internal/codec` (канонический wire-профиль поверх `protowire` с проверкой `decode -> re-encode -> bytes.Equal`), `internal/crypto` (EC-Schnorr-DCRv0 на `secp256k1`, tagged SHA-256 с доменным разделением по `network_id` и версии схемы) и `internal/types` (`Tx`, `Input`, `Output`, `BlockHeader`, `Block`, `txid`, `merkle_root`).
  - Критерий готовности: юнит-тесты и тестовые векторы в `testdata/` проходят, `gofmt`/`go vet`/`go test` зелёные.
  - Заметки: выполнен 2026-12-13; зафиксированы тестовые векторы в `testdata/s1_vectors.json`, схема в `proto/rosaria.proto`.

- [x] **S2 — UTXO и правила валидации**
  - Цель: реализовать in-memory UTXO-набор и валидацию транзакций (`TRANSFER`, `BURN`, coinbase), подсчёт комиссии (`inputs - outputs`), целочисленную арифметику `uint64` (12 знаков после запятой), regtest-заглушку награды за блок.
  - Критерий готовности: юнит-тесты на корректные переводы/сжигание, защиту от double-spend и replay между разными `network_id`.
  - Заметки: выполнен 2026-12-13; реализован `internal/ledger` (атомарный `ApplyBlock`, `StateHash`, защита от переполнения через `math/bits`).

- [x] **S3 — Хранилище SQLite**
  - Цель: подключить `modernc.org/sqlite` (чистый Go, без cgo), реализовать единую точку записи, атомарное применение блока в одной транзакции, WAL-режим, версионирование схемы и миграции, genesis-блок и `network_id`.
  - Критерий готовности: тесты персистентности и восстановления после сбоя (crash-recovery) проходят.
  - Заметки: выполнен 2026-12-13; `internal/storage` с `PRAGMA user_version`, WAL, `synchronous=FULL` и атомарным `ApplyBlock`.

- [x] **S4 — CLI-узел regtest (`cmd/rosariad`)**
  - Цель: реализовать CLI для локальной сети regtest: генерация блоков (заглушка PoW `sha256d` с низкой сложностью), отправка транзакций, базовые команды ключей/кошелька.
  - Критерий готовности: интеграционный тест — два независимых процесса на одинаковых входных данных приходят к идентичному хешу состояния (критерий этапа 1 из `docs/SPEC.md`).
  - Заметки: выполнен 2026-12-13; добавлены `internal/pow` (`sha256d` regtest) и `cmd/rosariad` (`keygen`, `status`, `balance`, `mine`, `apply-block`, `send`), пройден интеграционный тест двух процессов.

- [x] **S5 — Benchmark PoW и выбор алгоритма (Этап 2 спеки, ч. 1)**
  - Цель: реализовать стенд сравнительного тестирования CPU-oriented memory-hard алгоритмов PoW (Argon2id, scrypt, кандидат RandomX через изолированный build tag) на x86-64 и ARM64; измерить скорость проверки, потребление RAM и нагрузку; зафиксировать выбор алгоритма и memory profile в [DECISIONS.md](DECISIONS.md).
  - Критерий готовности: отчёт бенчмарков, реализованная проверка выбранного PoW и тестовые векторы.
  - Заметки: выполнен 2026-12-13; по замерам в `internal/pow` для devnet выбран чистый Go `Argon2id (16 MiB, t=1, p=1)` (27.5 ms/op на N4120), зафиксирован тест-вектор; замер на ARM64 запланирован на S14.

- [x] **S6 — Chainwork, реорганизации и периодический DAA (Этап 2 спеки, ч. 2)**
  - Цель: реализовать расчёт накопленной работы (`chainwork`), хранение альтернативных ветвей заголовков и безопасный `reorg` в `internal/storage`/`internal/ledger` (откат и переприменение UTXO); сравнить и реализовать периодический DAA на целочисленной арифметике (с защитой от timestamp outliers и `powLimit`), провести симуляции (потеря 50/80/95% hashrate, манипуляция временем), зафиксировать DAA в [DECISIONS.md](DECISIONS.md).
  - Критерий готовности: тесты на reorg к ветви с наибольшим chainwork, единые test vectors DAA и пройденные симуляции.
  - Заметки: выполнен 2026-12-13; реализованы `internal/daa` (3 периодических кандидата + симуляции + тест-векторы), `BlockWork` в `internal/pow` и миграция SQLite v2 с `block_index`, `undo` и атомарным `reorg` в `internal/storage`.

- [x] **S7 — Mempool, рыночная комиссия и динамический block weight (Этап 3 спеки, ч. 1)**
  - Цель: реализовать mempool с проверкой конфликтов/double-spend, приоритизацией и вытеснением по комиссии, оценку комиссии (`EstimateFee`), а также динамический `block weight` с защитными ограничениями роста и лимитами payload.
  - Критерий готовности: юнит-тесты mempool (конфликты, лимиты, fee market) и лимитов размера блока.
  - Заметки: выполнен 2026-12-13; реализованы `internal/weight` (динамический лимит с потолком `4_000_000` и шагом `1/8`) и `internal/mempool` (first-seen конфликт-защита, вытеснение по fee-rate через `bits.Mul64`, `SelectForBlock`, `EstimateFee`).

- [x] **S8 — P2P-сеть на libp2p и devnet (Этап 3 спеки, ч. 2)**
  - Цель: интегрировать `libp2p` (discovery, обмен заголовками, блоками и транзакциями), синхронизацию цепи, защиту P2P от спама/невалидных пиров, параметры devnet (целевой блок 60с, bootstrap-узлы) и базовые метрики сети/хранения.
  - Критерий готовности: несколько узлов автоматически синхронизируются, переживают перезапуск, сетевые задержки и конкурирующие блоки без расхождения состояния.
  - Заметки: выполнен 2026-12-13; реализованы `internal/p2p` (libp2p, изоляция по `network_id`, gossip блоков/tx, batch-синхронизация, ban score и метрики), команда `rosariad node` (`--devnet`) и 3-узловой тест с рестартом.

- [x] **S9 — Сервисные транзакции и независимый индексатор (Этап 4 спеки, ч. 1)**
  - Цель: добавить в консенсус (`internal/types`, `internal/ledger`, `internal/storage`) транзакции `SERVICE_ANNOUNCEMENT` и `SERVICE_UPDATE` (валидация Service Owner Key, правила обновлений) и реализовать отдельный заменяемый индексатор сервисных событий.
  - Критерий готовности: анонсы и обновления валидируются исключительно по данным блокчейна; индексатор можно перестроить или заменить без изменения Core.
  - Заметки: выполнен 2026-12-13; добавлены `ServiceAnnouncement`/`ServiceUpdate` в `proto/rosaria.proto` и `internal/types`, валидация Service Owner Key в `internal/ledger`, миграция SQLite v3 (`services`, `service_undo`) в `internal/storage` и независимый `internal/indexer`.

- [x] **S10 — Кошелёк, seed-восстановление, бэкапы и sniffing (Этап 4 спеки, ч. 2)**
  - Цель: реализовать seed-восстановление, зашифрованные резервные копии ключей, отслеживание статусов транзакций (`unconfirmed`, `confirmed: N`, `reorged`), опциональный sniffing (выключен по умолчанию) и кроссплатформенную подготовку ядра кошелька (Linux, Android, macOS).
  - Критерий готовности: полное восстановление кошелька из seed/бэкапа, корректная обработка реорганизованных транзакций, тесты без утечки приватных ключей.
  - Заметки: выполнен 2026-12-13; реализован `internal/wallet` (256-бит seed с checksum, HMAC-SHA512 деривация, Argon2id + AES-256-GCM бэкап, статусы `unconfirmed`/`confirmed`/`reorged`, выключенный по умолчанию sniffing, `Summary` с сетью и тикером).

- [x] **S11 — Core API (Module Connector API) и Go/Rust SDK (Этап 5 спеки)**
  - Цель: зафиксировать единую логическую схему Core API (`GetNetworkInfo`, `GetBlock`, `GetBlockHeader`, `GetTransaction`, `SubmitTransaction`, `SubscribeBlocks`, `SubscribeServiceEvents`, `GetUTXO`, `EstimateFee`, `GetPeerInfo`), реализовать транспортные адаптеры (IPC / JSON-RPC + WebSocket, permissions, аутентификация удалённого доступа), выпустить Go SDK и Rust SDK с общими тест-векторами и пример внешнего сервиса.
  - Критерий готовности: стороннее приложение читает цепь и отправляет подписанные через кошелёк запросы без доступа к приватным ключам и без VM/WASM.
  - Заметки: выполнен 2026-12-13; реализованы `internal/api` (JSON-RPC 2.0 + WebSocket по TCP и Unix socket, Bearer auth, `AllowWrite`), `sdk/go`, `sdk/rust`, `examples/service_echo`, подключение в `rosariad node` и обновлённый Material 3 UI Android-клиента с RPC.

- [x] **S12 — E2EE-мессенджер: транспорт, сессии и store-and-forward (Этап 6 спеки, ч. 1)**
  - Цель: реализовать отдельный от L1 P2P-слой мессенджера, прямые E2EE-сессии, выбор пользователем relay/mailbox-узлов, короткий TTL, личные сообщения, группы и вложения (вне L1).
  - Критерий готовности: устойчивое поведение при отключении relay, потере пакетов, задержках, смене устройств и повторной доставке.
  - Заметки: выполнен 2026-12-14; реализован `internal/messenger` (отдельный протокол `/rosaria/messenger/1.0.0`, ECDH + HKDF-SHA256 + AES-256-GCM + Schnorr-подпись внутри конверта, store-and-forward relay с TTL и аутентификацией `FetchFromRelay`, дедупликация по `MsgID`, группы и вложения вне L1).

- [x] **S13 — Экономика доставки мессенджера (Этап 6 спеки, ч. 2)**
  - Цель: спроектировать, зафиксировать в [DECISIONS.md](DECISIONS.md) и реализовать безконтрактный механизм подтверждения доставки (`DeliveryVoucher` + `DeliveryReceipt` с подписями отправителя и получателя и защитой от повторного предъявления) и агрегированный расчёт вознаграждения relay одной `TRANSFER`-транзакцией в `RSRIA` на devnet.
  - Критерий готовности: проверяемый расчёт и оплата доставки на devnet без записи содержимого сообщений в L1.
  - Заметки: выполнен 2026-12-14; реализован `internal/messenger/billing.go` (`DeliveryVoucher`, `DeliveryReceipt`, `ReceiptAggregator`), `wallet.CreateMultiTransfer` и сквозной тест агрегированного расчёта в L1-блоке.

- [x] **S14 — Интеграция E2EE-мессенджера и биллинга в Linux и Android клиенты**
  - Цель: подключить `internal/messenger` и биллинг квитанций S13 в `pkg/mobile`, Android-приложение (`clients/android/`) и CLI с выбором relay и управлением чатами.
  - Критерий готовности: сквозной тест отправки/получения зашифрованных сообщений и агрегированного расчёта через клиентские интерфейсы.
  - Заметки: выполнен 2026-12-14; добавлены `DeriveMessengerKey` в `internal/wallet`, E2EE-методы в `pkg/mobile`, команды `chat-relay`/`chat-send`/`chat-fetch`/`chat-settle` в `rosaria-wallet` и карточка E2EE-мессенджера в Android UI.

- [x] **S15 — `Light Client` (SPV / Merkle-proof)**
  - Цель: реализовать режим `Light Client` (синхронизация одних заголовков с проверкой PoW/DAA, генерация и проверка Merkle-доказательств включения транзакций в P2P и Core API, лёгкий режим синхронизации для мобильных кошельков).
  - Критерий готовности: `Light Client` проверяет баланс/включение транзакций без загрузки полных тел блоков.
  - Заметки: выполнен 2026-12-14; добавлены `BuildMerkleProof`/`VerifyMerkleProof` в `internal/types`, методы `GetHeaders`/`GetTxProof` в `internal/api` и `sdk/go`, и пакет `internal/light` со сквозным SPV-тестом.

- [x] **S16 — Стабилизация узлов, ресурсные лимиты и ARM64-бенчмарк (Этап 7 спеки)**
  - Цель: реализовать ограничение локального хранения старых блоков после проверки, лимиты потоков/памяти/батареи для `Miner / Worker`, провести реальный benchmark `Argon2id` на ARM64 и подтвердить memory profile PoW в [DECISIONS.md](DECISIONS.md).
  - Критерий готовности: пользователь явно контролирует режим (`Full Node` / `Light Client` / `Miner`), сборки и тесты на Linux/Android/macOS зелёные.
  - Заметки: выполнен 2026-12-14; реализованы `Store.PruneOldBlocks` (`--prune-keep`, сохраняющий `UTXOSet` и genesis), `pow.SolveContext` (`--threads` и мобильный `ThrottlePause` в `pkg/mobile`); реальный замер на ARM64-смартфоне остаётся для полевой вехи.

- [x] **S17 — Экономика в коде: эмиссия, tail reward, резерв и fee market**
  - Цель: создать симулятор экономики (`internal/economics`) для расчёта плавной кривой основной эмиссии + постоянной ненулевой `tail emission`, доли/вестинга публичного резерва разработки (без привилегий в консенсусе) и роста цепи за 1–10 лет; заменить заглушку `RegtestBlockReward` утверждённой формулой в `internal/ledger` и зафиксировать параметры в [DECISIONS.md](DECISIONS.md).
  - Критерий готовности: отчёт моделирования, тест-векторы кривой эмиссии и интеграция в консенсус.
  - Заметки: выполнен 2026-12-14; реализован `internal/economics` (`BlockSubsidy` на `big.Int`, `SimulateYears`: 74.03M RSRIA и 70 bps инфляции на 10-й год), подключён в `storage.Options.SubsidyFn`, `rosariad` и `pkg/mobile`.

- [x] **S18 — Fuzzing, аудит кода и лицензий**
  - Цель: добавить `go test -fuzz` для канонического кодека, криптографии, валидации блоков/транзакций и P2P-парсеров; проверить совместимость лицензий всех зависимостей с GPL-3.0 и закрыть модель угроз кода.
  - Критерий готовности: fuzz-тесты и аудит зависимостей проходят без критических замечаний.
  - Итоги: добавлены fuzz-таргеты `FuzzTxUnmarshalCanonical`, `FuzzBlockUnmarshalCanonical`, `FuzzServicePayloads` (`internal/types`), `FuzzReadFrameAndDecodeBatch` (`internal/p2p`), `FuzzEnvelopeDecrypt` (`internal/messenger`); исправлена уязвимость OOM-DoS в `decodeBlocksBatch` (валидация `count` относительно размера буфера); проверены лицензии всех 90 скомпилированных Go-модулей (MIT/BSD/Apache-2.0/ISC/MPL-2.0/GPL-3.0) без конфликтов с GPL-3.0 (зафиксировано в `DECISIONS.md`).

- [x] **S19 — Testnet-инструментарий и автоматизированный хаос-стенд**
  - Цель: подготовить конфиги запуска testnet-узлов, экспорт телеметрии/метрик энергопотребления и многоузловой хаос-стенд в Go (partition сети, длительные форки, спам mempool/P2P, восстановление после сбоев).
  - Критерий готовности: хаос-стенд подтверждает устойчивость devnet/testnet без расхождения состояния.
  - Итоги: добавлены пресеты и скрипт запуска локального 3-узлового devnet (`deploy/testnet/`), Prometheus-эндпоинт `/metrics` с телеметрией цепи, сети, памяти и CPU-времени PoW (`internal/api`, `internal/pow`), а также многоузловой хаос-стенд (`internal/p2p/chaos_test.go`: `TestChaosPartitionAndLongForkReorg`, `TestChaosSpamMempoolAndP2P`, `TestChaosNodeCrashAndRecovery`).

### Этапы развития клиентов и UX (пост-S19)
- [x] **S20 — Локальный dev-стенд, точный расчёт комиссий (Auto/Manual) и актуализация десктоп-решений**
  - Цель: добавить удобный запуск локальной ноды + `demo_wall`, устранить ошибки `mempool: fee below minimum relay fee` за счёт точного итеративного расчёта веса с детерминированным coin selection и явного выбора `Auto`/`Manual` комиссии во всех клиентах, актуализировать `rosariad`, `rosaria-wallet` и `rosaria-tui`.
  - Заметки: выполнен 2026-12-20; добавлены `FeeQuote`/`EstimateTransferFee`/`CreateTransferAuto`/`SyncFromRPC` в `internal/wallet`, ставки `min_fee_per_weight`/`fee_per_weight` в `internal/mempool`/`internal/api`/`sdk/go`, remote RPC + Auto/Manual комиссии в `pkg/mobile`, Android, iOS, `rosaria-wallet` и `rosaria-tui`, mempool-майнинг в `rosariad` (`tui.go`, `--mine-pub`) и `pkg/mobile`, запрет оффлайн-майнинга вне P2P-сети и устранение тихого fallback на локальную БД при работе с удалённой нодой, LAN-скрипт `deploy/testnet/run-local-dev.sh`.
- [x] **S20b — RNA Studio (15 000 RSRIA), отслеживание токенов по ID в кошельках и Rosaria Home с AMM Swap**
  - Цель: поднять регистрационную комиссию `ASSET_CREATE` до `15 000 RSRIA`, исправить передачу `asset_id` в `GetUTXO`/`SyncFromRPC`, добавить `GetAsset`/`ListAssets` в Core API и SDK, реализовать подтягивание токена и его баланса по `Asset ID` во всех кошельках (Android, iOS, `rosaria-wallet`, `rosaria-tui`), переработать `examples/demo_wall` в таб-портал **Rosaria Home** с конструктором RNA и свапом `RSRIA ⇄ RNA`.
  - Заметки: выполнен 2026-12-20; `AssetCreateMinRegFee = 15_000 RSRIA`, `internal/wallet/rna.go` (`CreateAsset`, `CreateAssetTransfer`, `AssetBalance`), `rosaria://asset-create`, `pkg/mobile` + Android/iOS трекинг RNA по ID, `examples/demo_wall/rna_swap.go` + новый таб-интерфейс Rosaria Home.
- [x] **S21 — Полноценный E2EE-мессенджер (отдельное приложение + SQLite-хранилище чатов/контактов + мост к кошельку/ноде)**
  - Цель: превратить примитивный обмен сообщениями в самостоятельный E2EE-мессенджер с контактами, личными и групповыми чатами, вложениями до 1 MiB, историей в SQLite и привязкой кошелька/ноды через изолированный мост (без передачи сид-фразы и ключей траты).
  - Заметки: выполнен 2026-12-20; реализованы `internal/messenger/store.go` + `service.go` (SQLite WAL: `contacts`, `chats`, `messages`, `relays`, E2EE-группы, вложения), мост `rosaria://messenger-link` + Unix-сокет `messenger_bridge` в `rosaria-tui`, фасад `pkg/mobile/messenger.go`, десктопное приложение `cmd/rosaria-messenger` (CLI/daemon/TUI), отдельные мобильные приложения `clients/android/messenger` (`com.rosariaconnect.messenger`, `rosaria-chat://`) и `clients/ios-messenger` (`RosariaMessenger.ipa`) со сборкой в CI.
- [ ] **S22 — Нативные десктопные GUI-приложения: GTK4/Libadwaita на C (Linux) и SwiftUI (macOS) поверх Go-демона**

### Операционные вехи владельца (вне кодовых этапов)
- Полевой публичный прогон testnet с независимыми операторами и сбором реальных данных по hashrate и энергопотреблению.
- Решение по пост-MVP функции `SERVICE_RATING` (отдельное исследование Sybil-устойчивости).
- Повторная проверка тикера `RSRIA`, доменов/знаков, юридическая оценка MiCA (EU 2023/1114), подтверждение критериев L1 (§1.3 спецификации) и запуск mainnet.
