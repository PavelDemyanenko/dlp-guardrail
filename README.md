<p align="center">
  <img src="docs/assets/logo-512.png" width="240" alt="DLP Guardrail for Kubernetes logo">
</p>

<h1 align="center">DLP Guardrail for Kubernetes</h1>

<p align="center">
  Synchronous L7 DLP for Kubernetes: every JSON request and response passes through<br>
  Envoy Gateway <code>ext_proc</code> → a Go guardrail adapter → Presidio Analyzer,<br>
  and leaves either <b>blocked</b> (HTTP 422) or <b>masked</b> — never raw.
</p>

<p align="center">
  <a href="https://github.com/PavelDemyanenko/dlp-guardrail/actions/workflows/ci.yml"><img src="https://github.com/PavelDemyanenko/dlp-guardrail/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/PavelDemyanenko/dlp-guardrail/releases"><img src="https://img.shields.io/github/v/release/PavelDemyanenko/dlp-guardrail" alt="Release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="MIT license"></a>
  <img src="https://img.shields.io/badge/Go-1.22%2B-00ADD8?logo=go" alt="Go 1.22+">
  <img src="https://img.shields.io/badge/Kubernetes-1.31%2B-326CE5?logo=kubernetes" alt="Kubernetes 1.31+">
</p>

<p align="center"><a href="README.ru.md">Русская версия</a></p>

---

Credit-card numbers in a request body are rejected before they reach your application.
Emails and names in a response are replaced with `<EMAIL_ADDRESS>` / `<PERSON>`
placeholders on the wire. Everything happens inline, in the data path, with a strict
timeout cascade and a local regex fallback — DLP never becomes the reason for a 504.

- **Interception**: Envoy Gateway v1.3.3 (Gateway API) with `ext_proc`; the adapter
  decides per phase (`RequestHeaders`, `RequestBody`, `ResponseHeaders`, `ResponseBody`).
- **Detection**: Presidio Analyzer 2.2.355 with `ru_core_news_lg` + `en_core_web_lg`;
  `PERSON`, `CREDIT_CARD`, `EMAIL_ADDRESS` in Russian and English.
- **Actions**: `CREDIT_CARD` in a request body → `BLOCK` (HTTP 422,
  `DLP_POLICY_VIOLATION`); other configured entities → `MASK` (`<ENTITY_TYPE>`) in
  requests and responses; non-JSON traffic passes through untouched.
- **Degradation**: Presidio timeout 38 ms → adapter deadline 52 ms → Envoy
  `message_timeout` 65 ms. On any Presidio failure a local RE2 fallback (cards with
  Luhn check + emails) keeps the policy enforced.
- **Precision**: JSON is mutated by byte offsets of string leaves — key order,
  whitespace and escaping of untouched values are preserved; `Content-Length` is
  recalculated to the byte.
- **Isolation & privacy**: a real `CiliumNetworkPolicy` (app ingress only from Envoy),
  zero-PII structured logs, fail-closed (`failOpen: false`), distroless static adapter
  image running as non-root.

## Demo

<p align="center">
  <img src="docs/assets/teaser.gif" alt="Live demo: card blocked with HTTP 422, email and name masked" width="760">
</p>

<p align="center">
  <a href="docs/assets/poster.jpg"><img src="docs/assets/poster.jpg" alt="Screencast: masking result on the demo page" width="760"></a><br>
  <a href="docs/assets/demo.mp4">▶ Full screencast (3 min, mp4)</a> — live BLOCK / MASK / ALLOW
  on the demo page, then Grafana under a 40 RPS load.
</p>

The repository ships a self-contained demo: a dark-themed page where you type JSON,
see PII highlighted as you type, and watch the verdict (`BLOCK` / `MASK` / `ALLOW`)
with latency and detected entities. The browser talks only to a server-side proxy;
cluster internals are never exposed.

## How it works

```text
Browser ──► Web proxy ──► Envoy Gateway ──► demo-app (your application)
                           │  ext_proc (gRPC, buffered bodies)
                           ▼
                     Go Guardrail Adapter ── HTTP/JSON ──► Presidio Analyzer
                     (:50051 gRPC, :8080 /metrics,/health)   (spaCy ru + en)
                           │
                           └── RE2 fallback (local, on Presidio timeout/failure)
```

Request path:

1. `RequestHeaders` — `Content-Type: application/json` → `mode_override: BUFFERED`;
   anything else → `Continue`, the body is neither buffered nor inspected.
2. `RequestBody` — the JSON AST is walked, **string leaves only**; all leaves of one
   language go to Presidio in a single batched call (parallel per language).
   `CREDIT_CARD` → `ImmediateResponse` 422; other entities → in-place masking and a
   recalculated `content-length`.

Response path (Response-Side Buffering Handshake):

1. `ResponseHeaders` — one `ProcessingResponse` carries both
   `mode_override: { response_body_mode: BUFFERED }` and
   `header_mutation: { remove_headers: ["content-length"] }`.
2. `ResponseBody` — the same leaf-level analysis and masking, then
   `content-length` is set to the exact byte length of the new body.

Details and invariants: [docs/architecture.md](docs/architecture.md).

## Quickstart

Prerequisites: Docker, `kubectl`, `minikube` (Linux/macOS/WSL2), ~4 CPU / 8 GiB for the
profile. Optional: `k6` (benchmark), Node.js 20 (demo page).

```bash
make up        # minikube (cilium) + Envoy Gateway + Presidio + adapter + demo + monitoring (~5 min)
make demo      # end-to-end smoke test through the gateway: BLOCK, MASK, Content-Length, Cilium, zero-PII
make bench     # k6: 100 RPS / 30 s, threshold p99 < 100 ms
make web       # demo page at http://localhost:3210/demo
make dashboard # Grafana at http://localhost:3000 (admin/admin)
make down      # delete the minikube profile
```

Prefer prebuilt images from GHCR (skips the local Docker build — the Presidio one
downloads spaCy models and takes the longest):

```bash
make up PREBUILT=1   # pulls ghcr.io/paveldemyanenko/dlp-guardrail-{presidio,adapter,demo-app}:0.1.0
```

`make demo` output ends with a PASS/FAIL summary; a healthy stack reports all checks
passed, including “direct access to demo-app bypassing Envoy is blocked by Cilium”.

Benchmark reference (minikube 4 CPU / 8 GiB, both spaCy models): 3000 requests,
p50 = 80.6 ms, **p99 = 82.4 ms**, 0 % errors.

## Actions at a glance

| Where | Entity | Action | Wire effect |
|---|---|---|---|
| request body | `CREDIT_CARD` | `BLOCK` | HTTP 422, `{"error":"DLP_POLICY_VIOLATION",...}`, app never sees the request |
| request body | `EMAIL_ADDRESS`, `PERSON` | `MASK` | value replaced with `<ENTITY_TYPE>` before the app |
| response body | `CREDIT_CARD`, `EMAIL_ADDRESS`, `PERSON` | `MASK` | client receives placeholders; `Content-Length` exact |
| any | non-JSON `Content-Type` | pass-through | no buffering, no inspection |
| any | Luhn-invalid card number | pass-through | checksum is verified by Presidio and the fallback |

## Configuration

Policies live in the adapter (deliberately code-first at this stage); the traffic
contract lives in manifests:

| Knob | Value | Where |
|---|---|---|
| Presidio HTTP timeout | 38 ms | `adapter/main.go` |
| Adapter internal deadline | 52 ms | `adapter/main.go` |
| Envoy `message_timeout` | 65 ms | `deploy/envoy-extension-policy.yaml` |
| Envoy gRPC service timeout | 200 ms | `deploy/envoy-extension-policy.yaml` |
| `failOpen` | `false` | `deploy/envoy-extension-policy.yaml` |
| Supported languages | `ru`, `en` | `presidio/analyzer.yaml` |
| Registered recognizers | credit card + email (ru, en); `PERSON` via NER | `presidio/recognizers.yaml` |

The cascade is monotonic by design: the adapter always answers Envoy before
`message_timeout`, so a slow or dead Presidio degrades to the RE2 fallback instead of
producing 503/504.

## Observability

Prometheus metrics on `adapter:8080/metrics`:

| Metric | Type | Labels |
|---|---|---|
| `dlp_requests_total` | counter | `direction`, `action` |
| `dlp_latency_seconds` | histogram | `stage` (`presidio`, `request_body`, `response_body`) |
| `dlp_blocked_total` | counter | `entity_type` |
| `dlp_masked_total` | counter | `entity_type` |

The bundled Grafana dashboard has five panels: RPS, latency p50/p95/p99 by stage,
incidents by entity type, action share (BLOCK/MASK/ALLOW) and pod status.

Logs are structured JSON (`trace_id`, `direction`, `action`, `entities`, `fallback`,
`latency_ms`). Raw PII values and request/response bodies are never logged or
exported as metric labels.

## Security & privacy

- `failOpen: false`: if the adapter cannot produce a decision inside its deadline,
  the fallback policy answers — traffic is never silently uninspected.
- `CiliumNetworkPolicy`: ingress to the demo app only from Envoy Gateway data-plane
  pods; bypassing the guardrail is impossible at L3/L4.
- Zero-PII logging and metrics (see above); the demo page footer states that all data
  is synthetic.
- Adapter: `CGO_ENABLED=0` static binary, `distroless/static:nonroot`,
  `readOnlyRootFilesystem`, all capabilities dropped.
- spaCy models are baked into the Presidio image at build time — no runtime downloads.
- The demo sample endpoint (`GET /api/demo/sample`) is routed around DLP by a dedicated
  `HTTPRoute` so the form pre-fill shows raw synthetic PII; the bypass covers exactly
  one path and one method.

## Threat model & limitations

This project implements **data-path guardrails**, not a compliance suite:

- Only `application/json` bodies are inspected; string leaves only (a card number sent
  as a JSON number is not detected).
- The RE2 fallback covers cards + emails only; with Presidio down, `PERSON` passes.
- No caching, no reversible masking (FPM/FPE), no SSE streaming, no CRD policies yet —
  see [docs/limitations.md](docs/limitations.md) for the full list and roadmap.
- Masking is deterministic and irreversible; downstream systems must tolerate
  placeholder tokens and changed value lengths.

## Project layout

| Path | Purpose |
|---|---|
| `adapter/` | Go `ext_proc` processor: handshake, JSON AST mutation, Presidio client, RE2 fallback, metrics |
| `presidio/` | Analyzer image: spaCy ru+en models at build time, custom recognizer registry |
| `demo-app/` | Target application with synthetic PII in responses |
| `deploy/` | minikube bootstrap, Envoy Gateway, Gateway API routes, ext_proc policy, CiliumNetworkPolicy, monitoring, smoke test and k6 runner |
| `web/` | Next.js demo page + server-side proxy |
| `test/` | k6 load test (100 RPS, p99 < 100 ms) |
| `docs/` | Architecture, limitations, demo assets |

## Build & test

```bash
make test      # gofmt + go vet + go test -race for the adapter (in a golang container)
cd adapter && go test ./...   # or locally, with Go 1.22+
```

Unit tests cover the AST mutation (escaping, nesting, non-string leaves), the response
handshake (single `ProcessingResponse`), byte-exact `Content-Length`, Luhn filtering,
Cyrillic span offsets in the fallback and the Presidio timeout path.

## Documentation

- [Architecture](docs/architecture.md)
- [Limitations & roadmap](docs/limitations.md)
- [Changelog](CHANGELOG.md)
- [Contributing](CONTRIBUTING.md)
- [Security policy](SECURITY.md)
- Russian README: [README.ru.md](README.ru.md)

## License

MIT — see [LICENSE](LICENSE).
