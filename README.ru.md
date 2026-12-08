<p align="center">
  <img src="docs/assets/logo-512.png" width="240" alt="Логотип DLP Guardrail for Kubernetes">
</p>

<h1 align="center">DLP Guardrail for Kubernetes</h1>

<p align="center">
  Синхронный L7-DLP для Kubernetes: каждый JSON-запрос и ответ проходит через<br>
  Envoy Gateway <code>ext_proc</code> → Go-адаптер → Presidio Analyzer<br>
  и уходит дальше либо <b>заблокированным</b> (HTTP 422), либо <b>замаскированным</b> — но не сырым.
</p>

<p align="center">
  <a href="https://github.com/PavelDemyanenko/dlp-guardrail/actions/workflows/ci.yml"><img src="https://github.com/PavelDemyanenko/dlp-guardrail/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/PavelDemyanenko/dlp-guardrail/releases"><img src="https://img.shields.io/github/v/release/PavelDemyanenko/dlp-guardrail" alt="Релиз"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="Лицензия MIT"></a>
  <img src="https://img.shields.io/badge/Go-1.22%2B-00ADD8?logo=go" alt="Go 1.22+">
  <img src="https://img.shields.io/badge/Kubernetes-1.31%2B-326CE5?logo=kubernetes" alt="Kubernetes 1.31+">
</p>

<p align="center"><a href="README.md">English version</a></p>

---

Номер карты в теле запроса отклоняется до того, как дойдёт до приложения. Email и ФИО
в ответах заменяются на `<EMAIL_ADDRESS>` / `<PERSON>` прямо в трафике. Всё происходит
синхронно в data-path: со строгим каскадом таймаутов и локальным regex-fallback —
DLP не становится причиной 504.

- **Перехват**: Envoy Gateway v1.3.3 (Gateway API) с `ext_proc`; адаптер принимает
  решения по фазам (`RequestHeaders`, `RequestBody`, `ResponseHeaders`, `ResponseBody`).
- **Детекция**: Presidio Analyzer 2.2.355 с моделями `ru_core_news_lg` +
  `en_core_web_lg`; сущности `PERSON`, `CREDIT_CARD`, `EMAIL_ADDRESS` на русском и английском.
- **Действия**: `CREDIT_CARD` в теле запроса → `BLOCK` (HTTP 422,
  `DLP_POLICY_VIOLATION`); остальные настроенные сущности → `MASK` (`<ENTITY_TYPE>`)
  в запросах и ответах; не-JSON трафик проходит без изменений.
- **Деградация**: таймаут Presidio 38 мс → дедлайн адаптера 52 мс → Envoy
  `message_timeout` 65 мс. При любом сбое Presidio политику поддерживает локальный
  RE2-fallback (карты с проверкой Луна + email).
- **Точность**: JSON мутируется по байтовым смещениям строковых листьев — порядок
  ключей, пробелы и экранирование незатронутых значений сохраняются; `Content-Length`
  пересчитывается побайтово.
- **Изоляция и приватность**: реальный `CiliumNetworkPolicy` (ingress к приложению
  только от Envoy), zero-PII логи, fail-closed (`failOpen: false`), статический
  distroless-образ адаптера без root.

## Демо

<p align="center">
  <img src="docs/assets/teaser.gif" alt="Живое демо: карта заблокирована с HTTP 422, email и ФИО замаскированы" width="760">
</p>

<p align="center">
  <a href="docs/assets/poster.jpg"><img src="docs/assets/poster.jpg" alt="Скринкаст: результат маскирования на демо-странице" width="760"></a><br>
  <a href="docs/assets/demo.mp4">▶ Полный скринкаст (3 мин, mp4)</a> — живые BLOCK / MASK / ALLOW
  на демо-странице, затем Grafana под нагрузкой 40 RPS.
</p>

В репозитории самодостаточное демо: тёмная страница, где вы вводите JSON, видите
подсветку PII прямо при наборе и вердикт (`BLOCK` / `MASK` / `ALLOW`) с задержкой и
списком сущностей. Браузер обращается только к серверному прокси — внутренние адреса
кластера наружу не раскрываются.

## Как это работает

```text
Browser ──► Web proxy ──► Envoy Gateway ──► demo-app (ваше приложение)
                           │  ext_proc (gRPC, буферизованные тела)
                           ▼
                     Go Guardrail Adapter ── HTTP/JSON ──► Presidio Analyzer
                     (:50051 gRPC, :8080 /metrics,/health)   (spaCy ru + en)
                           │
                           └── RE2 fallback (локально, при таймауте/отказе Presidio)
```

Путь запроса:

1. `RequestHeaders` — `Content-Type: application/json` → `mode_override: BUFFERED`;
   всё остальное → `Continue`: тело не буферизуется и не инспектируется.
2. `RequestBody` — обход AST JSON, **только строковые листья**; все листья одного языка
   уходят в Presidio одним пакетным вызовом (параллельно по языкам).
   `CREDIT_CARD` → `ImmediateResponse` 422; остальные сущности → точечное маскирование
   и пересчёт `content-length`.

Путь ответа (Response-Side Buffering Handshake):

1. `ResponseHeaders` — один `ProcessingResponse` несёт и
   `mode_override: { response_body_mode: BUFFERED }`, и
   `header_mutation: { remove_headers: ["content-length"] }`.
2. `ResponseBody` — те же анализ и маскирование по листьям, затем `content-length`
   выставляется равным точной байтовой длине нового тела.

Подробности и инварианты: [docs/architecture.md](docs/architecture.md).

## Быстрый старт

Требуется: Docker, `kubectl`, `minikube` (Linux/macOS/WSL2), ~4 CPU / 8 GiB на профиль.
Опционально: `k6` (бенчмарк), Node.js 20 (демо-страница).

```bash
make up        # minikube (cilium) + Envoy Gateway + Presidio + адаптер + демо + мониторинг (~5 мин)
make demo      # сквозной smoke-тест через шлюз: BLOCK, MASK, Content-Length, Cilium, zero-PII
make bench     # k6: 100 RPS / 30 s, порог p99 < 100 ms
make web       # демо-страница на http://localhost:3210/demo
make dashboard # Grafana на http://localhost:3000 (admin/admin)
make down      # удалить профиль minikube
```

Готовые образы из GHCR (без локальной сборки — у Presidio она самая долгая,
скачивание spaCy-моделей):

```bash
make up PREBUILT=1   # тянет ghcr.io/paveldemyanenko/dlp-guardrail-{presidio,adapter,demo-app}:0.1.0
```

`make demo` завершается сводкой PASS/FAIL; здоровый стек проходит все проверки,
включая «прямой доступ к demo-app мимо Envoy заблокирован Cilium».

Эталон бенчмарка (minikube 4 CPU / 8 GiB, обе модели spaCy): 3000 запросов,
p50 = 80.6 мс, **p99 = 82.4 мс**, 0 % ошибок.

## Действия в таблице

| Где | Сущность | Действие | Эффект в трафике |
|---|---|---|---|
| тело запроса | `CREDIT_CARD` | `BLOCK` | HTTP 422, `{"error":"DLP_POLICY_VIOLATION",...}`, приложение запрос не видит |
| тело запроса | `EMAIL_ADDRESS`, `PERSON` | `MASK` | значение заменено на `<ENTITY_TYPE>` до приложения |
| тело ответа | `CREDIT_CARD`, `EMAIL_ADDRESS`, `PERSON` | `MASK` | клиент получает плейсхолдеры; `Content-Length` точный |
| любое | не-JSON `Content-Type` | проход | без буферизации и инспекции |
| любое | номер карты с неверным Луном | проход | контрольную сумму проверяют и Presidio, и fallback |

## Конфигурация

Политики живут в коде адаптера (осознанно code-first на этом этапе); контракт трафика —
в манифестах:

| Параметр | Значение | Где |
|---|---|---|
| HTTP-таймаут Presidio | 38 мс | `adapter/main.go` |
| Внутренний дедлайн адаптера | 52 мс | `adapter/main.go` |
| Envoy `message_timeout` | 65 мс | `deploy/envoy-extension-policy.yaml` |
| Таймаут gRPC-сервиса Envoy | 200 мс | `deploy/envoy-extension-policy.yaml` |
| `failOpen` | `false` | `deploy/envoy-extension-policy.yaml` |
| Языки | `ru`, `en` | `presidio/analyzer.yaml` |
| Recognizers | карта + email (ru, en); `PERSON` через NER | `presidio/recognizers.yaml` |

Каскад монотонен по построению: адаптер всегда отвечает Envoy раньше
`message_timeout`, поэтому медленный или мёртвый Presidio деградирует в RE2-fallback,
а не в 503/504.

## Наблюдаемость

Prometheus-метрики на `adapter:8080/metrics`:

| Метрика | Тип | Метки |
|---|---|---|
| `dlp_requests_total` | counter | `direction`, `action` |
| `dlp_latency_seconds` | histogram | `stage` (`presidio`, `request_body`, `response_body`) |
| `dlp_blocked_total` | counter | `entity_type` |
| `dlp_masked_total` | counter | `entity_type` |

Комплектный дашборд Grafana: RPS, латентность p50/p95/p99 по стадиям, инциденты по
типам сущностей, доля действий (BLOCK/MASK/ALLOW) и статус подов.

Логи — структурированный JSON (`trace_id`, `direction`, `action`, `entities`,
`fallback`, `latency_ms`). Сырые значения PII и тела запросов/ответов не попадают ни
в логи, ни в метки метрик.

## Безопасность и приватность

- `failOpen: false`: если адаптер не успел вынести решение в свой дедлайн, отвечает
  fallback-политика — трафик не остаётся без инспекции.
- `CiliumNetworkPolicy`: ingress к демо-приложению только от data-plane подов Envoy
  Gateway; обход guardrail невозможен на L3/L4.
- Zero-PII логи и метрики; в футере демо-страницы явно сказано, что данные синтетические.
- Адаптер: статический бинарник `CGO_ENABLED=0`, `distroless/static:nonroot`,
  `readOnlyRootFilesystem`, все capabilities сброшены.
- Модели spaCy вшиваются в образ Presidio на сборке — загрузок в runtime нет.
- Эндпоинт примера (`GET /api/demo/sample`) выведен из-под DLP отдельным `HTTPRoute`,
  чтобы предзаполнение формы показывало сырые синтетические PII; обход покрывает ровно
  один путь и один метод.

## Модель угроз и ограничения

Проект реализует **guardrail в data-path**, а не полноценный комплаенс-инструмент:

- Инспектируются только тела `application/json` и только строковые листья (номер
  карты, переданный числом, не обнаруживается).
- RE2-fallback покрывает только карты и email: при упавшем Presidio `PERSON` проходит.
- Пока нет кэша, обратимого маскирования (FPM/FPE), SSE-streaming и CRD-политик —
  полный список и roadmap в [docs/limitations.md](docs/limitations.md).
- Маскирование детерминированное и необратимое; нижележащие системы должны терпеть
  токены-плейсхолдеры и изменившуюся длину значений.

## Структура проекта

| Путь | Назначение |
|---|---|
| `adapter/` | Go `ext_proc`-процессор: handshake, мутация AST JSON, клиент Presidio, RE2-fallback, метрики |
| `presidio/` | Образ анализатора: модели spaCy ru+en на сборке, кастомный реестр recognizers |
| `demo-app/` | Целевое приложение с синтетическими PII в ответах |
| `deploy/` | Бутстрап minikube, Envoy Gateway, маршруты Gateway API, ext_proc-политика, CiliumNetworkPolicy, мониторинг, smoke-тест и раннер k6 |
| `web/` | Демо-страница на Next.js + серверный прокси |
| `test/` | Нагрузочный тест k6 (100 RPS, p99 < 100 ms) |
| `docs/` | Архитектура, ограничения, демо-ассеты |

## Сборка и тесты

```bash
make test      # gofmt + go vet + go test -race для адаптера (в контейнере golang)
cd adapter && go test ./...   # или локально, с Go 1.22+
```

Unit-тесты покрывают мутацию AST (экранирование, вложенность, не-строковые листья),
response handshake (единый `ProcessingResponse`), побайтовый `Content-Length`,
Luhn-фильтр, кириллические смещения во fallback и путь таймаута Presidio.

## Документация

- [Архитектура](docs/architecture.md)
- [Ограничения и roadmap](docs/limitations.md)
- [Changelog](CHANGELOG.md)
- [Contributing](CONTRIBUTING.md)
- [Политика безопасности](SECURITY.md)
- Английский README: [README.md](README.md)

## Лицензия

MIT — см. [LICENSE](LICENSE).
