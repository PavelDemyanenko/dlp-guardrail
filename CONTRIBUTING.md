# Contributing to DLP Guardrail for Kubernetes

Thanks for considering a contribution!

## Development setup

- Go 1.22+ (or Docker — `make test` runs the adapter suite in a `golang:1.22` container).
- Docker, `kubectl`, `minikube` for the full stack; `k6` for the load test;
  Node.js 20 for the demo page.
- Bring the stack up: `make up` (~5 min on 4 CPU / 8 GiB), then `make demo`.
- Adapter unit tests: `make test` or `cd adapter && go test -race ./...`.

## Project layout

| Path | Purpose |
|---|---|
| `adapter/` | `ext_proc` processor: handshake, JSON AST mutation, Presidio client, RE2 fallback, metrics |
| `presidio/` | Analyzer image: spaCy models at build time, recognizer registry |
| `demo-app/` | Target application with synthetic PII |
| `deploy/` | minikube bootstrap, Gateway API manifests, CiliumNetworkPolicy, monitoring, smoke test, k6 runner |
| `web/` | Next.js demo page and server-side proxy |
| `test/` | k6 load test |
| `docs/` | Architecture, limitations, assets |

## Ground rules

- Fail-closed everywhere: a missing or late decision must never let traffic pass
  uninspected; the RE2 fallback answers when Presidio is unavailable.
- Keep the timeout cascade monotonic: Presidio 38 ms < adapter 52 ms < Envoy
  `message_timeout` 65 ms < gRPC timeout 200 ms.
- Never log raw PII, request/response bodies or tokens; never put high-cardinality
  values (traces of user data) into metric labels.
- Mutate JSON by AST string-leaf byte offsets with correct escaping; do not
  `strings.Replace` over raw buffers, and always recalculate `content-length` after
  mutating a response body.
- The Response-Side Buffering Handshake (BUFFERED + `content-length` removal) must stay
  in a single `ProcessingResponse` at the `ResponseHeaders` phase.
- Test card numbers used anywhere (tests, demos, docs) must be Luhn-valid synthetic
  numbers; never use real payment data.
- Public behavior changes (policy, timeouts, manifest schema, wire format) need an ADR
  in `docs/adr/` (numbering starts at ADR-0001).

## Pull requests

1. Fork and branch from `main`.
2. Make your change with tests: table-driven Go tests for adapter logic; manifest
   changes verified on a clean minikube profile (`make down && make up && make demo`).
3. Update `CHANGELOG.md` (Unreleased section) and docs when behavior changes.
4. Open a PR describing the motivation, the trade-offs and the verification you ran
   (commands and their output).

## Reporting bugs / security issues

- Functional bugs: GitHub Issues.
- Security vulnerabilities: see [SECURITY.md](SECURITY.md) — please do not open public
  issues.
