# Changelog

All notable changes to this project are documented here.
Format: [Keep a Changelog](https://keepachangelog.com/), versioning: [SemVer](https://semver.org/).

## [0.1.0] - 2026-12-08

### Added

- Go guardrail adapter implementing Envoy `ext_proc`
  (`envoy.service.ext_proc.v3.ExternalProcessor`): request/response header and body
  phases, Response-Side Buffering Handshake (BUFFERED + `content-length` removal in a
  single `ProcessingResponse`), byte-exact JSON string-leaf mutation with recalculated
  `Content-Length`.
- Policy: `CREDIT_CARD` in request bodies → `BLOCK` (HTTP 422,
  `DLP_POLICY_VIOLATION`); `EMAIL_ADDRESS` / `PERSON` → `MASK` (`<ENTITY_TYPE>`) in
  requests and responses; non-JSON `Content-Type` passes through unbuffered.
- Presidio Analyzer 2.2.355 integration with batched per-language analysis (parallel
  language groups), 38 ms client timeout and a local RE2 fallback (Luhn-verified bank
  cards, emails) on timeout/failure.
- Presidio image with `ru_core_news_lg` + `en_core_web_lg` baked in at build time and a
  custom recognizer registry enabling card/email pattern recognizers for Russian.
- Kubernetes deployment: Envoy Gateway v1.3.3 (Gateway API), `EnvoyExtensionPolicy`
  with `allowModeOverride`, 65 ms `message_timeout`, `failOpen: false`; real
  `CiliumNetworkPolicy` restricting app ingress to the Envoy data plane; probes and
  security contexts for all pods.
- Observability: Prometheus metrics `dlp_requests_total`, `dlp_latency_seconds`,
  `dlp_blocked_total`, `dlp_masked_total`; Grafana dashboard with five panels;
  zero-PII structured JSON logs.
- Demo layer: target app with synthetic PII, Next.js dark-theme demo page with live PII
  highlighting and server-side proxy, `GET /api/demo/sample` routed around DLP so the
  form pre-fill shows raw synthetic data.
- Tooling: `make up/test/demo/bench/web/dashboard/down`, end-to-end smoke test
  (`deploy/demo-check.sh`), k6 load test (100 RPS / 30 s, p99 < 100 ms; measured
  p99 = 82.4 ms, 0 % errors), 3-minute screencast with demo and Grafana scenes.
- Docs: architecture with invariants, limitations and roadmap, bilingual README.
