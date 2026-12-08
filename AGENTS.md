# AGENTS.md — Development Contract for DLP Guardrail for Kubernetes

## 1. Purpose

This repository implements a synchronous L7 DLP guardrail for Kubernetes:
`Browser → Web Proxy → Envoy Gateway (ext_proc) → Go Guardrail Adapter → Presidio Analyzer`,
with a demo application, a Cilium-isolated data path, a Next.js demo page, Prometheus +
Grafana observability and a k6 benchmark.

The guardrail proves two wire-level behaviours on JSON traffic: `BLOCK` (HTTP 422) for
payment-card data in request bodies and `MASK` (`<ENTITY_TYPE>` placeholders) for PII in
requests and responses — inline, with a strict timeout cascade and a local fallback.

## 2. Canonical repository structure

Agents MUST keep this tree. Do not add top-level directories without an ADR.

```text
dlp-guardrail/
├── AGENTS.md                        # This file
├── CHANGELOG.md                     # Keep a Changelog
├── CONTRIBUTING.md / SECURITY.md / LICENSE
├── README.md / README.ru.md         # Bilingual entry points
├── Makefile                         # Targets: up, test, demo, bench, web, dashboard, down
├── adapter/                         # Go guardrail adapter (gRPC ext_proc)
│   ├── main.go                      # Timeouts, gRPC :50051, HTTP :8080 (/metrics, /health)
│   ├── extproc.go                   # ExternalProcessor + Response-Side Buffering Handshake
│   ├── json_ast.go                  # AST walk + byte-exact string-leaf mutation
│   ├── presidio_client.go           # HTTP client, 38 ms timeout, language batching
│   ├── fallback.go                  # Local RE2 fallback (Luhn cards, email)
│   ├── metrics.go                   # Prometheus /metrics
│   └── Dockerfile                   # Multi-stage, static Go, distroless/static
├── presidio/
│   ├── nlp-config.yaml              # spaCy ru_core_news_lg + en_core_web_lg
│   ├── recognizers.yaml             # Card + email recognizers registered for ru and en
│   ├── analyzer.yaml                # supported_languages: [en, ru]
│   └── Dockerfile                   # Base mcr.microsoft.com/presidio-analyzer:2.2.355
├── deploy/
│   ├── minikube-start.sh            # minikube --cpus=4 --memory=8192 --cni=cilium
│   ├── envoy-gateway.yaml           # GatewayClass + Gateway
│   ├── httproute.yaml               # demo.local routes (sample endpoint bypasses DLP)
│   ├── envoy-extension-policy.yaml  # extProc: BUFFERED, allowModeOverride, 65 ms / 200 ms
│   ├── cilium-network-policy.yaml   # Real CNP: app ingress only from Envoy data plane
│   ├── presidio.yaml / adapter.yaml / demo-app.yaml
│   ├── monitoring.yaml              # Prometheus + Grafana
│   ├── grafana-dashboard.json       # 5 panels
│   ├── demo-check.sh                # End-to-end smoke test through the gateway
│   ├── bench.sh                     # k6 runner
│   └── web-demo.sh                  # Port-forward + Next.js demo page
├── demo-app/main.go                 # /api/echo, /api/user, /api/demo/inspect, /api/demo/sample
├── web/                             # Next.js demo page + server-side proxy
├── test/k6-mvp.js                   # 100 RPS / 30 s, p99 < 100 ms
└── docs/
    ├── architecture.md              # Depersonalized data-path diagram and invariants
    ├── limitations.md               # Explicit limitation list and roadmap
    └── assets/                      # Logo, screencast, teaser
```

## 3. Scope boundaries (do not implement without an ADR)

The following are roadmap items and MUST NOT be added casually:

* Redis/L2 caching and HMAC-cached analysis results.
* Custom country-specific recognizers (tax IDs, passports, etc.) beyond the registered
  `PERSON`, `CREDIT_CARD`, `EMAIL_ADDRESS` set on `ru_core_news_lg` / `en_core_web_lg`.
* Format-Preserving Masking (FPM) and reversible FPE — only `REDACT`-style
  `<ENTITY_TYPE>` masking and `BLOCK` (HTTP 422) exist.
* LLM SSE streaming (`text/event-stream`), XML, `form-urlencoded`, `multipart/form-data`.
* CRD policies (`DlpPolicy` / `ClusterDlpPolicy`), OPA/Kyverno integration, multi-tenancy.
* Authentication on the demo page, TLS/HTTPS, public domains.

## 4. Critical technical invariants

### 4.1 Response-Side Buffering Handshake (priority #1)

On the response path in `adapter/extproc.go`:

1. At `ResponseHeaders` the adapter MUST return, in a single `ProcessingResponse`:
   * `mode_override: { response_body_mode: BUFFERED }`
   * `header_mutation: { remove_headers: ["content-length"] }`
2. If `content-length` is not removed at the header phase, clients get truncated bodies
   or protocol errors.
3. At `ResponseBody`, after mutating JSON, the adapter MUST set `content-length` to the
   exact byte length of the new body.
4. Verify with `curl -v` that `Content-Length` equals the actual body length.

### 4.2 Timeout cascade and fallback

Monotonicity is mandatory:

* Presidio HTTP timeout: `38ms`
* Adapter internal deadline: `52ms`
* Envoy `message_timeout`: `65ms`
* Envoy `grpc_service.timeout`: `200ms`

When the Presidio deadline is exceeded, the adapter MUST run the local Go RE2 fallback
(`adapter/fallback.go`) for bank cards (Luhn-verified) and emails and still return a
valid `ProcessingResponse` — never let Envoy time out.

### 4.3 Content-Type handling

* `RequestHeaders`: `Content-Type` contains `application/json` → `mode_override:
  BUFFERED`. All other types (including `text/plain`) → `Continue` without body buffering.
* JSON mutation (`adapter/json_ast.go`) operates strictly on string leaves of the AST
  with correct escaping (`\"`, `\\`). Naive `strings.Replace` over the raw buffer is
  forbidden.

### 4.4 Security and privacy

* **Zero-PII logs**: JSON logs only (`trace_id`, `action`, `entity_type`, `latency_ms`).
  Raw PII values and request/response bodies are never written to stdout/stderr or
  metric labels.
* **Demo page safety**: browsers talk only to `web/api/demo-proxy.ts`; direct calls to
  Envoy or in-cluster services from the browser are forbidden.
* **IP hygiene**: self-written modules (`adapter/`, `demo-app/`, `web/`) carry the
  copyright header of the rights holder and use only commercialization-compatible
  OSS licenses (MIT / Apache 2.0 / BSD).

## 5. Development standards

* **Go (`adapter/`, `demo-app/`)**: Go 1.22+, `go vet`, table-driven unit tests for AST
  mutation, the response handshake and the RE2 fallback. Static builds
  (`CGO_ENABLED=0`) in multi-stage Dockerfiles (`distroless/static` or `scratch`).
* **Presidio (`presidio/`)**: base image `mcr.microsoft.com/presidio-analyzer:2.2.355`;
  spaCy models downloaded at `docker build` time only — never at runtime.
* **Kubernetes (`deploy/`)**: a real `CiliumNetworkPolicy` (not a stub), readiness and
  liveness probes for every pod, `make up` brings the stack on a clean minikube profile
  in under 10 minutes.
* **Prometheus metrics (`adapter/metrics.go`)**: mandatory names
  `dlp_requests_total`, `dlp_latency_seconds`, `dlp_blocked_total`, `dlp_masked_total`.
* **Web (`web/`)**: Next.js Pages Router; dark theme tokens; the proxy keeps upstream
  URLs server-side.

## 6. Verification-gated workflow

1. Read before editing: consult `docs/architecture.md` and `docs/limitations.md`.
2. Small iterations: do not move on while the current change is unverified.
3. No fictitious checks: a task is done only after real runs
   (`make test`, `make demo`, `make bench`, `kubectl get cnp`, `k6 run`).
4. Record deviations: any change to architecture, timeouts or manifest structure is
   first recorded as an ADR in `docs/adr/` (numbering starts at ADR-0001).
