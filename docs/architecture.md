# Архитектура DLP Guardrail for Kubernetes

Документ описывает схему прохождения трафика, ключевые инварианты и точки отказа.

## 1. Схема данных

```text
                         ┌────────────────────────── Kubernetes (minikube, cni=cilium) ──────────────────────────┐
                         │                                                                                      │
 Browser ──► Web Proxy ──┼──► Envoy Gateway ──┬────────────────────────────────► demo-app                       │
                         │   (HTTPRoute       │  ext_proc (gRPC, BUFFERED)          │                           │
                         │    demo.local)     │                                     │ response                 │
                         │                    ▼                                     ▼                           │
                         │            Go Guardrail Adapter ── HTTP/JSON ──► Presidio Analyzer                   │
                         │            (:50051 gRPC, :8080 /metrics,/health)   (:3000, spaCy ru+en)              │
                         │                    │                                                                 │
                         │                    └── re2 fallback (локально, при таймауте/отказе Presidio)         │
                         │                                                                                      │
                         │            Prometheus ── scrape /metrics ──► Grafana (5 панелей)                     │
                         └──────────────────────────────────────────────────────────────────────────────────────┘
```

`CiliumNetworkPolicy` разрешает ingress к `demo-app` только от подов Envoy Gateway:
обход шлюза (прямой запрос к сервису приложения) блокируется на уровне L3/L4.

## 2. Компоненты и зоны ответственности

| Компонент | Зона ответственности | Реализация |
|---|---|---|
| Envoy Gateway | Перехват L7-трафика, буферизация тел, доставка в `ext_proc` | `HTTPRoute` + `EnvoyExtensionPolicy` |
| Go Guardrail Adapter | Решения `BLOCK`/`MASK`/`ALLOW`, мутация JSON, метрики, деградация | Собственная разработка, `adapter/` |
| Presidio Analyzer | NLP-детекция сущностей (`PERSON`, `CREDIT_CARD`, `EMAIL_ADDRESS`), RU + EN | `presidio/`, образ `2.2.355` |

Штатная конфигурация Presidio регистрирует паттернные recognizers только для
`en/es/it/pl`, поэтому без переопределения конфигов русскоязычные значения не
давали бы ни `CREDIT_CARD`, ни `EMAIL_ADDRESS`. В образ вшиты собственные
`presidio/recognizers.yaml` и `presidio/analyzer.yaml`.
| demo-app | Целевое приложение с PII в ответах | `demo-app/` |
| Prometheus + Grafana | Наблюдаемость | `deploy/monitoring.yaml` |

## 3. Обработка запроса (request path)

1. `RequestHeaders`: адаптер проверяет `Content-Type`.
   - содержит `application/json` → `mode_override: { request_body_mode: BUFFERED }`;
   - иначе (`text/plain`, `multipart/form-data`, …) → `Continue`, тело не буферизуется и не меняется.
2. `RequestBody`: JSON разбирается в AST, обходятся **только строковые листья**.
   Каждый лист отправляется в Presidio; при обнаружении `CREDIT_CARD` возвращается
   `ImmediateResponse` с HTTP `422` и JSON-телом `DLP_POLICY_VIOLATION`.
   При прочих настроенных сущностях лист заменяется на `<ENTITY_TYPE>`, тело
   сериализуется обратно, `content-length` пересчитывается.

## 4. Обработка ответа (response path) — Response-Side Buffering Handshake

Критический инвариант: длина тела ответа меняется, поэтому старый `Content-Length` недопустим.

1. `ResponseHeaders` — в **одном** `ProcessingResponse`:
   - `mode_override: { response_body_mode: BUFFERED }`
   - `header_mutation: { remove_headers: ["content-length"] }`
2. `ResponseBody` — анализ и мутация строковых листьев, затем
   `header_mutation: { set_headers: [content-length = len(new_body)] }` и `body_mutation`.

Нарушение порядка (удаление `content-length` после передачи тела) приводит к
обрезанному ответу или ошибке протокола — поэтому покрыто отдельными unit-тестами.

## 5. Каскад таймаутов и деградация

```text
Presidio HTTP timeout      38 ms
  < Adapter internal deadline   52 ms
    < Envoy message_timeout        65 ms
      < Envoy grpc_service.timeout   200 ms
```

Монотонность обязательна: адаптер всегда успевает ответить Envoy до истечения
`message_timeout`, поэтому DLP не становится источником 504/503.

При таймауте, отказе соединения или не-200 от Presidio адаптер переключается на
локальный `re2` fallback (`adapter/fallback.go`): регулярные выражения для банковских
карт (с проверкой по алгоритму Луна) и для email. Fallback покрывает только эти два
типа сущностей — это осознанное сужение политики в обмен на доступность.

## 6. Наблюдаемость

Метрики адаптера (`/metrics`):

| Метрика | Тип | Метки |
|---|---|---|
| `dlp_requests_total` | counter | `direction`, `action` |
| `dlp_latency_seconds` | histogram | `stage` (`presidio`, `request_body`, `response_body`) |
| `dlp_blocked_total` | counter | `entity_type` |
| `dlp_masked_total` | counter | `entity_type` |

Логи — структурированный JSON: `trace_id`, `direction`, `action`, `entities`,
`fallback`, `latency_ms`. Сырые значения PII и тела запросов/ответов в логи и метрики
не попадают (Zero-PII).

## 7. Сетевая модель и безопасность

- Ingress к `demo-app` — только от Envoy Gateway (`CiliumNetworkPolicy`).
- Адаптер → Presidio — только внутри кластера, HTTP.
- Браузер на демо-странице обращается исключительно к серверному прокси
  (`web/api/demo-proxy.ts`); URL внутренних сервисов во фронтенд не попадают.
- Статическая сборка адаптера (`CGO_ENABLED=0`), базовый образ `distroless/static:nonroot`,
  `readOnlyRootFilesystem`, `drop: [ALL]`.
- Модели spaCy вшиваются в образ Presidio на этапе сборки: в runtime загрузка из интернета не требуется.

## 8. Границы

Перечень сознательно не реализованных механизмов — в [limitations.md](limitations.md).

## 9. Направление развития

Кастомные РФ-recognizers, Format-Preserving Masking, SSE-streaming, L2-кэш,
CRD-политики и mTLS находятся в roadmap. Границы модулей текущей версии подобраны
так, чтобы эти механизмы добавлялись без перестройки схемы перехвата.
