# Security Policy

## Supported versions

| Version | Supported |
|---|---|
| 0.1.x | yes |

## Reporting a vulnerability

Please report security issues privately via GitHub Security Advisories
(“Report a vulnerability” in the Security tab) or by email to the repository owner.
Do not open public issues for vulnerabilities. We aim to acknowledge reports within
7 days.

## Threat model summary

DLP Guardrail is a **data-path guardrail**, not a perimeter or compliance system:

- It inspects `application/json` bodies only, and only string leaves of the JSON AST.
  Values sent as numbers, keys, or in non-JSON content types are out of scope.
- Decisions are synchronous and fail-closed: `failOpen: false` plus a local RE2
  fallback (Luhn-verified cards, emails) means a dead Presidio degrades policy
  coverage, never inspection itself.
- Zero-PII guarantee: raw values, bodies and tokens never appear in logs or metric
  labels; logs carry `trace_id`, `direction`, `action`, `entities`, `fallback`,
  `latency_ms` only.
- Network isolation: the bundled `CiliumNetworkPolicy` allows ingress to the demo app
  only from Envoy Gateway data-plane pods; the demo page reaches the cluster only via
  its server-side proxy.
- The `GET /api/demo/sample` bypass route serves hardcoded synthetic data only and is
  limited to one path and one method.
- Masking is irreversible (`<ENTITY_TYPE>` placeholders); there is no key material in
  the data path and no reversible encryption to protect.

## Known non-goals

- No authentication/authorization of callers (the guardrail sits behind your gateway
  policies); no TLS termination; no audit-log retention pipeline; no multi-tenancy.
  See [docs/limitations.md](docs/limitations.md).
