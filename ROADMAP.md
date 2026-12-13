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

- [ ] **S5+ — Дальнейшие этапы (детализируются при достижении)**
  - Benchmark PoW (RandomX и другие CPU memory-hard кандидаты).
  - Chainwork/reorg и периодический DAA с симуляциями.
  - libp2p devnet, mempool, рыночная комиссия и динамический block weight.
  - Кроссплатформенный кошелёк, `SERVICE_ANNOUNCEMENT`, `SERVICE_UPDATE` и независимые индексаторы.
  - Go и Rust SDK.
  - Децентрализованный E2EE-мессенджер.
  - Соответствует этапам 2–8 из раздела 18 [docs/SPEC.md](docs/SPEC.md).
